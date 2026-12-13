// The process-chunk stage (design doc, Stage 3), the parallel heart of the
// pipeline: read one gzipped CSV chunk, apply the sheet's plan to each row
// (parse, defaults, full_name split), validate (issues, statuses, readiness
// flags, row hash), and stage the rows in one transaction — delete-then-insert
// makes a retried chunk rewrite itself whole, never half-written, never
// duplicated. The chunk whose counter update sees done_chunks == total_chunks
// moves the import to resolving and enqueues ResolveJob in the same
// transaction: the row lock serializes concurrent chunks, so exactly one of
// them does it. There is no database trigger.
package pipeline

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/shopspring/decimal"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/events"
	"gyver/internal/pipeline/parse"
	"gyver/internal/pipeline/plan"
	"gyver/internal/storage"
	"gyver/internal/telemetry"
)

// StageChunk is the FailTerminal stage name of the process-chunk job.
const StageChunk = "chunk"

// ChunkDeps is what the stage needs. EnqueueResolve inserts the ResolveArgs job and
// Complete completes the chunk job itself (river.JobCompleteTx); both are
// functions so RunChunk stays testable without a River client.
type ChunkDeps struct {
	DB       *db.DB
	Store    storage.Storage
	Tel      *telemetry.Client
	Cfg      config.Config
	Pipeline Config

	// CancelJobs cancels the import's outstanding River jobs in the same
	// transaction as a terminal failure (importer.CancelImportJobs).
	CancelJobs CancelJobs
	// EnqueueResolve inserts the ResolveArgs job in the caller's transaction.
	EnqueueResolve func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error
	// Complete completes the chunk job (river.JobCompleteTx).
	Complete func(ctx context.Context, tx *db.Tx) error
	// IsFinalAttempt is true when the job is on its last attempt: a failure
	// then ends the stage through FailTerminal instead of retrying
	// (River retries every earlier failure).
	IsFinalAttempt bool
}

// Issue is one row issue as stored in staged_rows.issues.
type Issue struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Raw     string `json:"raw"`
}

// Row statuses.
const (
	statusValid       = "valid"
	statusNeedsReview = "needs_review"
	statusError       = "error"
)

// stagedRow is one fully processed row, ready for the unnest insert.
// Data/Extra are schema-flexible by design: the keys are the sheet's plan
// targets (LLM-driven) plus the file's extra headers, stored as staged_rows
// jsonb. Issues re-serializes to an open-keyed array (code/field/raw/...)
// because each parser issues its own fields.
type stagedRow struct {
	RowNumber         int
	Status            string
	Data              map[string]any
	Extra             map[string]any
	Issues            []Issue
	PlacementReady    bool
	SubscriptionReady bool
	Hash              []byte
}

// chunkRow is the import_chunks row plus the import's status.
type chunkRow struct {
	ID           uuid.UUID `db:"id"`
	JobID        uuid.UUID `db:"import_job_id"`
	StorageKey   string    `db:"storage_key"`
	Status       string    `db:"chunk_status"`
	ImportStatus string    `db:"import_status"`
	SheetID      uuid.UUID `db:"import_sheet_id"`
}

// sheetPlan is the effective plan of the chunk's sheet.
type sheetPlan struct {
	Role       string               `db:"role"`
	Plan       db.JSONB[plan.Sheet] `db:"plan"`
	ParentID   *uuid.UUID           `db:"parent_id"`
	ParentPlan db.JSONB[plan.Sheet] `db:"parent_plan"`
}

// effective: a continuation sheet shares its parent's plan (columns and
// defaults). A continuation without a resolvable parent falls back to its own
// plan (confirm only warns about that).
func (s sheetPlan) effective() plan.Sheet {
	if s.Role == string(plan.RoleContinuation) && s.ParentID != nil {
		return s.ParentPlan.V
	}
	return s.Plan.V
}

// errGone marks the clean-exit cases: the chunk or the import is not in a
// state this attempt may touch.
var errGone = errors.New("chunk: import or chunk not actionable")

