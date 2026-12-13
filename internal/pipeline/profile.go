// The profile stage (design doc, Stage 1): hash the uploaded file, claim the
// hash (dropping duplicates), detect each sheet's header row, sample the whole
// sheet, and build every sheet's plan — from a remembered mapping when the
// layout is known, otherwise from the LLM with a fallback to an empty plan.
// Then either the review, or (when every sheet is skipped or covered by a
// remembered plan that needs no defaults) straight to splitting.
package pipeline

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/events"
	"gyver/internal/llm"
	"gyver/internal/pipeline/plan"
	"gyver/internal/pipeline/reader"
	"gyver/internal/telemetry"
)

// StageProfile is the FailTerminal stage name of the profile job.
const StageProfile = "profile"

// plan_source values stored on import_sheets.
const (
	SourceMemory = "memory" // plan came from import_mappings
	SourceLLM    = "llm"    // plan came from the LLM (fallback included)
	SourceNone   = "none"   // skip sheet decided in code, no plan was made
)

// malformed or failed response (design: "retry twice"), then the empty plan.

// ProfileDeps is what the profile stage needs. EnqueueSplit inserts the SplitArgs
// job in the caller's transaction, so the transition to splitting, the sheet
// rows and the split job commit together.
type ProfileDeps struct {
	DB       *db.DB
	LLM      llm.Client
	Tel      *telemetry.Client
	Cfg      config.Config
	Pipeline Config

	EnqueueSplit func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error

	// IsFinalAttempt is true when the job is on its last attempt: a failure
	// then ends the stage through FailTerminal instead of retrying
	// (River retries every earlier failure).
	IsFinalAttempt bool
}

// job is the import_jobs row the stage works on.
type job struct {
	ID         uuid.UUID `db:"id"`
	StorageKey string    `db:"storage_key"`
	FileName   string    `db:"file_name"`
	FileExt    string    `db:"file_ext"`
	FileSize   int64     `db:"file_size"`
	DistinctP  *string   `db:"posthog_distinct_id"`
	SessionP   *string   `db:"posthog_session_id"`
	DistinctID string    `db:"-"`
	SessionID  string    `db:"-"`
}

// RunProfile drives one import through the profile stage. It returns nil once the
// import reached a terminal or waiting state; a returned error means the
// stage's bookkeeping itself failed (River retries it).
func RunProfile(ctx context.Context, deps ProfileDeps, importJobID uuid.UUID) error {
	start := time.Now()

	// 1. uploaded → profiling. From profiling too: a retry of a crashed
	// attempt re-enters cleanly. Anything else (cancelled, failed, already
	// moved on) means this attempt has nothing to do.
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		return Transition(ctx, tx, importJobID,
			[]Status{StatusUploaded, StatusProfiling}, StatusProfiling)
	})
	var wrong ErrWrongState
	if errors.As(err, &wrong) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("profile: enter profiling: %w", err)
	}

	j, err := profileLoadJob(ctx, deps.DB, importJobID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // the import is gone; nothing to profile
	}
	if err != nil {
		return err
	}

	// 2. Stream the SHA-256 over the file and claim the hash. The partial
	// unique index makes a second live import of the same file lose here.
	hash, err := hashFile(ctx, j.StorageKey)
	if err != nil {
		return deps.fail(ctx, importJobID, err)
	}
	outcome, err := deps.claimHash(ctx, importJobID, hash, j)
	if err != nil {
		return deps.fail(ctx, importJobID, err)
	}
	if outcome != claimOK {
		// duplicate: handled (cancelled + notified); gone: the import left
		// 'profiling' between the transition and the claim — both clean exits.
		return nil
	}
	deps.captureUploaded(ctx, j)

	// 3. Per sheet: header detection, the signature and one sampling pass.
	seed := binary.LittleEndian.Uint64(hash[:8])
	sheets, err := deps.sampleSheets(ctx, importJobID, j, seed)
	if err != nil {
		return deps.fail(ctx, importJobID, err)
	}

	// 4-5. Plans: remembered mappings first, then the LLM per unknown sheet.
	if err := deps.planSheets(ctx, importJobID, j, sheets, seed); err != nil {
		return deps.fail(ctx, importJobID, err)
	}

	// 6-7. Persist the sheet rows and move on: straight to splitting when
	// every sheet is skip or covered by a remembered plan that needs no
	// defaults, else to the review.
	if err := deps.finish(ctx, importJobID, sheets); err != nil {
		return deps.fail(ctx, importJobID, err)
	}

	// 8. Telemetry.
	deps.captureProfiled(ctx, j, sheets, time.Since(start))
	return nil
}