// RunChunk processes one chunk. It returns nil once the chunk is done, the import
// left processing, or the stage failed terminally; a returned error means the
// bookkeeping itself failed (River retries it).
func RunChunk(ctx context.Context, deps ChunkDeps, jobArgs ProcessChunkArgs, attempt int) error {
	// 1. Load the chunk with the import's status. The chunk must be pending
	// (idempotent retry: done chunks exit here) and the import must be
	// processing (the cancel guard: a cancelled import stops every chunk
	// before anything is written).
	c, err := loadChunk(ctx, deps.DB, jobArgs)
	if errors.Is(err, errGone) {
		return nil
	}
	if err != nil {
		return err
	}

	sp, err := loadPlan(ctx, deps.DB, c.SheetID)
	if err != nil {
		return err
	}
	p := sp.effective()

	// 2. Parse the chunk file into fully processed rows.
	rows, err := processRows(ctx, deps.Store, c.StorageKey, p)
	if err != nil {
		return deps.fail(ctx, c.JobID, err)
	}

	// 3. One transaction: replace the chunk's staged rows, mark the chunk
	// done, add the counters, and let the last chunk move the import on.
	var counters events.Counters
	err = deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		if _, err := tx.SQL.ExecContext(ctx,
			`DELETE FROM staged_rows WHERE chunk_id = $1`, c.ID); err != nil {
			return fmt.Errorf("chunk: delete staged rows of %s: %w", c.ID, err)
		}
		if _, err := tx.SQL.ExecContext(ctx, insertRowsSQL, unnestParams(c, rows)...); err != nil {
			return fmt.Errorf("chunk: stage rows of %s: %w", c.ID, err)
		}
		if _, err := tx.SQL.ExecContext(ctx,
			`UPDATE import_chunks SET status = 'done', attempts = $2, error = NULL WHERE id = $1`,
			c.ID, attempt); err != nil {
			return fmt.Errorf("chunk: mark chunk %s done: %w", c.ID, err)
		}

		var done, total int
		var processed, valid, review, failures int64
		err := tx.SQL.QueryRowContext(ctx, `UPDATE import_jobs SET
			processed_rows = processed_rows + $2,
			valid_rows = valid_rows + $3,
			needs_review_rows = needs_review_rows + $4,
			error_rows = error_rows + $5,
			done_chunks = done_chunks + 1
			WHERE id = $1
			RETURNING done_chunks, COALESCE(total_chunks, 0), processed_rows, valid_rows,
				needs_review_rows, error_rows`,
			c.JobID, len(rows),
			countOf(rows, statusValid), countOf(rows, statusNeedsReview), countOf(rows, statusError)).
			Scan(&done, &total, &processed, &valid, &review, &failures)
		if err != nil {
			return fmt.Errorf("chunk: add counters of %s: %w", c.ID, err)
		}

		// The row lock just taken serializes concurrent chunks, so exactly
		// one sees done == total. No database trigger; this is the only place
		// the last chunk is detected.
		if total > 0 && done == total {
			if err := Transition(ctx, tx, c.JobID,
				[]Status{StatusProcessing}, StatusResolving); err != nil {
				return fmt.Errorf("chunk: enter resolving: %w", err)
			}
			if deps.EnqueueResolve == nil {
				return errors.New("chunk: no resolve enqueue configured")
			}
			if err := deps.EnqueueResolve(ctx, tx, c.JobID); err != nil {
				return fmt.Errorf("chunk: enqueue resolve job: %w", err)
			}
		}

		if deps.Complete != nil {
			if err := deps.Complete(ctx, tx); err != nil {
				return fmt.Errorf("chunk: complete chunk job: %w", err)
			}
		}

		counters = events.Counters{
			ProcessedRows:   processed,
			ValidRows:       valid,
			NeedsReviewRows: review,
			ErrorRows:       failures,
			DoneChunks:      done,
			TotalChunks:     total,
		}
		return nil
	})
	var wrong ErrWrongState
	if errors.As(err, &wrong) {
		// The import left processing between the check and the transaction
		// (cancelled): this attempt is done. The staged rows roll back with
		// the transaction, so nothing is written behind a cancelled import.
		return nil
	}
	if err != nil {
		return deps.fail(ctx, c.JobID, err)
	}

	// 4. Progress, after the commit (Progress takes its own pooled
	// connection; see events.Progress).
	if err := events.Progress(ctx, deps.DB, c.JobID, counters); err != nil {
		// The chunk is committed; a lost progress notify is transient SSE
		// noise, not stage state — retrying could not re-send it anyway.
		slog.WarnContext(ctx, "chunk: progress notify failed",
			"import_job_id", c.JobID, "chunk_id", c.ID, "err", err)
	}
	return nil
}