func profileLoadJob(ctx context.Context, d *db.DB, id uuid.UUID) (job, error) {
	var j job
	err := d.X.NewQuery(`SELECT id, storage_key, file_name, file_ext, file_size,
		posthog_distinct_id, posthog_session_id
		FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).One(&j)
	if err != nil {
		return job{}, fmt.Errorf("profile: load import %s: %w", id, err)
	}
	if j.DistinctP != nil {
		j.DistinctID = *j.DistinctP
	}
	if j.SessionP != nil {
		j.SessionID = *j.SessionP
	}
	return j, nil
}

// hashFile streams the file into a SHA-256.
func hashFile(ctx context.Context, path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("profile: open %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, fmt.Errorf("profile: hash %s: %w", path, err)
	}
	return h.Sum(nil), nil
}

// claimOutcome is what claiming the file hash led to.
type claimOutcome int

const (
	claimOK        claimOutcome = iota // hash claimed, profiling continues
	claimDuplicate                     // lost the claim: duplicate handling done
	claimGone                          // the import left 'profiling' in between
)

// claimHash claims the file hash under the partial unique index
// (import_jobs_file_sha256_live_idx).
func (deps ProfileDeps) claimHash(ctx context.Context, id uuid.UUID, hash []byte, j job) (claimOutcome, error) {
	for attempt := 0; attempt < 3; attempt++ {
		var claimed int
		err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
			return tx.X.NewQuery(`UPDATE import_jobs SET file_sha256 = {:hash}
				WHERE id = {:id}::uuid AND status = 'profiling'
				RETURNING 1`).
				Bind(dbx.Params{"hash": hash, "id": id}).WithContext(ctx).Row(&claimed)
		})
		switch {
		case err == nil:
			return claimOK, nil
		case errors.Is(err, sql.ErrNoRows):
			// The import left 'profiling' between the transition and here
			// (cancelled by the user): this attempt is done. Clean exit,
			// consistent with the transition step's ErrWrongState handling.
			return claimGone, nil
		case db.IsUnique(err, "import_jobs_file_sha256_live_idx"):
			handled, derr := deps.markDuplicate(ctx, id, hash, j)
			if derr != nil {
				return claimOK, derr
			}
			if handled {
				return claimDuplicate, nil
			}
			// The holder vanished between the violation and the lookup
			// (it turned failed/cancelled): try to claim again.
			continue
		default:
			return claimOK, fmt.Errorf("profile: claim hash: %w", err)
		}
	}
	return claimOK, errors.New("profile: could not claim the file hash")
}

// markDuplicate records the losing import as a duplicate of the holder and
// ends it: duplicate_of set, cancelled, a duplicate_upload notification, and
// the uploaded file removed. It reports false when no live holder exists (the
// caller may retry the claim).
func (deps ProfileDeps) markDuplicate(ctx context.Context, id uuid.UUID, hash []byte, j job) (bool, error) {
	var holder struct {
		ID         uuid.UUID  `db:"id"`
		Status     string     `db:"status"`
		FinishedAt *time.Time `db:"finished_at"`
	}
	err := deps.DB.X.NewQuery(`SELECT id, status::text AS status, finished_at
		FROM import_jobs
		WHERE file_sha256 = {:hash} AND status NOT IN ('failed', 'cancelled')
		LIMIT 1`).
		Bind(dbx.Params{"hash": hash}).WithContext(ctx).One(&holder)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("profile: look up duplicate holder: %w", err)
	}

	title := "This file is already being imported"
	if holder.Status == "completed" {
		when := time.Now()
		if holder.FinishedAt != nil {
			when = *holder.FinishedAt
		}
		title = "This file was already imported on " + when.Format("2006-01-02")
	}

	err = deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		if _, err := tx.X.NewQuery(`UPDATE import_jobs SET duplicate_of = {:holder}::uuid
			WHERE id = {:id}::uuid`).
			Bind(dbx.Params{"holder": holder.ID, "id": id}).WithContext(ctx).Execute(); err != nil {
			return err
		}
		if err := Transition(ctx, tx, id, []Status{StatusProfiling}, StatusCancelled); err != nil {
			return err
		}
		_, err := events.Notify(ctx, tx, events.Notification{
			Kind:        "duplicate_upload",
			ImportJobID: &id,
			Title:       title,
			Payload: map[string]any{
				"duplicate_of":  holder.ID.String(),
				"holder_status": holder.Status,
			},
		})
		return err
	})
	if err != nil {
		return false, fmt.Errorf("profile: mark duplicate of %s: %w", holder.ID, err)
	}

	// The tus upload file (and its .info sidecar) is no longer needed.
	removeFile(j.StorageKey)

	// Funnel event: the duplicate never reaches the review, so the profile
	// stage is the one place it can be counted. Only allow-listed props: the
	// import id and the holder it points at.
	if deps.Tel != nil {
		deps.Tel.Capture(deps.telemCtx(ctx, j), "import_duplicate_upload", map[string]any{
			"import_job_id": id.String(),
			"duplicate_of":  holder.ID.String(),
		})
	}
	return true, nil
}

func removeFile(path string) {
	for _, p := range []string{path, path + ".info"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("profile: remove upload file", "path", p, "err", err)
		}
	}
}

// sheetWork is one sheet's collected sample plus the plan built for it.
type sheetWork struct {
	index     int
	name      string
	result    Result
	signature []byte
	plan      plan.Sheet
	source    string
	mappingID *uuid.UUID
	// needsReview marks a sheet with content the pipeline could not
	// classify with confidence: the header heuristic missed it and it still
	// ended up skipped (the LLM was unreachable, unparseable, or proposed a
	// skip without a header anchor). Any such sheet forces the review — an
	// import must never silently become a no-op.
	needsReview bool
	// planOriginal is the proposal as received (the LLM's answer before
	// validation and header-row fixes, or the remembered mapping's plan).
	// Stored on import_sheets.plan_original so confirm can measure how much
	// the user changed it; a code-decided skip leaves it the empty plan.
	planOriginal plan.Sheet
}

// heartbeat beats the import's updated_at during long stages (the sampling
// pass calls it every 10,000 rows).
func (deps ProfileDeps) heartbeat(id uuid.UUID) SampleHeartbeat {
	return func(ctx context.Context) error {
		return Heartbeat(ctx, deps.DB, id)
	}
}

// sampleSheets opens the workbook and runs one sampling pass per sheet, with
// a heartbeat every 10,000 rows.
func (deps ProfileDeps) sampleSheets(ctx context.Context, id uuid.UUID, j job, seed uint64) ([]sheetWork, error) {
	wb, err := reader.Open(j.StorageKey, j.FileExt)
	if err != nil {
		return nil, fmt.Errorf("profile: open workbook: %w", err)
	}
	defer wb.Close()

	heartbeat := deps.heartbeat(id)

	names := wb.Sheets()
	sheets := make([]sheetWork, 0, len(names))
	for i, name := range names {
		rows, err := wb.Rows(name)
		if err != nil {
			return nil, fmt.Errorf("profile: rows of sheet %q: %w", name, err)
		}
		res, err := Pass(ctx, rows, seed, heartbeat)
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil, fmt.Errorf("profile: sample sheet %q: %w", name, err)
		}
		// No signature without a header row: a NULL header_signature (not
		// the hash of an empty header list) keeps the mapping space clean.
		var signature []byte
		if res.HeaderRow >= 0 {
			signature = Signature(res.Header)
		}
		sheets = append(sheets, sheetWork{
			index:     i,
			name:      name,
			result:    res,
			signature: signature,
		})
	}
	return sheets, nil
}

// planSheets fills every sheet's plan:
//
//   - a sheet with a header row and no data rows (zero content) skips without
//     an LLM call;
//   - a sheet with NO detected header and no content skips without an LLM
//     call — content means RowCount > 0 or any non-empty cell in the scanned
//     rows (see Result.AnyContent);
//   - a sheet with NO detected header but WITH content goes to the LLM with
//     the "header row: none detected" prompt; when the LLM proposes a header
//     row, the sampling pass is re-run with it so fill counts, samples and
//     the signature come from the right header. If the LLM is unreachable or
//     unparseable, or it skips such a sheet, the sheet is marked for review
//     (see needsReview) instead of vanishing silently;
//   - a known header signature attaches its remembered mapping;
//   - anything else asks the LLM, falling back to the empty plan after the
//     retries.
func (deps ProfileDeps) planSheets(ctx context.Context, id uuid.UUID, j job, sheets []sheetWork, seed uint64) error {
	// Summaries first: every sheet's name, signature and row count, so the
	// LLM can spot continuations. Updated in place when a re-driven pass
	// changes a sheet's numbers.
	summaries := make([]SheetSummary, len(sheets))
	refreshSummary := func(i int) {
		sig := ""
		if sheets[i].signature != nil {
			sig = hex.EncodeToString(sheets[i].signature[:8])
		}
		summaries[i] = SheetSummary{Name: sheets[i].name, Signature: sig, Rows: sheets[i].result.RowCount}
	}
	for i := range sheets {
		refreshSummary(i)
	}

	for i := range sheets {
		s := &sheets[i]
		others := append([]SheetSummary(nil), summaries[:i]...)
		others = append(others, summaries[i+1:]...)

		switch {
		case s.result.HeaderRow >= 0 && s.result.RowCount == 0:
			// Header row, nothing under it: skip in code, no LLM call.
			reason := "no data rows"
			s.plan = plan.Sheet{Role: plan.RoleSkip, SkipReason: &reason, HeaderRow: s.result.HeaderRow + 1}
			s.source = SourceNone

		case s.result.HeaderRow < 0 && !s.result.AnyContent:
			// Nothing in the sheet at all: skip in code, no LLM call.
			reason := "no data rows"
			s.plan = plan.Sheet{Role: plan.RoleSkip, SkipReason: &reason}
			s.source = SourceNone

		case s.result.HeaderRow < 0:
			// Content the heuristic could not anchor: the LLM decides the
			// role and the header row from the raw rows.
			deps.planUnanchoredSheet(ctx, id, j, s, others, seed)
			refreshSummary(i)

		default:
			if m, ok, err := deps.lookupMapping(ctx, s.signature); err != nil {
				return err
			} else if ok {
				p := m.Plan.V
				p.Defaults = nil // a remembered plan never carries sheet defaults
				if p.HeaderRow <= 0 {
					p.HeaderRow = s.result.HeaderRow + 1
				}
				s.plan, s.source, s.mappingID = p, SourceMemory, &m.ID
				s.planOriginal = m.Plan.V // the mapping's plan, as remembered
			} else {
				p, ok := deps.llmPlan(ctx, id, s, others)
				received := p // as received, before validation and header fixes
				if !ok {
					p = plan.EmptyPlan(s.result.Header)
					received = p // the empty fallback is what the user will see
				}
				if p.HeaderRow <= 0 {
					p.HeaderRow = s.result.HeaderRow + 1
				}
				p.Defaults = nil // the LLM never proposes sheet defaults
				for _, w := range plan.Validate(&p, s.result.Columns) {
					slog.WarnContext(ctx, "profile: plan validation",
						"import_job_id", id, "sheet", s.name, "warning", w)
				}
				s.plan, s.planOriginal, s.source = p, received, SourceLLM
			}
		}

		// The plan carries its sheet's name: the confirm check and the
		// review screen can then name it.
		s.plan.Name = s.name
	}
	return nil
}

// planUnanchoredSheet plans one sheet whose header row the heuristic did not
// find but which holds content. The LLM sees the raw rows and proposes the
// role and header row; a proposed header row re-drives the sampling pass. If
// the LLM fails, proposes a skip, or its header row turns out empty, the
// sheet is skipped with plan_source "llm" and marked for review.
func (deps ProfileDeps) planUnanchoredSheet(ctx context.Context, id uuid.UUID, j job, s *sheetWork, others []SheetSummary, seed uint64) {
	p, ok := deps.llmPlan(ctx, id, s, others)
	if !ok {
		// No proposal ever arrived: the empty plan_original stays, and the
		// confirm metric counts every mapped column as changed.
		s.skipWithReview("no header row detected", true)
		return
	}
	s.planOriginal = p // as received, before the re-sample and validation
	if p.Role == plan.RoleSkip {
		if p.SkipReason == nil || *p.SkipReason == "" {
			reason := "unrecognised layout"
			p.SkipReason = &reason
		}
		s.plan, s.source = p, SourceLLM
		s.needsReview = true
		return
	}

	if p.HeaderRow > 0 {
		// Re-drive the sampling pass from the proposed header row so fill
		// counts, samples and the signature come from the right header.
		wb, err := reader.Open(j.StorageKey, j.FileExt)
		if err == nil {
			var rows reader.Rows
			rows, err = wb.Rows(s.name)
			if err == nil {
				var res Result
				res, err = PassWithHeader(ctx, rows, seed, deps.heartbeat(id), p.HeaderRow-1)
				if cerr := rows.Close(); err == nil {
					err = cerr
				}
				if err == nil {
					s.result = res
					if res.HeaderRow >= 0 {
						s.signature = Signature(res.Header)
					}
				}
			}
			if cerr := wb.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			// The proposal cannot be anchored (out of the scanned rows, or
			// the re-read failed): treat like an unusable answer.
			slog.WarnContext(ctx, "profile: cannot re-sample with the proposed header row",
				"import_job_id", id, "sheet", s.name, "header_row", p.HeaderRow, "err", err)
			s.skipWithReview("no header row detected", true)
			return
		}
	}

	if s.result.RowCount == 0 {
		// The proposed header row has no data under it.
		s.skipWithReview("no data rows", true)
		return
	}

	if p.HeaderRow <= 0 {
		p.HeaderRow = s.result.HeaderRow + 1
	}
	p.Defaults = nil
	for _, w := range plan.Validate(&p, s.result.Columns) {
		slog.WarnContext(ctx, "profile: plan validation",
			"import_job_id", id, "sheet", s.name, "warning", w)
	}
	s.plan, s.source = p, SourceLLM
}

// skipWithReview ends an unanchored sheet as skipped and marks it, so the
// import stops at the review instead of silently dropping content.
func (s *sheetWork) skipWithReview(reason string, review bool) {
	s.plan = plan.Sheet{Role: plan.RoleSkip, SkipReason: &reason}
	if s.result.HeaderRow >= 0 {
		s.plan.HeaderRow = s.result.HeaderRow + 1
	}
	s.source = SourceLLM
	s.needsReview = review
}

type mappingRow struct {
	ID   uuid.UUID            `db:"id"`
	Plan db.JSONB[plan.Sheet] `db:"plan"`
}

// lookupMapping finds the remembered plan for a header signature.
func (deps ProfileDeps) lookupMapping(ctx context.Context, sig []byte) (mappingRow, bool, error) {
	if sig == nil {
		return mappingRow{}, false, nil
	}
	var m mappingRow
	err := deps.DB.X.NewQuery(`SELECT id, plan, last_used_at FROM import_mappings
		WHERE header_signature = {:sig}`).
		Bind(dbx.Params{"sig": sig}).WithContext(ctx).One(&m)
	if errors.Is(err, sql.ErrNoRows) {
		return mappingRow{}, false, nil
	}
	if err != nil {
		return mappingRow{}, false, fmt.Errorf("profile: look up mapping: %w", err)
	}
	return m, true, nil
}

// llmPlan asks the LLM for one sheet's plan, retrying twice on a malformed or
// failed response. The second return is false when every attempt failed.
func (deps ProfileDeps) llmPlan(ctx context.Context, id uuid.UUID, s *sheetWork, others []SheetSummary) (plan.Sheet, bool) {
	if deps.LLM == nil {
		slog.ErrorContext(ctx, "profile: no LLM client configured",
			"import_job_id", id, "sheet", s.name)
		return plan.Sheet{}, false
	}

	input := SheetInput{
		Name:      s.name,
		Rows:      s.result.RowCount,
		HeaderRow: s.result.HeaderRow + 1,
		Head:      s.result.Head,
		Header:    s.result.Header,
		Samples:   s.result.Rows,
		Fill:      s.result.Fill,
		Distinct:  s.result.Distinct,
		Kept:      KeptColumns(s.result),
	}
	system, user := Build(input, others)

	var lastErr error
	for attempt := 0; attempt < deps.Pipeline.orDefaults().LLMAttempts; attempt++ {
		resp, err := deps.LLM.Complete(ctx, llm.Request{
			TraceID:    id.String(),
			System:     system,
			User:       user,
			SchemaName: SchemaName,
			Schema:     plan.LLMSchema(),
		})
		if err != nil {
			lastErr = err
			continue
		}
		var p plan.Sheet
		if err := json.Unmarshal(resp.JSON, &p); err != nil {
			lastErr = fmt.Errorf("plan response is not valid JSON: %w", err)
			continue
		}
		if !slices.Contains(plan.AllRoles(), p.Role) {
			lastErr = fmt.Errorf("plan response has unknown role %q", p.Role)
			continue
		}
		return p, true
	}
	slog.WarnContext(ctx, "profile: LLM plan failed, falling back to the empty plan",
		"import_job_id", id, "sheet", s.name, "err", lastErr)
	return plan.Sheet{}, false
}

// KeptColumns lists the raw column indexes with data: the pruned (empty)
// columns stay out of the prompt.
func KeptColumns(res Result) []int {
	var out []int
	for i, fill := range res.Fill {
		if fill > 0 {
			out = append(out, i)
		}
	}
	return out
}

// finish persists the sheet rows and moves the import on. Every sheet is
// either skipped or covered by a remembered plan that needs no defaults
// (its confirm check has no fatal), and no sheet is marked for review, →
// splitting plus the split job, in the same transaction. Otherwise →
// awaiting_review with a review_ready notification.
//
// The review is forced when any sheet carries content that ended up skipped
// without a trustworthy classification (needsReview): an import whose every
// sheet silently evaporates must never reach splitting unseen.
func (deps ProfileDeps) finish(ctx context.Context, id uuid.UUID, sheets []sheetWork) error {
	ready := true
	totalRows := int64(0)
	kept, pruned := 0, 0
	// sources is a request-scoped set of the upload's source names (the key
	// set follows the file, so a map set is the right structure).
	sources := map[string]bool{}
	for _, s := range sheets {
		totalRows += int64(s.result.RowCount)
		kept += len(KeptColumns(s.result))
		pruned += len(s.result.Fill) - len(KeptColumns(s.result))
		sources[s.source] = true
		if s.needsReview {
			ready = false
			continue
		}
		if s.plan.Role == plan.RoleSkip {
			continue
		}
		if s.source != SourceMemory || len(s.plan.Defaults) > 0 {
			ready = false
			continue
		}
		if fatal, _ := plan.ConfirmCheck([]plan.Sheet{s.plan}); len(fatal) > 0 {
			ready = false
		}
	}

	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		// A retry of a crashed attempt may find sheets from before; they
		// are only ever written here, so a clean re-insert is safe.
		if _, err := tx.X.NewQuery(`DELETE FROM import_sheets WHERE import_job_id = {:id}::uuid`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Execute(); err != nil {
			return err
		}

		for _, s := range sheets {
			var headerRow any
			if s.result.HeaderRow >= 0 {
				headerRow = s.result.HeaderRow + 1
			}
			var signature any
			if s.signature != nil {
				signature = s.signature
			}
			var mappingID any
			if s.mappingID != nil {
				mappingID = *s.mappingID
			}
			if _, err := tx.X.NewQuery(`INSERT INTO import_sheets
				(import_job_id, sheet_index, sheet_name, role, header_row, header_signature,
				 mapping_id, plan, plan_original, plan_source, samples, column_stats, total_rows)
				VALUES (
					{:job}::uuid, {:idx}, {:name}, {:role}::sheet_role, {:header_row},
					{:signature}, {:mapping_id}::uuid, {:plan}::jsonb, {:plan_original}::jsonb, {:source},
					{:samples}::jsonb, {:stats}::jsonb, {:total_rows})`).
				Bind(dbx.Params{
					"job":           id,
					"idx":           s.index,
					"name":          s.name,
					"role":          string(s.plan.Role),
					"header_row":    headerRow,
					"signature":     signature,
					"mapping_id":    mappingID,
					"plan":          db.JSONB[plan.Sheet]{V: s.plan},
					"plan_original": db.JSONB[plan.Sheet]{V: s.planOriginal},
					"source":        s.source,
					"samples":       db.JSONB[samplesPayload]{V: samplesOf(s.result)},
					"stats":         db.JSONB[columnStats]{V: statsOf(s.result)},
					"total_rows":    s.result.RowCount,
				}).WithContext(ctx).Execute(); err != nil {
				return fmt.Errorf("profile: insert sheet %q: %w", s.name, err)
			}
		}

		for _, s := range sheets {
			if s.mappingID == nil {
				continue
			}
			if _, err := tx.X.NewQuery(`UPDATE import_mappings
				SET times_used = times_used + 1, last_used_at = now()
				WHERE id = {:id}::uuid`).
				Bind(dbx.Params{"id": *s.mappingID}).WithContext(ctx).Execute(); err != nil {
				return fmt.Errorf("profile: mark mapping used: %w", err)
			}
		}

		if _, err := tx.X.NewQuery(`UPDATE import_jobs SET total_rows = {:rows}
			WHERE id = {:id}::uuid`).
			Bind(dbx.Params{"rows": totalRows, "id": id}).WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("profile: set total_rows: %w", err)
		}

		if ready {
			if err := Transition(ctx, tx, id, []Status{StatusProfiling}, StatusSplitting); err != nil {
				return err
			}
			if deps.EnqueueSplit == nil {
				return errors.New("profile: no split enqueue configured")
			}
			return deps.EnqueueSplit(ctx, tx, id)
		}

		if err := Transition(ctx, tx, id, []Status{StatusProfiling}, StatusAwaitingReview); err != nil {
			return err
		}
		_, err := events.Notify(ctx, tx, events.Notification{
			Kind:        "review_ready",
			ImportJobID: &id,
			Title:       "Import ready for review",
			Payload:     map[string]any{"sheets": len(sheets)},
		})
		return err
	})
	if err != nil {
		return fmt.Errorf("profile: finish: %w", err)
	}
	return nil
}

// samplesPayload is the jsonb stored on import_sheets.samples: the head rows
// and the sampled rows (design: "The samples (head rows and sampled rows) are
// stored on import_sheets.samples").
type samplesPayload struct {
	Head [][]string   `json:"head"`
	Rows []SampledRow `json:"rows"`
}

func samplesOf(res Result) samplesPayload {
	return samplesPayload{Head: res.Head, Rows: res.Rows}
}

// columnStats is the jsonb stored on import_sheets.column_stats: the true
// non-empty count per column and the names of the pruned (empty) columns.
type columnStats struct {
	Fill   []int    `json:"fill"`
	Pruned []string `json:"pruned"`
}

func statsOf(res Result) columnStats {
	var pruned []string
	for i, fill := range res.Fill {
		if fill == 0 && i < len(res.Header) {
			pruned = append(pruned, res.Header[i])
		}
	}
	return columnStats{Fill: res.Fill, Pruned: pruned}
}

// fail applies the terminal rule (failed + notification) on the job's FINAL
// attempt and reports nil so River does not retry a finished failure; on an
// earlier attempt the raw error goes back to River for the retry. A cancelled
// context never terminal-fails the import: the bookkeeping runs on a detached
// context so a shutdown-time error still writes its state.
func (deps ProfileDeps) fail(ctx context.Context, id uuid.UUID, cause error) error {
	if !deps.IsFinalAttempt {
		return cause
	}
	if errors.Is(cause, context.Canceled) {
		ctx = context.WithoutCancel(ctx)
	}
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		return FailTerminal(ctx, tx, id, StageProfile, cause, nil, deps.failCapture())
	})
	if err != nil {
		return fmt.Errorf("profile: terminal failure for %s: %w", id, err)
	}
	return nil
}

// failCapture is the optional import_failed capture handed to FailTerminal
// (nil without a telemetry client).
func (deps ProfileDeps) failCapture() Capture {
	if deps.Tel == nil {
		return nil
	}
	return func(ctx context.Context, id uuid.UUID, stage string, cause error) {
		deps.Tel.Capture(ctx, "import_failed", map[string]any{
			"import_job_id": id.String(),
			"stage":         stage,
		})
	}
}

// telemetry context helpers: captures land on the uploading user.

func (deps ProfileDeps) telemCtx(ctx context.Context, j job) context.Context {
	if j.DistinctID != "" {
		return telemetry.WithImport(ctx, j.DistinctID, j.SessionID)
	}
	return ctx
}

func (deps ProfileDeps) captureUploaded(ctx context.Context, j job) {
	if deps.Tel == nil {
		return
	}
	deps.Tel.Capture(deps.telemCtx(ctx, j), "import_uploaded", map[string]any{
		"import_job_id": j.ID.String(),
		"file_size":     j.FileSize,
		"file_ext":      j.FileExt,
	})
}

func (deps ProfileDeps) captureProfiled(ctx context.Context, j job, sheets []sheetWork, took time.Duration) {
	if deps.Tel == nil {
		return
	}
	totalRows := int64(0)
	kept, pruned := 0, 0
	sourcesSet := map[string]bool{}
	for _, s := range sheets {
		totalRows += int64(s.result.RowCount)
		kept += len(KeptColumns(s.result))
		pruned += len(s.result.Fill) - len(KeptColumns(s.result))
		sourcesSet[s.source] = true
	}
	var sources []string
	for _, s := range []string{SourceMemory, SourceLLM, SourceNone} {
		if sourcesSet[s] {
			sources = append(sources, s)
		}
	}
	deps.Tel.Capture(deps.telemCtx(ctx, j), "import_profiled", map[string]any{
		"import_job_id":  j.ID.String(),
		"sheets":         len(sheets),
		"rows":           totalRows,
		"columns_kept":   kept,
		"columns_pruned": pruned,
		"plan_source":    strings.Join(sources, "+"),
		"duration_ms":    took.Milliseconds(),
	})
}