// loadChunk fetches the chunk row joined with the import's status, deciding
// the clean-exit cases.
func loadChunk(ctx context.Context, d *db.DB, jobArgs ProcessChunkArgs) (chunkRow, error) {
	var c chunkRow
	err := d.X.NewQuery(`SELECT c.id, c.import_job_id, c.storage_key, c.status::text AS chunk_status,
		j.status::text AS import_status, c.import_sheet_id
		FROM import_chunks c
		JOIN import_sheets s ON s.id = c.import_sheet_id
		JOIN import_jobs j ON j.id = c.import_job_id
		WHERE j.id = {:job}::uuid AND s.sheet_index = {:sheet} AND c.chunk_index = {:chunk}`).
		Bind(dbx.Params{
			"job":   jobArgs.ImportJobID,
			"sheet": jobArgs.SheetIndex,
			"chunk": jobArgs.ChunkIndex,
		}).WithContext(ctx).One(&c)
	if errors.Is(err, sql.ErrNoRows) {
		// The chunk (or the whole import) is gone: nothing to do.
		return chunkRow{}, errGone
	}
	if err != nil {
		return chunkRow{}, fmt.Errorf("chunk: load chunk %d/%d of %s: %w",
			jobArgs.SheetIndex, jobArgs.ChunkIndex, jobArgs.ImportJobID, err)
	}
	if c.ImportStatus != string(StatusProcessing) {
		return chunkRow{}, errGone
	}
	if c.Status != "pending" {
		// Already done (idempotent retry): the chunk's rows and counters
		// exist exactly once. A failed chunk belongs to a failed import,
		// which the status check above already stopped.
		return chunkRow{}, errGone
	}
	return c, nil
}

func loadPlan(ctx context.Context, d *db.DB, sheetID uuid.UUID) (sheetPlan, error) {
	var sp sheetPlan
	err := d.X.NewQuery(`SELECT s.role::text AS role, s.plan, p.id AS parent_id, p.plan AS parent_plan
		FROM import_sheets s
		LEFT JOIN import_sheets p ON p.id = s.continuation_of
		WHERE s.id = {:id}::uuid`).
		Bind(dbx.Params{"id": sheetID}).WithContext(ctx).One(&sp)
	if err != nil {
		return sheetPlan{}, fmt.Errorf("chunk: load plan of sheet %s: %w", sheetID, err)
	}
	return sp, nil
}

func countOf(rows []stagedRow, status string) int64 {
	n := 0
	for _, r := range rows {
		if r.Status == status {
			n++
		}
	}
	return int64(n)
}

// insertRowsSQL stages the whole chunk in one statement and one round trip:
// plain database/sql through pgx's stdlib passes Go slices as Postgres arrays
// (see the design's "Database access"; no COPY). The status cast happens on
// the unnest's text[] parameter, so 'valid' lands as staged_row_status.
const insertRowsSQL = `INSERT INTO staged_rows (
	import_sheet_id, row_number, import_job_id, chunk_id, row_hash, status,
	data, extra, issues, placement_ready, subscription_ready)
SELECT * FROM unnest(
	$1::uuid[], $2::int[], $3::uuid[], $4::uuid[], $5::bytea[], $6::staged_row_status[],
	$7::jsonb[], $8::jsonb[], $9::jsonb[], $10::bool[], $11::bool[])`

func unnestParams(c chunkRow, rows []stagedRow) []any {
	sheetIDs := make([]uuid.UUID, len(rows))
	rowNums := make([]int, len(rows))
	jobIDs := make([]uuid.UUID, len(rows))
	chunkIDs := make([]uuid.UUID, len(rows))
	hashes := make([][]byte, len(rows))
	statuses := make([]string, len(rows))
	datas := make([]map[string]any, len(rows))
	extras := make([]map[string]any, len(rows))
	issues := make([][]map[string]any, len(rows))
	placement := make([]bool, len(rows))
	subscription := make([]bool, len(rows))
	for i, r := range rows {
		sheetIDs[i] = c.SheetID
		rowNums[i] = r.RowNumber
		jobIDs[i] = c.JobID
		chunkIDs[i] = c.ID
		hashes[i] = r.Hash
		statuses[i] = r.Status
		datas[i] = r.Data
		extras[i] = r.Extra
		issues[i] = issuesJSON(r.Issues)
		placement[i] = r.PlacementReady
		subscription[i] = r.SubscriptionReady
	}
	return []any{sheetIDs, rowNums, jobIDs, chunkIDs, hashes, statuses,
		datas, extras, issues, placement, subscription}
}

// issuesJSON turns the typed issues into the jsonb element shape
// ({field, code, message, raw}); an empty list stays an empty array.
func issuesJSON(in []Issue) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, i := range in {
		out = append(out, map[string]any{
			"field": i.Field, "code": i.Code, "message": i.Message, "raw": i.Raw,
		})
	}
	return out
}

// processRows reads the chunk file and applies the plan to every row.
func processRows(ctx context.Context, store storage.Storage, key string, p plan.Sheet) ([]stagedRow, error) {
	rc, err := store.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("chunk: open %s: %w", key, err)
	}
	defer rc.Close()
	gr, err := gzip.NewReader(rc)
	if err != nil {
		return nil, fmt.Errorf("chunk: decompress %s: %w", key, err)
	}
	defer gr.Close()
	cr := csv.NewReader(gr)
	cr.FieldsPerRecord = -1

	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("chunk: read header of %s: %w", key, err)
	}
	// The header maps positions to the plan's column indexes: "__row" first,
	// then c<idx> per kept column.
	positions := make([]int, 0, len(header)-1)
	for _, h := range header[1:] {
		if !strings.HasPrefix(h, "c") {
			return nil, fmt.Errorf("chunk: bad header field %q in %s", h, key)
		}
		idx, err := strconv.Atoi(h[1:])
		if err != nil {
			return nil, fmt.Errorf("chunk: bad header field %q in %s: %w", h, key, err)
		}
		positions = append(positions, idx)
	}
	byIndex := make(map[int]plan.Column, len(p.Columns))
	for _, c := range p.Columns {
		byIndex[c.Index] = c
	}

	out := make([]stagedRow, 0, 64)
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break // clean end
		}
		if err != nil {
			return nil, fmt.Errorf("chunk: read %s: %w", key, err)
		}
		rowNum, err := strconv.Atoi(rec[0])
		if err != nil {
			return nil, fmt.Errorf("chunk: bad row number %q in %s", rec[0], key)
		}
		out = append(out, processRow(byIndex, positions, rec, rowNum, p))
	}
	return out, nil
}

// processRow applies the plan to one row: parse each kept column, split a
// full_name, apply the sheet defaults, then validate.
func processRow(byIndex map[int]plan.Column, positions []int, rec []string, rowNum int, p plan.Sheet) stagedRow {
	sr := stagedRow{
		RowNumber: rowNum,
		Data:      map[string]any{},
		Extra:     map[string]any{},
		Issues:    []Issue{},
	}

	rawByTarget := map[plan.Target]string{}
	for pos, colIdx := range positions {
		raw := ""
		if pos+1 < len(rec) {
			raw = rec[pos+1]
		}
		c, ok := byIndex[colIdx]
		if !ok {
			continue
		}
		applyColumn(&sr, c, raw, rawByTarget)
	}
	applyDefaults(&sr, p, rawByTarget)
	validate(&sr, p, rawByTarget)

	// row_hash is the SHA-256 of the canonical JSON of data. json.Marshal
	// sorts map keys by design, so the hash is stable across attempts and
	// across rows that end with the same values.
	b, err := json.Marshal(sr.Data)
	if err != nil {
		// data holds only strings and string slices; this cannot fail.
		b = []byte("{}")
	}
	h := sha256.Sum256(b)
	sr.Hash = h[:]
	return sr
}

// applyColumn parses one cell onto its target.
func applyColumn(sr *stagedRow, c plan.Column, raw string, rawByTarget map[plan.Target]string) {
	if c.Target == plan.Ignore {
		return
	}
	rawByTarget[c.Target] = raw
	value, issue := parse.Run(c.Parser, c.ParserOptions, raw)

	if c.Target == plan.Extra {
		// Extra columns feed `extra`, keyed by header text; a parse failure
		// keeps the raw text (extra is informational, never validated).
		if issue != nil || value == nil {
			if raw != "" {
				sr.Extra[c.Header] = raw
			}
			return
		}
		if v, ok := canonical(value); ok {
			sr.Extra[c.Header] = v
		}
		return
	}

	if issue != nil {
		// Parser issues are added verbatim (unparseable / name_ambiguous /
		// out_of_range); the status logic below decides what they mean.
		sr.Issues = append(sr.Issues, Issue{
			Field:   string(c.Target),
			Code:    issue.Code,
			Message: issue.Message,
			Raw:     raw,
		})
		return
	}
	if value == nil {
		return // an empty cell never becomes a key
	}
	storeValue(sr, c.Target, value)
}

// storeValue writes one parsed value into data, splitting a full_name into
// its two candidate targets. A FullName parsed for account_manager.name
// stays one string: the account manager is a single name field, and writing
// it to the candidate's first/last (its only FullName branch otherwise)
// dropped the AM entirely and polluted the candidate's name.
func storeValue(sr *stagedRow, target plan.Target, value parse.Value) {
	if name, ok := value.(parse.FullName); ok {
		switch target {
		case plan.AccountManagerName:
			sr.Data[string(target)] = strings.TrimSpace(name.First + " " + name.Last)
		default:
			sr.Data[string(plan.CandidateFirstName)] = name.First
			sr.Data[string(plan.CandidateLastName)] = name.Last
		}
		return
	}
	v, ok := canonical(value)
	if !ok {
		return
	}
	sr.Data[string(target)] = v
}

// canonical turns a parsed value into the JSON value staged_rows stores:
// dates as ISO strings, decimals as plain strings (money is never a JSON
// number), ints as decimal strings, bools as "true"/"false", email lists as
// JSON arrays of strings.
func canonical(value parse.Value) (any, bool) {
	switch v := value.(type) {
	case nil:
		return nil, false
	case string:
		return v, true
	case int64:
		return strconv.FormatInt(v, 10), true
	case decimal.Decimal:
		return v.String(), true
	case time.Time:
		return v.Format("2006-01-02"), true
	case bool:
		if v {
			return "true", true
		}
		return "false", true
	case []string:
		return v, true
	default:
		return fmt.Sprintf("%v", v), true
	}
}

// applyDefaults fills the targets whose value is missing from the sheet's
// defaults, which count toward readiness like column values. A default is
// parsed with the same parser as the target's column when one exists;
// otherwise renewal_day uses the int parser and everything else text. (A bare
// number like a default fee percentage "15" therefore stays its plain text;
// every downstream decimal parse handles that string the same way.)
func applyDefaults(sr *stagedRow, p plan.Sheet, rawByTarget map[plan.Target]string) {
	parsers := map[plan.Target]plan.Column{}
	for _, c := range p.Columns {
		if c.Target != plan.Ignore && c.Target != plan.Extra {
			if _, ok := parsers[c.Target]; !ok {
				parsers[c.Target] = c
			}
		}
	}

	for target, def := range p.Defaults {
		if _, ok := sr.Data[string(target)]; ok {
			continue // defaults only fill missing values
		}
		parser, opts := plan.ParserText, map[string]any(nil)
		if col, ok := parsers[target]; ok {
			parser, opts = col.Parser, col.ParserOptions
		} else if target == plan.SubscriptionRenewDay {
			parser = plan.ParserInt
		}
		value, issue := parse.Run(parser, opts, def)
		if issue != nil {
			sr.Issues = append(sr.Issues, Issue{
				Field:   string(target),
				Code:    issue.Code,
				Message: "sheet default: " + issue.Message,
				Raw:     def,
			})
			continue
		}
		if value == nil {
			continue
		}
		rawByTarget[target] = def
		storeValue(sr, target, value)
	}
}

// validate computes the Stage 3 checks and the row's status and readiness
// flags. Every issue appends {field, code, message, raw}; the stored fee is
// always computed, so the file's fee_amount is only a check.
func validate(sr *stagedRow, p plan.Sheet, rawByTarget map[plan.Target]string) {
	at := func(t plan.Target) (string, bool) {
		v, ok := sr.Data[string(t)].(string)
		return v, ok && v != ""
	}
	mapped := func(t plan.Target) bool {
		for _, c := range p.Columns {
			if c.Target == t {
				return true
			}
		}
		_, ok := p.Defaults[t]
		return ok
	}

	_, clientOK := at(plan.ClientName)
	_, firstOK := at(plan.CandidateFirstName)
	_, lastOK := at(plan.CandidateLastName)
	candidateOK := firstOK && lastOK
	_, amOK := at(plan.AccountManagerName)
	_, signedOK := at(plan.PlacementSignedAt)
	_, pctOK := at(plan.PlacementFeePercent)

	// ral_missing: the sheet maps the RAL and this row's RAL is NULL (a
	// default would have filled it). Fixable → needs_review; RAL stays the
	// one placement field allowed to be missing.
	if mapped(plan.PlacementRAL) {
		if _, ok := at(plan.PlacementRAL); !ok {
			sr.Issues = append(sr.Issues, Issue{
				Field: string(plan.PlacementRAL), Code: "ral_missing",
				Message: "the RAL is missing",
			})
		}
	}

	// end_before_start: both dates set and the end before the start. A row
	// that would break the placement CHECK is never placement_ready, so the
	// commit cannot hit the constraint.
	endBeforeStart := false
	start, startOK := at(plan.PlacementStartDate)
	end, endOK := at(plan.PlacementEndDate)
	if startOK && endOK && end < start {
		endBeforeStart = true
		sr.Issues = append(sr.Issues, Issue{
			Field: string(plan.PlacementEndDate), Code: "end_before_start",
			Message: "end " + end + " is before start " + start,
			Raw:     rawByTarget[plan.PlacementEndDate],
		})
	}

	// subscription_incomplete: the sheet maps subscription fields but this
	// row lacks one of the three the entity requires.
	subscriptionIncomplete := false
	if sheetMapsPrefix(p, "subscription.") {
		var missing []string
		for _, t := range []plan.Target{plan.SubscriptionAmount, plan.SubscriptionRenewDay, plan.SubscriptionStartedAt} {
			if _, ok := at(t); !ok {
				missing = append(missing, string(t))
			}
		}
		if len(missing) > 0 {
			subscriptionIncomplete = true
			sr.Issues = append(sr.Issues, Issue{
				Field: "subscription", Code: "subscription_incomplete",
				Message: "subscription fields mapped but missing: " + strings.Join(missing, ", "),
			})
		}
	}

	// renewal_day_out_of_range: parsed but outside 1..28.
	renewalDayInRange := false
	if renew, ok := at(plan.SubscriptionRenewDay); ok {
		if d, err := decimal.NewFromString(renew); err == nil && d.IsInteger() {
			if day := int(d.IntPart()); day >= 1 && day <= 28 {
				renewalDayInRange = true
			} else {
				sr.Issues = append(sr.Issues, Issue{
					Field: string(plan.SubscriptionRenewDay), Code: "renewal_day_out_of_range",
					Message: "renewal day " + renew + " is outside 1..28",
					Raw:     rawByTarget[plan.SubscriptionRenewDay],
				})
			}
		}
	}

	// fee_mismatch: the file's fee differs from ral × pct / 100 by more than
	// €1. The stored fee is always computed; the file's value is only a check.
	if feeAmt, feeOK := at(plan.PlacementFeeAmount); feeOK {
		ral, ralOK := at(plan.PlacementRAL)
		pct, pctOK := at(plan.PlacementFeePercent)
		if ralOK && pctOK {
			ralD, err1 := decimal.NewFromString(ral)
			pctD, err2 := decimal.NewFromString(pct)
			feeD, err3 := decimal.NewFromString(feeAmt)
			if err1 == nil && err2 == nil && err3 == nil {
				expected := ralD.Mul(pctD).Div(decimal.NewFromInt(100))
				if feeD.Sub(expected).Abs().GreaterThan(decimal.NewFromInt(1)) {
					sr.Issues = append(sr.Issues, Issue{
						Field: string(plan.PlacementFeeAmount), Code: "fee_mismatch",
						Message: fmt.Sprintf("fee %s differs from ral × %s%% = %s",
							feeAmt, pct, expected.String()),
						Raw: rawByTarget[plan.PlacementFeeAmount],
					})
				}
			}
		}
	}

	// invoiced_amount_unknown: the fee is already invoiced but neither a RAL
	// nor a fee_amount says how much was invoiced.
	if invoiced, ok := at(plan.PlacementFeeInvoiced); ok && invoiced == "true" {
		_, ralOK := at(plan.PlacementRAL)
		_, feeOK := at(plan.PlacementFeeAmount)
		if !ralOK && !feeOK {
			sr.Issues = append(sr.Issues, Issue{
				Field: string(plan.PlacementFeeInvoiced), Code: "invoiced_amount_unknown",
				Message: "the fee is invoiced but neither a RAL nor a fee amount is known",
			})
		}
	}

	// Readiness flags: everything the entity requires, from columns or sheet
	// defaults. RAL is the only placement field allowed to be missing.
	_, amountOK := at(plan.SubscriptionAmount)
	_, startedOK := at(plan.SubscriptionStartedAt)
	sr.PlacementReady = clientOK && candidateOK && amOK && signedOK && pctOK && !endBeforeStart
	sr.SubscriptionReady = clientOK && amountOK && renewalDayInRange && startedOK && !subscriptionIncomplete

	// Status: error when the row cannot identify anything at all (no client
	// identity AND no candidate identity — which includes all identity fields
	// unparseable); needs_review while fixable issues remain; valid otherwise.
	switch {
	case !clientOK && !candidateOK:
		sr.Status = statusError
	case len(sr.Issues) > 0:
		sr.Status = statusNeedsReview
	default:
		sr.Status = statusValid
	}
}

// sheetMapsPrefix reports whether the sheet maps any target with the prefix
// (columns or defaults).
func sheetMapsPrefix(p plan.Sheet, prefix string) bool {
	for _, c := range p.Columns {
		if c.Target != plan.Ignore && c.Target != plan.Extra && strings.HasPrefix(string(c.Target), prefix) {
			return true
		}
	}
	for t := range p.Defaults {
		if strings.HasPrefix(string(t), prefix) {
			return true
		}
	}
	return false
}

// fail applies the terminal rule (failed + notification + cancel outstanding
// jobs) on the job's FINAL attempt and reports nil so River does not retry a
// finished failure; on an earlier attempt the raw error goes back to River for
// the retry — one bad chunk never fails the whole import on its first error.
// A cancelled context never terminal-fails the import: the bookkeeping runs on
// a detached context so a shutdown-time error still writes its state.
func (deps ChunkDeps) fail(ctx context.Context, importJobID uuid.UUID, cause error) error {
	if !deps.IsFinalAttempt {
		return cause
	}
	if errors.Is(cause, context.Canceled) {
		ctx = context.WithoutCancel(ctx)
	}
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		return FailTerminal(ctx, tx, importJobID, StageChunk, cause, deps.CancelJobs, deps.failCapture())
	})
	if err != nil {
		return fmt.Errorf("chunk: terminal failure for %s: %w", importJobID, err)
	}
	return nil
}

// failCapture is the optional import_failed capture handed to FailTerminal
// (nil without a telemetry client).
func (deps ChunkDeps) failCapture() Capture {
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
