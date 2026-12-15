// The diff stage (design doc, Stage 4b): once every match is decided, build
// import_records from the ready staged rows (valid or needs_review), find the
// disagreements with the database and inside the file, and check what the
// commit would produce.
//
// One transaction does the whole stage, set-based:
//
//  1. one INSERT…SELECT per import: ready rows resolve their client/candidate/
//     account-manager matches (following one-level merges), group by natural
//     key — (client match, candidate match, signed_at) for placements,
//     (client match, started_at) for subscriptions — and merge per field, the
//     last non-null value in workbook order (sheet index, row number) winning.
//     The account manager reference merges the same way: the last row naming
//     one wins, a disagreement becomes a within_file conflict on the record.
//     The same merge runs per match for entity attributes
//     (import_matches.attributes), which is how client-only sheets contribute.
//     Each record gets a dense seq (scope "all") or keeps its seq (scope
//     "stale", where only stale records and stale matches are recomputed).
//  2. within_file conflicts: for every in-scope field whose source rows hold
//     different non-null values, one conflict row per owner (record_seq for
//     placement/subscription fields incl. the account_manager reference,
//     import_match_id for client/candidate/account-manager fields), with every
//     distinct value and its rows in options and the merge rule's value as
//     chosen_value.
//  3. target_id: records whose matches are all link look their existing
//     placement/subscription up by natural key.
//  4. expected snapshots: the target row's in-scope columns on the record, the
//     linked entity's on every link match — NULLs included.
//  5. db_vs_file conflicts: fields where both sides have a value and they
//     differ, decision take_file (file pre-selected).
//  6. the check: Check over the values-after-commit (file values, plus
//     database fills where the file is empty, plus each conflict's decision)
//     writes blocked_reason on records that would break a rule.
//  7. nothing: cancelled_at implying status = 'cancelled' is applied by the
//     commit.
//
// On any re-diff the user's choices carry over: a recomputed conflict with the
// same owner, field and values keeps its decision or chosen_value — and the
// pick is re-applied to its owner (record data, the account_manager reference
// or the match attributes), exactly as the step-3 pick handler would. The
// owners are matched by identity (record natural key, match source key), not
// by id, because a full re-diff renumbers the records.
//
// Conventions shared with the commit stage and the review handlers:
//   - source_rows (and the options' "rows") is a flat int[] of [sheet_index,
//     row_number] pairs in workbook order.
//   - conflict field names are the plan targets ("placement.ral",
//     "client.courtesy_emails", …) plus the "account_manager" reference.
//   - the expected snapshots key their values the same way; decimals are
//     decimal strings, dates ISO, booleans "true"/"false", NULLs included.
package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/db"
	"gyver/internal/events"
	"gyver/internal/telemetry"
)

// StageDiff is the FailTerminal stage name of the diff job.
const StageDiff = "diff"

// checkBatchSize is how many records the post-commit check processes per
// query.
const checkBatchSize = 1000

// DiffDeps is what the stage needs. Complete completes the diff job itself
// (river.JobCompleteTx) and CancelJobs cancels the import's outstanding River
// jobs on a terminal failure; both are functions so RunDiff stays testable
// without a River client.
type DiffDeps struct {
	DB       *db.DB
	Pipeline Config
	Tel      *telemetry.Client

	// CancelJobs cancels the import's outstanding River jobs in the same
	// transaction as a terminal failure (importer.CancelImportJobs).
	CancelJobs CancelJobs
	// Complete completes the diff job (river.JobCompleteTx).
	Complete func(ctx context.Context, tx *db.Tx) error
	// IsFinalAttempt is true when the job is on its last attempt: a failure
	// then ends the stage through FailTerminal instead of retrying
	// (River retries every earlier failure).
	IsFinalAttempt bool
}

// RunDiff drives one import through the diff stage. It returns nil once the
// import is awaiting_commit or the stage failed terminally; a returned error
// means the bookkeeping itself failed (River retries it).
func RunDiff(ctx context.Context, deps DiffDeps, jobArgs DiffArgs) error {
	// The import must still be diffing. A retried attempt after the final
	// transaction committed (import already awaiting_commit), a cancel, or a
	// gone import land here: nothing to do, nothing to touch.
	status, fileName, err := diffLoadJob(ctx, deps.DB, jobArgs.ImportJobID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // the import is gone
	}
	if err != nil {
		return err
	}
	if status != string(StatusDiffing) {
		return nil
	}

	scope := "all"
	if jobArgs.Scope == "stale" {
		scope = "stale"
	}

	start := time.Now()
	var s summary
	err = deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		s, err = diffTx(ctx, tx, deps, jobArgs.ImportJobID, scope, fileName)
		return err
	})
	var wrong ErrWrongState
	if errors.As(err, &wrong) {
		// The import left diffing while the transaction ran (cancelled):
		// nothing was written.
		return nil
	}
	if err != nil {
		return deps.fail(ctx, jobArgs.ImportJobID, err)
	}

	diffCapture(ctx, deps, jobArgs.ImportJobID, scope, s, start)
	return nil
}

// summary is what the stage wrote, for the notification and telemetry.
type summary struct {
	Records      int64
	WithinFile   int64
	DbVsFile     int64
	Blocked      int64
	Stale        int64
	StaleMatches int64
}

func diffLoadJob(ctx context.Context, d *db.DB, id uuid.UUID) (status, fileName string, err error) {
	err = d.X.NewQuery(`SELECT status::text AS status, file_name FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&status, &fileName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("diff: load import %s: %w", id, err)
	}
	return status, fileName, err
}

// fail applies the terminal rule (failed + notification + cancel outstanding
// jobs) on the job's FINAL attempt and reports nil so River does not retry a
// finished failure; on an earlier attempt the raw error goes back to River for
// the retry. A cancelled context never terminal-fails the import: the
// bookkeeping runs on a detached context so a shutdown-time error still writes
// its state.
func (deps DiffDeps) fail(ctx context.Context, importJobID uuid.UUID, cause error) error {
	if !deps.IsFinalAttempt {
		return cause
	}
	if errors.Is(cause, context.Canceled) {
		ctx = context.WithoutCancel(ctx)
	}
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		return FailTerminal(ctx, tx, importJobID, StageDiff, cause, deps.CancelJobs, deps.failCapture())
	})
	if err != nil {
		return fmt.Errorf("diff: terminal failure for %s: %w", importJobID, err)
	}
	return nil
}

// failCapture is the optional import_failed diffCapture handed to FailTerminal
// (nil without a telemetry client).
func (deps DiffDeps) failCapture() Capture {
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

func diffCapture(ctx context.Context, deps DiffDeps, importJobID uuid.UUID, scope string, s summary, start time.Time) {
	if deps.Tel == nil {
		return
	}
	deps.Tel.Capture(ctx, "import_diffed", map[string]any{
		"import_job_id": importJobID.String(),
		"scope":         scope,
		"records":       s.Records,
		"within_file":   s.WithinFile,
		"db_vs_file":    s.DbVsFile,
		"blocked":       s.Blocked,
		"stale":         s.Stale,
		"stale_matches": s.StaleMatches,
		"duration_ms":   time.Since(start).Milliseconds(),
	})
}

// exec runs one named statement with its params.
func exec(ctx context.Context, tx *db.Tx, name, stmt string, params ...any) error {
	if _, err := tx.SQL.ExecContext(ctx, stmt, params...); err != nil {
		return fmt.Errorf("diff: %s: %w", name, err)
	}
	return nil
}

// diffTx runs the whole stage in one transaction. scope is "all" for the
// first run or "stale" to recompute only the stale records and stale matches
// (records keep their seq).
func diffTx(ctx context.Context, tx *db.Tx, deps DiffDeps, importJobID uuid.UUID, scope, fileName string) (summary, error) {
	job := dbx.Params{"job": importJobID}
	all := scope == "all"
	var s summary

	// The conflicts the user already decided, captured before any delete:
	// on a re-diff a recomputed conflict with the same owner, field and
	// values keeps the user's choice.
	if err := exec(ctx, tx, "keep old conflicts", createDiffKeepSQL, importJobID); err != nil {
		return s, err
	}

	// The stale records' groups are captured BEFORE the delete (their
	// identities define what a stale re-diff rebuilds, and their seqs come
	// back on the rebuilt records); on scope "all" it stays empty.
	if err := exec(ctx, tx, "diffCapture stale groups", captureStaleGroupsSQL, importJobID, all); err != nil {
		return s, err
	}

	// A re-diff first deletes the affected conflicts, snapshots and records.
	if err := exec(ctx, tx, "clear conflicts", deleteConflictsSQL, importJobID, all); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "clear records", deleteRecordsSQL, importJobID, all); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "clear snapshots", clearSnapshotsSQL, importJobID, all); err != nil {
		return s, err
	}

	// The ready rows with their resolved matches, then the groups to build:
	// every natural key of the ready rows (scope "all") or the stale
	// records' groups.
	if err := exec(ctx, tx, "resolve row matches", createDiffRowsSQL, importJobID); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "create groups", createDiffGroupsSQL); err != nil {
		return s, err
	}
	if all {
		if err := exec(ctx, tx, "fill groups", fillDiffGroupsSQL); err != nil {
			return s, err
		}
	} else {
		if err := exec(ctx, tx, "fill groups (stale)", fillDiffGroupsStaleSQL); err != nil {
			return s, err
		}
	}

	// The scoped groups' rows, then step 1: one INSERT … SELECT builds every
	// record of the scope: grouped, merged per field, dense seq (or the
	// stale record's own seq), resolved ids for link matches.
	if err := exec(ctx, tx, "prepare scoped rows", createDiffScopedRowsSQL); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "scope records", createDiffScopeRecordsSQL); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "build records", insertRecordsSQL, importJobID, all); err != nil {
		return s, err
	}

	// The scope's match set: every decided match (scope "all") or the stale
	// ones. source_key rides along for the choice carry-over.
	if err := exec(ctx, tx, "scope matches", createDiffScopeMatchesSQL); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "fill scoped matches", fillScopeMatchesSQL, importJobID, all); err != nil {
		return s, err
	}

	// The scoped matches' rows, with their workbook position, then the
	// per-field value sets: every distinct value with its rows (the
	// within_file options) and each field's participants (the conflicts'
	// source_rows).
	for _, stmt := range []string{createDiffMatRowsSQL,
		createDiffMatFlatSQL, createDiffRecFlatSQL,
		createDiffRecValSQL, createDiffRecPartSQL,
		createDiffMatValSQL, createDiffMatPartSQL} {
		if err := exec(ctx, tx, "prepare rows", stmt); err != nil {
			return s, err
		}
	}

	// The merged file values go into import_matches.attributes (clients:
	// fee_percentage/courtesy_emails/requires_po; candidates:
	// birth_date/nationality/main_role; account managers: email). This covers
	// client-only sheets, whose rows produce no records at all.
	if err := exec(ctx, tx, "merge match attributes", updateAttributesSQL); err != nil {
		return s, err
	}

	// The recomputed within_file conflict sets, computed before the insert so
	// the carried-over picks can be applied to the owners first — the options
	// come from the rows, never from the owner's current value.
	if err := exec(ctx, tx, "within-file sets", createDiffWfSQL); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "within-file sets (matches)", createDiffWfMatSQL); err != nil {
		return s, err
	}

	// Carried-over picks re-applied to their owners, exactly like the step-3
	// pick handler would: into the record's data, into the account_manager
	// reference (following the merge, with the matched id), into the match
	// attributes.
	if err := exec(ctx, tx, "carry over picks (records)", applyRecordPicksSQL, importJobID); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "carry over pick (account manager)", applyAMPickSQL, importJobID); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "carry over picks (matches)", applyMatchPicksSQL); err != nil {
		return s, err
	}

	// Step 2: within_file conflicts, chosen_value = the merge rule's value
	// (the owners already carry any user pick).
	if err := exec(ctx, tx, "within-file conflicts", insertWithinFileSQL, importJobID); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "within-file conflicts (matches)", insertWithinFileMatchSQL, importJobID); err != nil {
		return s, err
	}

	// Step 3: the existing targets of the records whose matches are all link
	// (a create match makes the record new).
	for _, stmt := range []string{updatePlacementTargetsSQL, updateSubscriptionTargetsSQL,
		touchWithinFileEntitySQL} {
		if _, err := tx.X.NewQuery(stmt).Bind(job).WithContext(ctx).Execute(); err != nil {
			return s, fmt.Errorf("diff: targets: %w", err)
		}
	}

	// Step 4: the expected snapshots — the target row's in-scope columns on
	// every record with a target, the linked entity's on every link match of
	// the scope (NULLs included).
	for _, stmt := range []string{snapshotPlacementSQL, snapshotSubscriptionSQL,
		snapshotClientsSQL, snapshotCandidatesSQL, snapshotAccountManagersSQL,
		clearNonLinkSnapshotsSQL} {
		if _, err := tx.X.NewQuery(stmt).Bind(job).WithContext(ctx).Execute(); err != nil {
			return s, fmt.Errorf("diff: snapshots: %w", err)
		}
	}

	// Step 5: db_vs_file conflicts, decision take_file (file pre-selected).
	if err := exec(ctx, tx, "db_vs_file conflicts", insertDbVsFileSQL, importJobID); err != nil {
		return s, err
	}
	if err := exec(ctx, tx, "db_vs_file conflicts (matches)", insertDbVsFileMatchSQL, importJobID); err != nil {
		return s, err
	}
	// Decisions carry over when the owner, field and values are the same.
	if err := exec(ctx, tx, "carry over decisions", carryDbVsFileSQL, importJobID); err != nil {
		return s, err
	}

	// Step 6: the check over the values-after-commit, in batches.
	blocked, err := checkRecords(ctx, tx, importJobID)
	if err != nil {
		return s, err
	}

	if err := tx.X.NewQuery(`SELECT count(*) FROM diff_scope_records`).WithContext(ctx).Row(&s.Records); err != nil {
		return s, fmt.Errorf("diff: count records: %w", err)
	}
	if err := tx.X.NewQuery(`SELECT count(*) FROM import_conflicts
		WHERE import_job_id = {:job}::uuid AND kind = 'within_file'`).
		Bind(job).WithContext(ctx).Row(&s.WithinFile); err != nil {
		return s, fmt.Errorf("diff: count within_file: %w", err)
	}
	if err := tx.X.NewQuery(`SELECT count(*) FROM import_conflicts
		WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file'`).
		Bind(job).WithContext(ctx).Row(&s.DbVsFile); err != nil {
		return s, fmt.Errorf("diff: count db_vs_file: %w", err)
	}
	s.Blocked = blocked
	s.Stale = s.Records

	// Step 7 (subscriptions: cancelled_at implies status = 'cancelled') has
	// nothing to do here — the commit applies it.

	// Clear the stale flags of everything recomputed.
	if all {
		if _, err := tx.SQL.ExecContext(ctx,
			`UPDATE import_matches SET stale = false WHERE import_job_id = $1`, importJobID); err != nil {
			return s, fmt.Errorf("diff: clear match stale flags: %w", err)
		}
	} else {
		if err := exec(ctx, tx, "clear record stale flags", clearRecordStaleSQL, importJobID); err != nil {
			return s, err
		}
		if err := exec(ctx, tx, "clear match stale flags", clearMatchStaleSQL, importJobID); err != nil {
			return s, err
		}
		if err := tx.X.NewQuery(`SELECT count(*) FROM diff_scope_matches`).
			WithContext(ctx).Row(&s.StaleMatches); err != nil {
			return s, fmt.Errorf("diff: count stale matches: %w", err)
		}
	}

	// Finish: total_records, the CAS transition and the notification.
	if _, err := tx.SQL.ExecContext(ctx, `UPDATE import_jobs
		SET total_records = (SELECT count(*) FROM import_records WHERE import_job_id = $1)
		WHERE id = $1`, importJobID); err != nil {
		return s, fmt.Errorf("diff: set total_records: %w", err)
	}
	if err := Transition(ctx, tx, importJobID,
		[]Status{StatusDiffing}, StatusAwaitingCommit); err != nil {
		return s, fmt.Errorf("diff: enter awaiting_commit: %w", err)
	}
	if err := notify(ctx, tx, importJobID, scope, fileName, s); err != nil {
		return s, err
	}

	if deps.Complete != nil {
		if err := deps.Complete(ctx, tx); err != nil {
			return s, fmt.Errorf("diff: complete diff job: %w", err)
		}
	}
	return s, nil
}

// notify sends the conflicts_ready notification: the file name for a fresh
// diff, the changed-while-committing counts for a stale re-diff — counting
// stale records and stale matches of every entity (the design's wording: "N
// records and M matches changed while committing, please review").
func notify(ctx context.Context, tx *db.Tx, importJobID uuid.UUID, scope, fileName string, s summary) error {
	title := "Conflicts ready: " + fileName
	payload := map[string]any{
		"records":     s.Records,
		"within_file": s.WithinFile,
		"db_vs_file":  s.DbVsFile,
		"blocked":     s.Blocked,
	}
	if scope == "stale" {
		title = fmt.Sprintf("%d records and %d matches changed while committing, please review",
			s.Stale, s.StaleMatches)
		payload = map[string]any{
			"records":     s.Stale,
			"matches":     s.StaleMatches,
			"scope":       "stale",
			"blocked":     s.Blocked,
			"db_vs_file":  s.DbVsFile,
			"within_file": s.WithinFile,
		}
	}
	jobID := importJobID
	if _, err := events.Notify(ctx, tx, events.Notification{
		Kind: "conflicts_ready", ImportJobID: &jobID, Title: title, Payload: payload,
	}); err != nil {
		return fmt.Errorf("diff: conflicts_ready notification: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// The statements. Temp tables (ON COMMIT DROP) carry the stage's intermediates
// through the single transaction.
// ---------------------------------------------------------------------------

// createDiffKeepSQL captures the old conflicts with their owner's identity:
// the record natural key (rec_kind/rec_client/rec_cand/rec_key) or the match
// source key (mat_entity/mat_key).
const createDiffKeepSQL = `CREATE TEMP TABLE diff_keep ON COMMIT DROP AS
SELECT c.record_seq, c.import_match_id, c.kind::text AS kind, c.field, c.db_value, c.file_value,
	c.options, c.chosen_value, c.decision::text AS decision, c.decided_at,
	r.kind::text AS rec_kind, r.client_match_id AS rec_client, r.candidate_match_id AS rec_cand,
	CASE WHEN r.kind = 'placement' THEN r.data->>'placement.signed_at'
	     ELSE r.data->>'subscription.started_at' END AS rec_key,
	m.entity::text AS mat_entity, m.source_key AS mat_key
FROM import_conflicts c
LEFT JOIN import_records r ON r.import_job_id = c.import_job_id AND r.seq = c.record_seq
LEFT JOIN import_matches m ON m.id = c.import_match_id
WHERE c.import_job_id = $1`

// captureStaleGroupsSQL snapshots the stale records' identities (and seqs)
// before they are deleted: the stale re-diff rebuilds exactly these groups.
// On scope "all" it stays empty (the seqs are dense there); the record
// insert always reads it.
const captureStaleGroupsSQL = `CREATE TEMP TABLE diff_stale_groups ON COMMIT DROP AS
SELECT seq, kind::text AS kind, client_match_id, candidate_match_id,
	CASE WHEN kind = 'placement' THEN data->>'placement.signed_at'
	     ELSE data->>'subscription.started_at' END AS key
FROM import_records
WHERE import_job_id = $1 AND stale AND NOT $2::bool`

// The scope-aware deletes: scope "all" wipes everything, scope "stale" only
// what the stale records and stale matches own.
const deleteConflictsSQL = `DELETE FROM import_conflicts
WHERE import_job_id = $1
  AND ($2::bool
    OR record_seq IN (SELECT seq FROM import_records WHERE import_job_id = $1 AND stale)
    OR import_match_id IN (SELECT id FROM import_matches WHERE import_job_id = $1 AND stale))`

const deleteRecordsSQL = `DELETE FROM import_records
WHERE import_job_id = $1 AND ($2::bool OR stale)`

const clearSnapshotsSQL = `UPDATE import_matches SET expected = NULL
WHERE import_job_id = $1 AND ($2::bool OR stale)`

// diff_rows: every ready staged row (valid or needs_review) with the match it
// resolves to, merges followed one level (a merge match contributes its rows
// to its target). A row whose match is still pending resolves to nothing.
const createDiffRowsSQL = `CREATE TEMP TABLE diff_rows ON COMMIT DROP AS
SELECT r.import_sheet_id, r.row_number, r.data, s.sheet_index,
	CASE WHEN cm.decision = 'merge' THEN cm.merged_into ELSE cm.id END AS client_match_id,
	CASE WHEN km.decision = 'merge' THEN km.merged_into ELSE km.id END AS candidate_match_id,
	CASE WHEN am.decision = 'merge' THEN am.merged_into ELSE am.id END AS am_match_id
FROM staged_rows r
JOIN import_sheets s ON s.id = r.import_sheet_id
LEFT JOIN import_matches cm ON cm.import_job_id = r.import_job_id
	AND cm.entity = 'client'
	AND cm.source_key = norm_company(r.data->>'client.name')
	AND cm.decision <> 'pending'
LEFT JOIN import_matches km ON km.import_job_id = r.import_job_id
	AND km.entity = 'candidate'
	AND coalesce(r.data->>'candidate.first_name', '') <> ''
	AND coalesce(r.data->>'candidate.last_name', '') <> ''
	AND km.source_key = norm_person(r.data->>'candidate.first_name', r.data->>'candidate.last_name')
	AND km.decision <> 'pending'
LEFT JOIN import_matches am ON am.import_job_id = r.import_job_id
	AND am.entity = 'account_manager'
	AND coalesce(r.data->>'account_manager.name', '') <> ''
	AND am.source_key = norm_am(r.data->>'account_manager.name')
	AND am.decision <> 'pending'
WHERE r.import_job_id = $1 AND r.status IN ('valid', 'needs_review')`

const createDiffGroupsSQL = `CREATE TEMP TABLE diff_groups (
	kind text NOT NULL,
	client_match_id uuid NOT NULL,
	candidate_match_id uuid,
	key text NOT NULL
) ON COMMIT DROP`

// fillDiffGroupsSQL groups the ready rows by natural key: placements by
// (client match, candidate match, signed_at), subscriptions by (client match,
// started_at).
const fillDiffGroupsSQL = `INSERT INTO diff_groups
SELECT DISTINCT 'placement'::text, client_match_id, candidate_match_id, data->>'placement.signed_at'
FROM diff_rows
WHERE client_match_id IS NOT NULL AND candidate_match_id IS NOT NULL
  AND coalesce(data->>'placement.signed_at', '') <> ''
UNION ALL
SELECT DISTINCT 'subscription'::text, client_match_id, NULL::uuid, data->>'subscription.started_at'
FROM diff_rows
WHERE client_match_id IS NOT NULL
  AND coalesce(data->>'subscription.started_at', '') <> ''`

// fillDiffGroupsStaleSQL rebuilds only the stale records' groups (captured
// before the delete), so the records keep their seq.
const fillDiffGroupsStaleSQL = `INSERT INTO diff_groups
SELECT kind, client_match_id, candidate_match_id, key FROM diff_stale_groups`

// insertRecordsSQL is the design's step 1: one INSERT … SELECT per import.
// Every group of diff_groups becomes one record: the merged data (last
// non-null in workbook order), the flat [sheet_index, row_number] pairs as
// source_rows, the account-manager reference merged like a field, the
// resolved ids of link matches (NULL for create until commit C1), and a dense
// seq over all groups in workbook order (scope "all") or the stale record's
// own seq (scope "stale").
const insertRecordsSQL = `WITH ins AS (
	INSERT INTO import_records
		(import_job_id, seq, kind, client_match_id, candidate_match_id, account_manager_match_id,
		 client_id, candidate_id, account_manager_id, data, source_rows)
	WITH pos AS (
		SELECT DISTINCT ON (kind, client_match_id, candidate_match_id, key)
			kind, client_match_id, candidate_match_id, key, sheet_index, row_number
		FROM diff_scoped_rows
		ORDER BY kind, client_match_id, candidate_match_id, key, sheet_index, row_number
	),
	ordered AS (
		SELECT pos.*, row_number() OVER (
			ORDER BY sheet_index, row_number, kind, client_match_id, candidate_match_id, key
		) AS dense
		FROM pos
	),
	merged AS (
		SELECT kind, client_match_id, candidate_match_id, key, jsonb_object_agg(k, v) AS d
		FROM (
			SELECT DISTINCT ON (kind, client_match_id, candidate_match_id, key, s.k)
				kind, client_match_id, candidate_match_id, key, s.k, s.v
			FROM diff_scoped_rows dsr
			CROSS JOIN LATERAL jsonb_each(jsonb_strip_nulls(dsr.data)) s(k, v)
			ORDER BY kind, client_match_id, candidate_match_id, key, s.k,
				dsr.sheet_index DESC, dsr.row_number DESC
		) lastval
		GROUP BY kind, client_match_id, candidate_match_id, key
	),
	src AS (
		SELECT kind, client_match_id, candidate_match_id, key, array_agg(v ORDER BY ord) AS rowset
		FROM (
			SELECT dsr.kind, dsr.client_match_id, dsr.candidate_match_id, dsr.key, x.v, x.ord
			FROM diff_scoped_rows dsr
			CROSS JOIN LATERAL (VALUES (dsr.sheet_index, 2 * dsr.o), (dsr.row_number, 2 * dsr.o + 1))
				x(v, ord)
		) e
		GROUP BY kind, client_match_id, candidate_match_id, key
	),
	am AS (
		SELECT DISTINCT ON (kind, client_match_id, candidate_match_id, key)
			kind, client_match_id, candidate_match_id, key, am_match_id
		FROM diff_scoped_rows
		WHERE kind = 'placement' AND am_match_id IS NOT NULL
		ORDER BY kind, client_match_id, candidate_match_id, key, sheet_index DESC, row_number DESC
	),
	old AS (
		SELECT kind, client_match_id, candidate_match_id, key, seq
		FROM diff_stale_groups
	)
	SELECT $1::uuid,
		CASE WHEN $2::bool THEN o.dense ELSE old.seq END,
		o.kind::record_kind,
		o.client_match_id,
		CASE WHEN o.kind = 'subscription' THEN NULL ELSE o.candidate_match_id END,
		CASE WHEN o.kind = 'placement' THEN am.am_match_id END,
		cm.matched_id,
		CASE WHEN o.kind = 'placement' THEN km.matched_id END,
		CASE WHEN o.kind = 'placement' THEN amm.matched_id END,
		COALESCE(m.d, '{}'::jsonb),
		COALESCE(src.rowset, '{}'::int[])
	FROM ordered o
	JOIN import_matches cm ON cm.id = o.client_match_id
	LEFT JOIN import_matches km ON km.id = o.candidate_match_id
	LEFT JOIN am ON am.kind = o.kind
		AND am.client_match_id = o.client_match_id
		AND am.candidate_match_id IS NOT DISTINCT FROM o.candidate_match_id
		AND am.key = o.key
	LEFT JOIN old ON old.kind = o.kind
		AND old.client_match_id = o.client_match_id
		AND old.candidate_match_id IS NOT DISTINCT FROM o.candidate_match_id
		AND old.key = o.key
	LEFT JOIN merged m ON m.kind = o.kind
		AND m.client_match_id = o.client_match_id
		AND m.candidate_match_id IS NOT DISTINCT FROM o.candidate_match_id
		AND m.key = o.key
	LEFT JOIN src ON src.kind = o.kind
		AND src.client_match_id = o.client_match_id
		AND src.candidate_match_id IS NOT DISTINCT FROM o.candidate_match_id
		AND src.key = o.key
	LEFT JOIN import_matches amm ON amm.id = am.am_match_id
	RETURNING seq
)
INSERT INTO diff_scope_records SELECT seq FROM ins`

const createDiffScopeRecordsSQL = `CREATE TEMP TABLE diff_scope_records (seq bigint PRIMARY KEY) ON COMMIT DROP`

const createDiffScopeMatchesSQL = `CREATE TEMP TABLE diff_scope_matches (
	id uuid PRIMARY KEY,
	entity text NOT NULL,
	decision text NOT NULL,
	matched_id uuid,
	attributes jsonb NOT NULL,
	source_key text NOT NULL
) ON COMMIT DROP`

// fillScopeMatchesSQL: scope "all" takes every decided match (pending and
// merged-away matches contribute nothing of their own), scope "stale" only
// the stale ones.
const fillScopeMatchesSQL = `INSERT INTO diff_scope_matches
SELECT id, entity::text, decision::text, matched_id, attributes, source_key
FROM import_matches
WHERE import_job_id = $1
  AND decision NOT IN ('pending', 'merge')
  AND ($2::bool OR stale)`

// diff_scoped_rows: the scoped groups' rows with their workbook position
// (sheet_index, row_number) and per-group ordinal o.
const createDiffScopedRowsSQL = `CREATE TEMP TABLE diff_scoped_rows ON COMMIT DROP AS
SELECT dg.kind, dg.client_match_id, dg.candidate_match_id, dg.key,
	dr.sheet_index, dr.row_number, dr.data, dr.am_match_id,
	(row_number() OVER (PARTITION BY dg.kind, dg.client_match_id, dg.candidate_match_id, dg.key
		ORDER BY dr.sheet_index, dr.row_number))::int AS o
FROM diff_groups dg
JOIN diff_rows dr ON dg.kind = 'placement'
	AND dr.client_match_id = dg.client_match_id
	AND dr.candidate_match_id = dg.candidate_match_id
	AND dr.data->>'placement.signed_at' = dg.key
UNION ALL
SELECT dg.kind, dg.client_match_id, dg.candidate_match_id, dg.key,
	dr.sheet_index, dr.row_number, dr.data, dr.am_match_id,
	(row_number() OVER (PARTITION BY dg.kind, dg.client_match_id, dg.candidate_match_id, dg.key
		ORDER BY dr.sheet_index, dr.row_number))::int AS o
FROM diff_groups dg
JOIN diff_rows dr ON dg.kind = 'subscription'
	AND dr.client_match_id = dg.client_match_id
	AND dr.data->>'subscription.started_at' = dg.key`

// diff_mat_rows: the scoped matches' rows (client-only sheets included), with
// the per-match workbook ordinal.
const createDiffMatRowsSQL = `CREATE TEMP TABLE diff_mat_rows ON COMMIT DROP AS
WITH base AS (
	SELECT client_match_id AS match_id, 'client'::text AS entity, sheet_index, row_number, data
	FROM diff_rows
	WHERE client_match_id IN (SELECT id FROM diff_scope_matches)
	UNION ALL
	SELECT candidate_match_id, 'candidate'::text, sheet_index, row_number, data
	FROM diff_rows
	WHERE candidate_match_id IN (SELECT id FROM diff_scope_matches)
	UNION ALL
	SELECT am_match_id, 'account_manager'::text, sheet_index, row_number, data
	FROM diff_rows
	WHERE am_match_id IN (SELECT id FROM diff_scope_matches)
)
SELECT match_id, entity, sheet_index, row_number, data,
	(row_number() OVER (PARTITION BY match_id ORDER BY sheet_index, row_number))::int AS o
FROM base`

// diff_mat_flat: one row per (match row, in-scope match field with a
// non-null value). attr_field is the import_matches.attributes key (resolve's
// short names), cfield the conflict field name. The account-manager email is
// the first address of the parsed list, lowercased like resolve's matching.
// The name of each entity is a field too (the user decides spellings in the
// diff): the raw spelling for clients and account managers, and for
// candidates the first/last split as the canonical JSON text of
// {"first_name", "last_name"} — one value, so a swapped split is one choice.
const createDiffMatFlatSQL = `CREATE TEMP TABLE diff_mat_flat ON COMMIT DROP AS
SELECT match_id, entity, 'fee_percentage'::text AS attr_field, 'client.fee_percentage'::text AS cfield,
	data->>'client.fee_percentage' AS value, sheet_index, row_number, o
FROM diff_mat_rows
WHERE entity = 'client' AND coalesce(data->>'client.fee_percentage', '') <> ''
UNION ALL
SELECT match_id, entity, 'courtesy_emails', 'client.courtesy_emails',
	(data->'client.courtesy_emails')::text, sheet_index, row_number, o
FROM diff_mat_rows
WHERE entity = 'client' AND jsonb_typeof(data->'client.courtesy_emails') = 'array'
  AND data->'client.courtesy_emails' <> '[]'::jsonb
UNION ALL
SELECT match_id, entity, 'requires_po', 'client.requires_po',
	data->>'client.requires_po', sheet_index, row_number, o
FROM diff_mat_rows
WHERE entity = 'client' AND coalesce(data->>'client.requires_po', '') <> ''
UNION ALL
SELECT match_id, entity, 'birth_date', 'candidate.birth_date',
	data->>'candidate.birth_date', sheet_index, row_number, o
FROM diff_mat_rows
WHERE entity = 'candidate' AND coalesce(data->>'candidate.birth_date', '') <> ''
UNION ALL
SELECT match_id, entity, 'nationality', 'candidate.nationality',
	data->>'candidate.nationality', sheet_index, row_number, o
FROM diff_mat_rows
WHERE entity = 'candidate' AND coalesce(data->>'candidate.nationality', '') <> ''
UNION ALL
SELECT match_id, entity, 'main_role', 'candidate.main_role',
	data->>'candidate.main_role', sheet_index, row_number, o
FROM diff_mat_rows
WHERE entity = 'candidate' AND coalesce(data->>'candidate.main_role', '') <> ''
UNION ALL
SELECT match_id, entity, 'email', 'account_manager.email',
	lower(CASE WHEN jsonb_typeof(data->'account_manager.email') = 'array'
		THEN data->'account_manager.email'->>0
		ELSE data->>'account_manager.email' END),
	sheet_index, row_number, o
FROM diff_mat_rows
WHERE entity = 'account_manager'
  AND coalesce(CASE WHEN jsonb_typeof(data->'account_manager.email') = 'array'
	THEN data->'account_manager.email'->>0
	ELSE data->>'account_manager.email' END, '') <> ''
UNION ALL
SELECT match_id, entity, 'name', 'client.name',
	data->>'client.name', sheet_index, row_number, o
FROM diff_mat_rows
WHERE entity = 'client' AND coalesce(data->>'client.name', '') <> ''
UNION ALL
SELECT match_id, entity, 'name', 'candidate.name',
	jsonb_build_object('first_name', data->>'candidate.first_name',
		'last_name', data->>'candidate.last_name')::text,
	sheet_index, row_number, o
FROM diff_mat_rows
WHERE entity = 'candidate' AND coalesce(data->>'candidate.first_name', '') <> ''
  AND coalesce(data->>'candidate.last_name', '') <> ''
UNION ALL
SELECT match_id, entity, 'name', 'account_manager.name',
	data->>'account_manager.name', sheet_index, row_number, o
FROM diff_mat_rows
WHERE entity = 'account_manager' AND coalesce(data->>'account_manager.name', '') <> ''`

// diff_rec_flat: one row per (group row, in-scope record field with a value).
// The account_manager reference is a field like any other, its value the
// resolved AM match id; signed_at and started_at never appear (they are the
// natural key).
const createDiffRecFlatSQL = `CREATE TEMP TABLE diff_rec_flat ON COMMIT DROP AS
SELECT kind, client_match_id, candidate_match_id, key, 'placement'::text AS entity,
	'placement.start_date'::text AS field, data->>'placement.start_date' AS value,
	sheet_index, row_number, o
FROM diff_scoped_rows
WHERE kind = 'placement' AND coalesce(data->>'placement.start_date', '') <> ''
UNION ALL
SELECT kind, client_match_id, candidate_match_id, key, 'placement', 'placement.end_date',
	data->>'placement.end_date', sheet_index, row_number, o
FROM diff_scoped_rows
WHERE kind = 'placement' AND coalesce(data->>'placement.end_date', '') <> ''
UNION ALL
SELECT kind, client_match_id, candidate_match_id, key, 'placement', 'placement.ral',
	data->>'placement.ral', sheet_index, row_number, o
FROM diff_scoped_rows
WHERE kind = 'placement' AND coalesce(data->>'placement.ral', '') <> ''
UNION ALL
SELECT kind, client_match_id, candidate_match_id, key, 'placement', 'placement.fee_percentage',
	data->>'placement.fee_percentage', sheet_index, row_number, o
FROM diff_scoped_rows
WHERE kind = 'placement' AND coalesce(data->>'placement.fee_percentage', '') <> ''
UNION ALL
SELECT kind, client_match_id, candidate_match_id, key, 'placement', 'account_manager',
	am_match_id::text, sheet_index, row_number, o
FROM diff_scoped_rows
WHERE kind = 'placement' AND am_match_id IS NOT NULL
UNION ALL
SELECT kind, client_match_id, candidate_match_id, key, 'subscription', 'subscription.amount',
	data->>'subscription.amount', sheet_index, row_number, o
FROM diff_scoped_rows
WHERE kind = 'subscription' AND coalesce(data->>'subscription.amount', '') <> ''
UNION ALL
SELECT kind, client_match_id, candidate_match_id, key, 'subscription', 'subscription.renewal_day',
	data->>'subscription.renewal_day', sheet_index, row_number, o
FROM diff_scoped_rows
WHERE kind = 'subscription' AND coalesce(data->>'subscription.renewal_day', '') <> ''
UNION ALL
SELECT kind, client_match_id, candidate_match_id, key, 'subscription', 'subscription.cancelled_at',
	data->>'subscription.cancelled_at', sheet_index, row_number, o
FROM diff_scoped_rows
WHERE kind = 'subscription' AND coalesce(data->>'subscription.cancelled_at', '') <> ''`

// diff_rec_val: per (group, field, distinct value), the rows holding it as
// flat [sheet_index, row_number] pairs in workbook order.
const createDiffRecValSQL = `CREATE TEMP TABLE diff_rec_val ON COMMIT DROP AS
SELECT kind, client_match_id, candidate_match_id, key, field, value,
	array_agg(v ORDER BY ord) AS rowset
FROM (
	SELECT f.kind, f.client_match_id, f.candidate_match_id, f.key, f.field, f.value, x.v, x.ord
	FROM diff_rec_flat f
	CROSS JOIN LATERAL (VALUES (f.sheet_index, 2 * f.o), (f.row_number, 2 * f.o + 1)) x(v, ord)
) e
GROUP BY kind, client_match_id, candidate_match_id, key, field, value`

// diff_rec_part: per (group, field), every row holding a non-null value — the
// participants a conflict's source_rows reports.
const createDiffRecPartSQL = `CREATE TEMP TABLE diff_rec_part ON COMMIT DROP AS
SELECT kind, client_match_id, candidate_match_id, key, field, array_agg(v ORDER BY ord) AS rowset
FROM (
	SELECT f.kind, f.client_match_id, f.candidate_match_id, f.key, f.field, x.v, x.ord
	FROM diff_rec_flat f
	CROSS JOIN LATERAL (VALUES (f.sheet_index, 2 * f.o), (f.row_number, 2 * f.o + 1)) x(v, ord)
) e
GROUP BY kind, client_match_id, candidate_match_id, key, field`

// diff_mat_val / diff_mat_part: the same two aggregations per match.
const createDiffMatValSQL = `CREATE TEMP TABLE diff_mat_val ON COMMIT DROP AS
SELECT match_id, entity, attr_field, cfield, value, array_agg(v ORDER BY ord) AS rowset
FROM (
	SELECT f.match_id, f.entity, f.attr_field, f.cfield, f.value, x.v, x.ord
	FROM diff_mat_flat f
	CROSS JOIN LATERAL (VALUES (f.sheet_index, 2 * f.o), (f.row_number, 2 * f.o + 1)) x(v, ord)
) e
GROUP BY match_id, entity, attr_field, cfield, value`

const createDiffMatPartSQL = `CREATE TEMP TABLE diff_mat_part ON COMMIT DROP AS
SELECT match_id, entity, attr_field, cfield, array_agg(v ORDER BY ord) AS rowset
FROM (
	SELECT f.match_id, f.entity, f.attr_field, f.cfield, x.v, x.ord
	FROM diff_mat_flat f
	CROSS JOIN LATERAL (VALUES (f.sheet_index, 2 * f.o), (f.row_number, 2 * f.o + 1)) x(v, ord)
) e
GROUP BY match_id, entity, attr_field, cfield`

// updateAttributesSQL merges the per-match file values into
// import_matches.attributes (last non-null in workbook order wins; existing
// keys resolve pre-filled stay when the rows say nothing). A name takes the
// most frequent spelling instead (ties: the last one), like resolve's
// source_display. A candidate's name is its first_name/last_name pair, and
// one already set (resolve's modal split of a create, or the user's own in
// the matches step) is kept.
const updateAttributesSQL = `WITH counted AS (
	SELECT f.*, count(*) OVER (PARTITION BY match_id, attr_field, value) AS n
	FROM diff_mat_flat f
),
lastval AS (
	SELECT DISTINCT ON (match_id, attr_field) match_id, entity, attr_field, value
	FROM counted
	ORDER BY match_id, attr_field, CASE WHEN attr_field = 'name' THEN n ELSE 0 END DESC, o DESC
),
merged AS (
	SELECT match_id,
		jsonb_object_agg(attr_field,
			CASE WHEN attr_field = 'courtesy_emails' THEN value::jsonb ELSE to_jsonb(value) END)
			FILTER (WHERE NOT (entity = 'candidate' AND attr_field = 'name')) AS m,
		(array_agg(value::jsonb) FILTER (WHERE entity = 'candidate' AND attr_field = 'name'))[1] AS cname
	FROM lastval
	GROUP BY match_id
)
UPDATE import_matches mm
SET attributes = COALESCE(mm.attributes, '{}'::jsonb) || COALESCE(sel.m, '{}'::jsonb)
	|| CASE WHEN mm.attributes ? 'first_name' AND mm.attributes ? 'last_name' THEN '{}'::jsonb
	        ELSE COALESCE(sel.cname, '{}'::jsonb) END
FROM merged sel
WHERE mm.id = sel.match_id`

// diff_wf / diff_wf_mat: the recomputed within_file conflict sets — groups
// whose rows hold more than one distinct non-null value — with the options
// ([{value, rows}, …], values ascending) computed from the rows.
const createDiffWfSQL = `CREATE TEMP TABLE diff_wf ON COMMIT DROP AS
SELECT kind, client_match_id, candidate_match_id, key, field,
	jsonb_agg(jsonb_build_object('value', value, 'rows', rowset) ORDER BY value) AS options
FROM diff_rec_val
GROUP BY kind, client_match_id, candidate_match_id, key, field
HAVING count(*) > 1`

const createDiffWfMatSQL = `CREATE TEMP TABLE diff_wf_mat ON COMMIT DROP AS
SELECT match_id, entity, attr_field, cfield,
	jsonb_agg(jsonb_build_object('value', value, 'rows', rowset) ORDER BY value) AS options
FROM diff_mat_val
GROUP BY match_id, entity, attr_field, cfield
HAVING count(*) > 1`

// applyRecordPicksSQL re-applies a carried-over within_file pick to the
// record's data (the account_manager reference is handled separately).
const applyRecordPicksSQL = `WITH keep AS (
	SELECT w.kind, w.client_match_id, w.candidate_match_id, w.key, w.field, k.chosen_value
	FROM diff_wf w
	JOIN diff_keep k ON k.kind = 'within_file'
		AND k.rec_kind = w.kind
		AND k.rec_client = w.client_match_id
		AND k.rec_cand IS NOT DISTINCT FROM w.candidate_match_id
		AND k.rec_key = w.key
		AND k.field = w.field
		AND k.options IS NOT DISTINCT FROM w.options
		AND k.chosen_value IS NOT NULL
	WHERE w.field <> 'account_manager'
)
UPDATE import_records r
SET data = jsonb_set(r.data, ARRAY[k.field], to_jsonb(k.chosen_value))
FROM keep k
WHERE r.import_job_id = $1
	AND r.kind::text = k.kind
	AND r.client_match_id = k.client_match_id
	AND r.candidate_match_id IS NOT DISTINCT FROM k.candidate_match_id
	AND (CASE WHEN k.kind = 'placement' THEN r.data->>'placement.signed_at'
	          ELSE r.data->>'subscription.started_at' END) = k.key`

// applyAMPickSQL re-applies a carried-over pick of the account_manager
// reference: the chosen match (a merge followed to its target) becomes the
// record's account_manager_match_id, with the target's matched_id (NULL for a
// create, C1 fills it) as account_manager_id.
const applyAMPickSQL = `WITH keep AS (
	SELECT w.kind, w.client_match_id, w.candidate_match_id, w.key, k.chosen_value
	FROM diff_wf w
	JOIN diff_keep k ON k.kind = 'within_file'
		AND k.rec_kind = w.kind
		AND k.rec_client = w.client_match_id
		AND k.rec_cand IS NOT DISTINCT FROM w.candidate_match_id
		AND k.rec_key = w.key
		AND k.field = 'account_manager'
		AND k.options IS NOT DISTINCT FROM w.options
		AND k.chosen_value IS NOT NULL
	WHERE w.field = 'account_manager'
)
UPDATE import_records r
SET account_manager_match_id = CASE WHEN am.decision = 'merge' THEN am.merged_into ELSE am.id END,
	account_manager_id = CASE WHEN am.decision = 'merge' THEN amm.matched_id ELSE am.matched_id END
FROM keep k
JOIN import_matches am ON am.id = k.chosen_value::uuid
LEFT JOIN import_matches amm ON amm.id = am.merged_into
WHERE r.import_job_id = $1
	AND r.kind::text = k.kind
	AND r.client_match_id = k.client_match_id
	AND r.candidate_match_id IS NOT DISTINCT FROM k.candidate_match_id
	AND (CASE WHEN k.kind = 'placement' THEN r.data->>'placement.signed_at'
	          ELSE r.data->>'subscription.started_at' END) = k.key`

// applyMatchPicksSQL re-applies a carried-over within_file pick to the match
// attributes (a candidate name pick is the first_name/last_name pair).
const applyMatchPicksSQL = `WITH keep AS (
	SELECT w.match_id, w.attr_field, w.cfield, k.chosen_value
	FROM diff_wf_mat w
	JOIN diff_scope_matches sm ON sm.id = w.match_id
	JOIN diff_keep k ON k.kind = 'within_file'
		AND k.mat_entity = sm.entity
		AND k.mat_key = sm.source_key
		AND k.field = w.cfield
		AND k.options IS NOT DISTINCT FROM w.options
		AND k.chosen_value IS NOT NULL
)
UPDATE import_matches mm
SET attributes = CASE WHEN k.cfield = 'candidate.name'
	THEN COALESCE(mm.attributes, '{}'::jsonb) || k.chosen_value::jsonb
	ELSE jsonb_set(COALESCE(mm.attributes, '{}'::jsonb), ARRAY[k.attr_field],
		CASE WHEN k.attr_field = 'courtesy_emails' THEN k.chosen_value::jsonb
		     ELSE to_jsonb(k.chosen_value) END) END
FROM keep k
WHERE mm.id = k.match_id`

// insertWithinFileSQL writes the record-owned within_file conflicts:
// options = every distinct value with its rows, chosen_value = the merge
// rule's value (the owners already carry any user pick).
const insertWithinFileSQL = `INSERT INTO import_conflicts
	(import_job_id, kind, entity, entity_id, record_seq, field, options, chosen_value, source_rows)
SELECT $1::uuid, 'within_file'::conflict_kind,
	(CASE w.kind WHEN 'placement' THEN 'placement' ELSE 'subscription' END)::conflict_entity,
	NULL::uuid, r.seq, w.field, w.options,
	CASE WHEN w.field = 'account_manager' THEN r.account_manager_match_id::text
	     ELSE r.data->>w.field END,
	p.rowset
FROM diff_wf w
JOIN import_records r ON r.import_job_id = $1
	AND r.kind::text = w.kind
	AND r.client_match_id = w.client_match_id
	AND r.candidate_match_id IS NOT DISTINCT FROM w.candidate_match_id
	AND (CASE WHEN w.kind = 'placement' THEN r.data->>'placement.signed_at'
	          ELSE r.data->>'subscription.started_at' END) = w.key
JOIN diff_scope_records s ON s.seq = r.seq
JOIN diff_rec_part p ON p.kind = w.kind
	AND p.client_match_id = w.client_match_id
	AND p.candidate_match_id IS NOT DISTINCT FROM w.candidate_match_id
	AND p.key = w.key
	AND p.field = w.field`

// insertWithinFileMatchSQL writes the match-owned within_file conflicts;
// entity_id is known for link matches. chosen_value comes from the match row
// itself: diff_scope_matches holds the attributes as they were BEFORE the
// merge, while the row now carries the merged value (or a carried-over pick).
const insertWithinFileMatchSQL = `INSERT INTO import_conflicts
	(import_job_id, kind, entity, entity_id, import_match_id, field, options, chosen_value, source_rows)
SELECT $1::uuid, 'within_file'::conflict_kind, w.entity::conflict_entity, sm.matched_id, w.match_id, w.cfield, w.options,
	CASE WHEN w.attr_field = 'courtesy_emails' THEN (mm.attributes -> w.attr_field)::text
	     WHEN w.cfield = 'candidate.name' THEN jsonb_build_object(
		'first_name', mm.attributes->>'first_name', 'last_name', mm.attributes->>'last_name')::text
	     ELSE mm.attributes ->> w.attr_field END,
	p.rowset
FROM diff_wf_mat w
JOIN diff_scope_matches sm ON sm.id = w.match_id
JOIN import_matches mm ON mm.id = w.match_id
JOIN diff_mat_part p ON p.match_id = w.match_id AND p.cfield = w.cfield`

// updatePlacementTargetsSQL / updateSubscriptionTargetsSQL find the existing
// target of every record whose matches are all link (a create match leaves
// target_id NULL: the record is new).
const updatePlacementTargetsSQL = `UPDATE import_records r
SET target_id = p.id
FROM placements p
WHERE r.import_job_id = {:job}::uuid
	AND r.kind::text = 'placement'
	AND r.client_id IS NOT NULL
	AND r.candidate_id IS NOT NULL
	AND r.account_manager_id IS NOT NULL
	AND p.client_id = r.client_id
	AND p.candidate_id = r.candidate_id
	AND p.signed_at = (r.data->>'placement.signed_at')::date`

const updateSubscriptionTargetsSQL = `UPDATE import_records r
SET target_id = p.id
FROM subscriptions p
WHERE r.import_job_id = {:job}::uuid
	AND r.kind::text = 'subscription'
	AND r.client_id IS NOT NULL
	AND p.client_id = r.client_id
	AND p.started_at = (r.data->>'subscription.started_at')::date`

// touchWithinFileEntitySQL: once the targets are known, within_file conflicts
// on records with a target carry its id.
const touchWithinFileEntitySQL = `UPDATE import_conflicts c
SET entity_id = r.target_id
FROM import_records r
WHERE c.import_job_id = {:job}::uuid
	AND c.kind = 'within_file'
	AND c.record_seq = r.seq
	AND r.target_id IS NOT NULL`

// The expected snapshots (design step 4): the target row's in-scope columns
// as they are now, NULLs included, keyed by the plan targets (plus the
// account_manager reference on placements). The commit compares against these
// to catch any change made after the diff.
const snapshotPlacementSQL = `UPDATE import_records r
SET expected = jsonb_build_object(
	'placement.signed_at', p.signed_at::text,
	'placement.start_date', p.start_date::text,
	'placement.end_date', p.end_date::text,
	'placement.ral', p.ral::text,
	'placement.fee_percentage', p.fee_percentage::text,
	'account_manager', p.account_manager_id::text)
FROM placements p
WHERE r.import_job_id = {:job}::uuid
	AND r.kind::text = 'placement'
	AND r.target_id = p.id`

const snapshotSubscriptionSQL = `UPDATE import_records r
SET expected = jsonb_build_object(
	'subscription.started_at', p.started_at::text,
	'subscription.amount', p.amount::text,
	'subscription.renewal_day', p.renewal_day::text,
	'subscription.cancelled_at', p.cancelled_at::text)
FROM subscriptions p
WHERE r.import_job_id = {:job}::uuid
	AND r.kind::text = 'subscription'
	AND r.target_id = p.id`

const snapshotClientsSQL = `UPDATE import_matches mm
SET expected = jsonb_build_object(
	'client.fee_percentage', c.fee_percentage::text,
	'client.courtesy_emails', c.billing_config->'courtesy_emails',
	'client.requires_po', c.billing_config->>'requires_po',
	'client.name', c.name)
FROM clients c
WHERE mm.import_job_id = {:job}::uuid
	AND mm.entity::text = 'client'
	AND mm.decision::text = 'link'
	AND mm.matched_id = c.id
	AND mm.id IN (SELECT id FROM diff_scope_matches)`

const snapshotCandidatesSQL = `UPDATE import_matches mm
SET expected = jsonb_build_object(
	'candidate.birth_date', c.birth_date::text,
	'candidate.nationality', c.nationality,
	'candidate.main_role', c.main_role,
	'candidate.name', jsonb_build_object('first_name', c.first_name, 'last_name', c.last_name)::text)
FROM candidates c
WHERE mm.import_job_id = {:job}::uuid
	AND mm.entity::text = 'candidate'
	AND mm.decision::text = 'link'
	AND mm.matched_id = c.id
	AND mm.id IN (SELECT id FROM diff_scope_matches)`

const snapshotAccountManagersSQL = `UPDATE import_matches mm
SET expected = jsonb_build_object('account_manager.email', a.email,
	'account_manager.name', a.name)
FROM account_managers a
WHERE mm.import_job_id = {:job}::uuid
	AND mm.entity::text = 'account_manager'
	AND mm.decision::text = 'link'
	AND mm.matched_id = a.id
	AND mm.id IN (SELECT id FROM diff_scope_matches)`

// clearNonLinkSnapshotsSQL: only link matches have an entity to snapshot.
const clearNonLinkSnapshotsSQL = `UPDATE import_matches mm
SET expected = NULL
WHERE mm.import_job_id = {:job}::uuid
	AND mm.decision::text <> 'link'
	AND mm.id IN (SELECT id FROM diff_scope_matches)`

// insertDbVsFileSQL writes the record-owned db_vs_file conflicts: fields
// where BOTH the merged file value and the target row hold a value and they
// differ (numerics compared numerically, dates as ISO), decision take_file.
// A linked client's fee_percentage is never conflicted — it belongs to the
// placement.
const insertDbVsFileSQL = `INSERT INTO import_conflicts
	(import_job_id, kind, entity, entity_id, record_seq, field, db_value, file_value, source_rows, decision)
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'placement'::conflict_entity, r.target_id, r.seq,
	'placement.start_date', p.start_date::text, r.data->>'placement.start_date', part.rowset,
	'take_file'::conflict_decision
FROM import_records r
JOIN diff_scope_records s ON s.seq = r.seq
JOIN placements p ON p.id = r.target_id
JOIN diff_rec_part part ON part.kind = 'placement'
	AND part.client_match_id = r.client_match_id
	AND part.candidate_match_id IS NOT DISTINCT FROM r.candidate_match_id
	AND part.key = r.data->>'placement.signed_at'
	AND part.field = 'placement.start_date'
WHERE r.import_job_id = $1 AND r.kind::text = 'placement'
	AND r.data->>'placement.start_date' IS NOT NULL
	AND p.start_date IS NOT NULL
	AND p.start_date::text IS DISTINCT FROM r.data->>'placement.start_date'
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'placement'::conflict_entity, r.target_id, r.seq,
	'placement.end_date', p.end_date::text, r.data->>'placement.end_date', part.rowset, 'take_file'::conflict_decision
FROM import_records r
JOIN diff_scope_records s ON s.seq = r.seq
JOIN placements p ON p.id = r.target_id
JOIN diff_rec_part part ON part.kind = 'placement'
	AND part.client_match_id = r.client_match_id
	AND part.candidate_match_id IS NOT DISTINCT FROM r.candidate_match_id
	AND part.key = r.data->>'placement.signed_at'
	AND part.field = 'placement.end_date'
WHERE r.import_job_id = $1 AND r.kind::text = 'placement'
	AND r.data->>'placement.end_date' IS NOT NULL
	AND p.end_date IS NOT NULL
	AND p.end_date::text IS DISTINCT FROM r.data->>'placement.end_date'
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'placement'::conflict_entity, r.target_id, r.seq,
	'placement.ral', p.ral::text, r.data->>'placement.ral', part.rowset, 'take_file'::conflict_decision
FROM import_records r
JOIN diff_scope_records s ON s.seq = r.seq
JOIN placements p ON p.id = r.target_id
JOIN diff_rec_part part ON part.kind = 'placement'
	AND part.client_match_id = r.client_match_id
	AND part.candidate_match_id IS NOT DISTINCT FROM r.candidate_match_id
	AND part.key = r.data->>'placement.signed_at'
	AND part.field = 'placement.ral'
WHERE r.import_job_id = $1 AND r.kind::text = 'placement'
	AND r.data->>'placement.ral' IS NOT NULL
	AND p.ral IS NOT NULL
	AND p.ral IS DISTINCT FROM (r.data->>'placement.ral')::numeric
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'placement'::conflict_entity, r.target_id, r.seq,
	'placement.fee_percentage', p.fee_percentage::text, r.data->>'placement.fee_percentage',
	part.rowset, 'take_file'::conflict_decision
FROM import_records r
JOIN diff_scope_records s ON s.seq = r.seq
JOIN placements p ON p.id = r.target_id
JOIN diff_rec_part part ON part.kind = 'placement'
	AND part.client_match_id = r.client_match_id
	AND part.candidate_match_id IS NOT DISTINCT FROM r.candidate_match_id
	AND part.key = r.data->>'placement.signed_at'
	AND part.field = 'placement.fee_percentage'
WHERE r.import_job_id = $1 AND r.kind::text = 'placement'
	AND r.data->>'placement.fee_percentage' IS NOT NULL
	AND p.fee_percentage IS NOT NULL
	AND p.fee_percentage IS DISTINCT FROM (r.data->>'placement.fee_percentage')::numeric
UNION ALL
SELECT $1::uuid, 'db_vs_file', 'placement'::conflict_entity, r.target_id, r.seq,
	'account_manager'::text AS field, p.account_manager_id::text, r.account_manager_match_id::text,
	part.rowset, 'take_file'::conflict_decision
FROM import_records r
JOIN diff_scope_records s ON s.seq = r.seq
JOIN placements p ON p.id = r.target_id
JOIN import_matches am ON am.id = r.account_manager_match_id
JOIN diff_rec_part part ON part.kind = 'placement'
	AND part.client_match_id = r.client_match_id
	AND part.candidate_match_id IS NOT DISTINCT FROM r.candidate_match_id
	AND part.key = r.data->>'placement.signed_at'
	AND part.field = 'account_manager'
WHERE r.import_job_id = $1 AND r.kind::text = 'placement'
	AND r.account_manager_match_id IS NOT NULL
	AND p.account_manager_id IS NOT NULL
	AND (am.decision = 'create'
		OR am.matched_id IS DISTINCT FROM p.account_manager_id)
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'subscription'::conflict_entity, r.target_id, r.seq,
	'subscription.amount', p.amount::text, r.data->>'subscription.amount', part.rowset, 'take_file'::conflict_decision
FROM import_records r
JOIN diff_scope_records s ON s.seq = r.seq
JOIN subscriptions p ON p.id = r.target_id
JOIN diff_rec_part part ON part.kind = 'subscription'
	AND part.client_match_id = r.client_match_id
	AND part.key = r.data->>'subscription.started_at'
	AND part.field = 'subscription.amount'
WHERE r.import_job_id = $1 AND r.kind::text = 'subscription'
	AND r.data->>'subscription.amount' IS NOT NULL
	AND p.amount IS NOT NULL
	AND p.amount IS DISTINCT FROM (r.data->>'subscription.amount')::numeric
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'subscription'::conflict_entity, r.target_id, r.seq,
	'subscription.renewal_day', p.renewal_day::text, r.data->>'subscription.renewal_day',
	part.rowset, 'take_file'::conflict_decision
FROM import_records r
JOIN diff_scope_records s ON s.seq = r.seq
JOIN subscriptions p ON p.id = r.target_id
JOIN diff_rec_part part ON part.kind = 'subscription'
	AND part.client_match_id = r.client_match_id
	AND part.key = r.data->>'subscription.started_at'
	AND part.field = 'subscription.renewal_day'
WHERE r.import_job_id = $1 AND r.kind::text = 'subscription'
	AND r.data->>'subscription.renewal_day' IS NOT NULL
	AND p.renewal_day IS NOT NULL
	AND p.renewal_day IS DISTINCT FROM (r.data->>'subscription.renewal_day')::numeric
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'subscription'::conflict_entity, r.target_id, r.seq,
	'subscription.cancelled_at', p.cancelled_at::text, r.data->>'subscription.cancelled_at',
	part.rowset, 'take_file'::conflict_decision
FROM import_records r
JOIN diff_scope_records s ON s.seq = r.seq
JOIN subscriptions p ON p.id = r.target_id
JOIN diff_rec_part part ON part.kind = 'subscription'
	AND part.client_match_id = r.client_match_id
	AND part.key = r.data->>'subscription.started_at'
	AND part.field = 'subscription.cancelled_at'
WHERE r.import_job_id = $1 AND r.kind::text = 'subscription'
	AND r.data->>'subscription.cancelled_at' IS NOT NULL
	AND p.cancelled_at IS NOT NULL
	AND p.cancelled_at::text IS DISTINCT FROM r.data->>'subscription.cancelled_at'`

// insertDbVsFileMatchSQL writes the match-owned db_vs_file conflicts for link
// matches: the merged attributes vs the linked entity's row. Names compare as
// exact text (a different spelling of the same key is the user's call). A linked
// client's fee_percentage is deliberately absent (never changed by an
// import); the billing_config keys courtesy_emails/requires_po are compared
// as jsonb/text when both sides hold a value.
const insertDbVsFileMatchSQL = `INSERT INTO import_conflicts
	(import_job_id, kind, entity, entity_id, import_match_id, field, db_value, file_value, source_rows, decision)
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'client'::conflict_entity, mm.matched_id, mm.id,
	'client.courtesy_emails', (c.billing_config->'courtesy_emails')::text,
	(mm.attributes->'courtesy_emails')::text, part.rowset, 'take_file'::conflict_decision
FROM import_matches mm
JOIN diff_scope_matches sm ON sm.id = mm.id
JOIN clients c ON c.id = mm.matched_id
JOIN diff_mat_part part ON part.match_id = mm.id AND part.cfield = 'client.courtesy_emails'
WHERE mm.import_job_id = $1 AND sm.entity = 'client' AND mm.decision::text = 'link'
	AND mm.attributes ? 'courtesy_emails'
	AND c.billing_config ? 'courtesy_emails'
	AND COALESCE(c.billing_config->'courtesy_emails', 'null'::jsonb)
		IS DISTINCT FROM COALESCE(mm.attributes->'courtesy_emails', 'null'::jsonb)
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'client'::conflict_entity, mm.matched_id, mm.id,
	'client.requires_po', c.billing_config->>'requires_po', mm.attributes->>'requires_po',
	part.rowset, 'take_file'::conflict_decision
FROM import_matches mm
JOIN diff_scope_matches sm ON sm.id = mm.id
JOIN clients c ON c.id = mm.matched_id
JOIN diff_mat_part part ON part.match_id = mm.id AND part.cfield = 'client.requires_po'
WHERE mm.import_job_id = $1 AND sm.entity = 'client' AND mm.decision::text = 'link'
	AND mm.attributes ? 'requires_po'
	AND c.billing_config ? 'requires_po'
	AND c.billing_config->>'requires_po' IS DISTINCT FROM mm.attributes->>'requires_po'
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'candidate'::conflict_entity, mm.matched_id, mm.id,
	'candidate.birth_date', c.birth_date::text, mm.attributes->>'birth_date', part.rowset, 'take_file'::conflict_decision
FROM import_matches mm
JOIN diff_scope_matches sm ON sm.id = mm.id
JOIN candidates c ON c.id = mm.matched_id
JOIN diff_mat_part part ON part.match_id = mm.id AND part.cfield = 'candidate.birth_date'
WHERE mm.import_job_id = $1 AND sm.entity = 'candidate' AND mm.decision::text = 'link'
	AND mm.attributes ? 'birth_date'
	AND c.birth_date IS NOT NULL
	AND c.birth_date::text IS DISTINCT FROM mm.attributes->>'birth_date'
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'candidate'::conflict_entity, mm.matched_id, mm.id,
	'candidate.nationality', c.nationality, mm.attributes->>'nationality', part.rowset, 'take_file'::conflict_decision
FROM import_matches mm
JOIN diff_scope_matches sm ON sm.id = mm.id
JOIN candidates c ON c.id = mm.matched_id
JOIN diff_mat_part part ON part.match_id = mm.id AND part.cfield = 'candidate.nationality'
WHERE mm.import_job_id = $1 AND sm.entity = 'candidate' AND mm.decision::text = 'link'
	AND mm.attributes ? 'nationality'
	AND c.nationality IS NOT NULL
	AND c.nationality IS DISTINCT FROM mm.attributes->>'nationality'
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'candidate'::conflict_entity, mm.matched_id, mm.id,
	'candidate.main_role', c.main_role, mm.attributes->>'main_role', part.rowset, 'take_file'::conflict_decision
FROM import_matches mm
JOIN diff_scope_matches sm ON sm.id = mm.id
JOIN candidates c ON c.id = mm.matched_id
JOIN diff_mat_part part ON part.match_id = mm.id AND part.cfield = 'candidate.main_role'
WHERE mm.import_job_id = $1 AND sm.entity = 'candidate' AND mm.decision::text = 'link'
	AND mm.attributes ? 'main_role'
	AND c.main_role IS NOT NULL
	AND c.main_role IS DISTINCT FROM mm.attributes->>'main_role'
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'account_manager'::conflict_entity, mm.matched_id, mm.id,
	'account_manager.email', a.email, mm.attributes->>'email', part.rowset, 'take_file'::conflict_decision
FROM import_matches mm
JOIN diff_scope_matches sm ON sm.id = mm.id
JOIN account_managers a ON a.id = mm.matched_id
JOIN diff_mat_part part ON part.match_id = mm.id AND part.cfield = 'account_manager.email'
WHERE mm.import_job_id = $1 AND sm.entity = 'account_manager' AND mm.decision::text = 'link'
	AND mm.attributes ? 'email'
	AND a.email IS NOT NULL
	AND a.email IS DISTINCT FROM mm.attributes->>'email'
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'client'::conflict_entity, mm.matched_id, mm.id,
	'client.name', c.name, mm.attributes->>'name', part.rowset, 'take_file'::conflict_decision
FROM import_matches mm
JOIN diff_scope_matches sm ON sm.id = mm.id
JOIN clients c ON c.id = mm.matched_id
JOIN diff_mat_part part ON part.match_id = mm.id AND part.cfield = 'client.name'
WHERE mm.import_job_id = $1 AND sm.entity = 'client' AND mm.decision::text = 'link'
	AND coalesce(mm.attributes->>'name', '') <> ''
	AND c.name IS DISTINCT FROM mm.attributes->>'name'
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'candidate'::conflict_entity, mm.matched_id, mm.id,
	'candidate.name', n.db, n.file, part.rowset, 'take_file'::conflict_decision
FROM import_matches mm
JOIN diff_scope_matches sm ON sm.id = mm.id
JOIN candidates c ON c.id = mm.matched_id
JOIN diff_mat_part part ON part.match_id = mm.id AND part.cfield = 'candidate.name'
CROSS JOIN LATERAL (SELECT
	jsonb_build_object('first_name', c.first_name, 'last_name', c.last_name)::text AS db,
	jsonb_build_object('first_name', mm.attributes->>'first_name',
		'last_name', mm.attributes->>'last_name')::text AS file) n
WHERE mm.import_job_id = $1 AND sm.entity = 'candidate' AND mm.decision::text = 'link'
	AND coalesce(mm.attributes->>'first_name', '') <> ''
	AND coalesce(mm.attributes->>'last_name', '') <> ''
	AND n.db IS DISTINCT FROM n.file
UNION ALL
SELECT $1::uuid, 'db_vs_file'::conflict_kind, 'account_manager'::conflict_entity, mm.matched_id, mm.id,
	'account_manager.name', a.name, mm.attributes->>'name', part.rowset, 'take_file'::conflict_decision
FROM import_matches mm
JOIN diff_scope_matches sm ON sm.id = mm.id
JOIN account_managers a ON a.id = mm.matched_id
JOIN diff_mat_part part ON part.match_id = mm.id AND part.cfield = 'account_manager.name'
WHERE mm.import_job_id = $1 AND sm.entity = 'account_manager' AND mm.decision::text = 'link'
	AND coalesce(mm.attributes->>'name', '') <> ''
	AND a.name IS DISTINCT FROM mm.attributes->>'name'`

// carryDbVsFileSQL restores the user's decision on a recomputed db_vs_file
// conflict whose owner (by identity), field and values are unchanged.
const carryDbVsFileSQL = `UPDATE import_conflicts c
SET decision = k.decision::conflict_decision, decided_at = k.decided_at
FROM diff_keep k
WHERE c.import_job_id = $1
	AND c.kind::text = 'db_vs_file' AND k.kind = 'db_vs_file'
	AND c.field = k.field
	AND c.db_value IS NOT DISTINCT FROM k.db_value
	AND c.file_value IS NOT DISTINCT FROM k.file_value
	AND (
		(c.record_seq IS NOT NULL
			AND c.record_seq IN (SELECT seq FROM diff_scope_records)
			AND EXISTS (
				SELECT 1 FROM import_records r
				WHERE r.import_job_id = $1 AND r.seq = c.record_seq
					AND r.kind::text = k.rec_kind
					AND r.client_match_id = k.rec_client
					AND r.candidate_match_id IS NOT DISTINCT FROM k.rec_cand
					AND (CASE WHEN r.kind = 'placement' THEN r.data->>'placement.signed_at'
					          ELSE r.data->>'subscription.started_at' END) = k.rec_key))
	OR
		(c.import_match_id IS NOT NULL
			AND c.import_match_id IN (SELECT id FROM diff_scope_matches)
			AND EXISTS (
				SELECT 1 FROM import_matches m
				WHERE m.id = c.import_match_id
					AND m.entity::text = k.mat_entity
					AND m.source_key = k.mat_key))
	)`

const clearRecordStaleSQL = `UPDATE import_records
SET stale = false
WHERE import_job_id = $1 AND seq IN (SELECT seq FROM diff_scope_records)`

const clearMatchStaleSQL = `UPDATE import_matches
SET stale = false
WHERE import_job_id = $1 AND id IN (SELECT id FROM diff_scope_matches)`

// ---------------------------------------------------------------------------
// The post-commit check (design step 6), batched.
// ---------------------------------------------------------------------------

// afterRecord is one record of the post-commit check's batch.
type afterRecord struct {
	Seq  int64                    `db:"seq"`
	Data db.JSONB[map[string]any] `db:"data"`

	ClientMatchID     *uuid.UUID `db:"client_match_id"`
	ClientDecision    *string    `db:"cdec"`
	ClientMatchedID   *uuid.UUID `db:"cid"`
	CandidateMatchID  *uuid.UUID `db:"candidate_match_id"`
	CandidateDecision *string    `db:"kdec"`
	CandidateMatched  *uuid.UUID `db:"kid"`
	AMMatchID         *uuid.UUID `db:"account_manager_match_id"`
	AMDecision        *string    `db:"amdec"`
	AMMatchedID       *uuid.UUID `db:"amid"`

	TargetID   *string `db:"tid"`
	TSign      *string `db:"tsigned"`
	TStart     *string `db:"tstart"`
	TEnd       *string `db:"tend"`
	TRal       *string `db:"tral"`
	TFee       *string `db:"tfee"`
	TAmount    *string `db:"tamount"`
	TRenewal   *string `db:"trenewal"`
	TCancelled *string `db:"tcancelled"`
}

// conflictLite is one db_vs_file conflict of the check's batch.
type conflictLite struct {
	RecordSeq int64   `db:"record_seq"`
	Field     string  `db:"field"`
	Decision  *string `db:"decision"`
	DbValue   *string `db:"db_value"`
	FileValue *string `db:"file_value"`
}

// checkPlacementSQL and checkSubscriptionSQL load one batch of records with
// their matches' decisions and their target's current in-scope columns.
const checkPlacementSQL = `SELECT r.seq, r.data, r.client_match_id, r.candidate_match_id,
		r.account_manager_match_id,
		cm.decision::text AS cdec, cm.matched_id AS cid,
		km.decision::text AS kdec, km.matched_id AS kid,
		am.decision::text AS amdec, am.matched_id AS amid,
		p.id::text AS tid, p.signed_at::text AS tsigned, p.start_date::text AS tstart,
		p.end_date::text AS tend, p.ral::text AS tral, p.fee_percentage::text AS tfee
	FROM import_records r
	JOIN diff_scope_records s ON s.seq = r.seq
	LEFT JOIN import_matches cm ON cm.id = r.client_match_id
	LEFT JOIN import_matches km ON km.id = r.candidate_match_id
	LEFT JOIN import_matches am ON am.id = r.account_manager_match_id
	LEFT JOIN placements p ON p.id = r.target_id
	WHERE r.import_job_id = {:job}::uuid AND r.kind::text = 'placement'
	  AND r.committed_at IS NULL AND r.seq > {:last}
	ORDER BY r.seq LIMIT {:limit}`

const checkSubscriptionSQL = `SELECT r.seq, r.data, r.client_match_id,
		cm.decision::text AS cdec, cm.matched_id AS cid,
		p.id::text AS tid, p.started_at::text AS tstarted, p.amount::text AS tamount,
		p.renewal_day::text AS trenewal, p.cancelled_at::text AS tcancelled
	FROM import_records r
	JOIN diff_scope_records s ON s.seq = r.seq
	LEFT JOIN import_matches cm ON cm.id = r.client_match_id
	LEFT JOIN subscriptions p ON p.id = r.target_id
	WHERE r.import_job_id = {:job}::uuid AND r.kind::text = 'subscription'
	  AND r.committed_at IS NULL AND r.seq > {:last}
	ORDER BY r.seq LIMIT {:limit}`

// checkRecords runs the design's step 6 per record, in batches: the
// values-after-commit (file values, database fills where the file is empty,
// each db_vs_file conflict's current decision) go through Check, and a
// record that would break a rule gets its blocked_reason.
func checkRecords(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) (int64, error) {
	blocked := int64(0)
	for _, kind := range []string{"placement", "subscription"} {
		stmt := checkPlacementSQL
		if kind == "subscription" {
			stmt = checkSubscriptionSQL
		}
		last := int64(0)
		for {
			var batch []afterRecord
			if err := tx.X.NewQuery(stmt).
				Bind(dbx.Params{"job": importJobID, "last": last, "limit": checkBatchSize}).
				WithContext(ctx).All(&batch); err != nil {
				return 0, fmt.Errorf("diff: load check batch: %w", err)
			}
			if len(batch) == 0 {
				break
			}

			var conflictRows []conflictLite
			seqs := make([]int64, len(batch))
			for i, r := range batch {
				seqs[i] = r.Seq
			}
			if err := tx.X.NewQuery(`SELECT record_seq, field, decision::text AS decision,
					db_value, file_value
				FROM import_conflicts
				WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file'
				  AND record_seq = ANY({:seqs}::bigint[])`).
				Bind(dbx.Params{"job": importJobID, "seqs": seqs}).
				WithContext(ctx).All(&conflictRows); err != nil {
				return 0, fmt.Errorf("diff: load conflicts of check batch: %w", err)
			}
			bySeq := map[int64][]conflictLite{}
			for _, c := range conflictRows {
				bySeq[c.RecordSeq] = append(bySeq[c.RecordSeq], c)
			}

			blockedSeqs := []int64{}
			blockedReasons := []string{}
			clearSeqs := []int64{}
			for _, r := range batch {
				reason := Check(afterValues(r, bySeq[r.Seq]), kind)
				if reason != "" {
					blocked++
					blockedSeqs = append(blockedSeqs, r.Seq)
					blockedReasons = append(blockedReasons, reason)
				} else {
					clearSeqs = append(clearSeqs, r.Seq)
				}
			}
			if len(blockedSeqs) > 0 {
				if _, err := tx.SQL.ExecContext(ctx, `UPDATE import_records r
					SET blocked_reason = v.reason
					FROM (SELECT unnest($1::bigint[]) AS seq, unnest($2::text[]) AS reason) v
					WHERE r.import_job_id = $3 AND r.seq = v.seq`,
					blockedSeqs, blockedReasons, importJobID); err != nil {
					return 0, fmt.Errorf("diff: write blocked reasons: %w", err)
				}
			}
			if len(clearSeqs) > 0 {
				if _, err := tx.SQL.ExecContext(ctx, `UPDATE import_records
					SET blocked_reason = NULL
					WHERE import_job_id = $1 AND seq = ANY($2::bigint[])`,
					importJobID, clearSeqs); err != nil {
					return 0, fmt.Errorf("diff: clear blocked reasons: %w", err)
				}
			}

			last = batch[len(batch)-1].Seq
			if len(batch) < checkBatchSize {
				break
			}
		}
	}
	return blocked, nil
}

// afterValues assembles the values-after-commit of one record: the file
// values from the merged data, the database values where the file is empty
// (marked with the @db provenance marker), and each db_vs_file conflict's
// decision applied on top (keep_db takes the database value, take_file the
// file's). References carry the resolved id, or "create" when a create match
// will fill them in.
//
// afterValues (and the byField/fields helper maps) is job-scoped and
// single-goroutine: keyed by conflict field names, whose set follows the
// plan targets and is rebuilt per record. The record's data jsonb is
// schema-flexible by design (plan-target keys).
func afterValues(r afterRecord, conflicts []conflictLite) map[string]string {
	data := r.Data.V
	str := func(k string) string {
		v, _ := data[k].(string)
		return v
	}
	byField := map[string]conflictLite{}
	for _, c := range conflicts {
		byField[c.Field] = c
	}

	after := map[string]string{}
	setRef := func(decision *string, matched *uuid.UUID, key string) {
		switch {
		case decision != nil && *decision == "create":
			after[key] = createRef
		case matched != nil:
			after[key] = matched.String()
		}
	}
	setRef(r.ClientDecision, r.ClientMatchedID, "client_id")

	// A placement record carries candidate and account-manager matches; a
	// subscription record carries neither.
	isPlacement := r.CandidateMatchID != nil || r.AMMatchID != nil ||
		r.TStart != nil || r.TEnd != nil || r.TSign != nil || r.TFee != nil
	var fields map[string]*string
	if isPlacement {
		setRef(r.CandidateDecision, r.CandidateMatched, "candidate_id")
		setRef(r.AMDecision, r.AMMatchedID, "account_manager_id")
		after["placement.signed_at"] = firstNonEmpty(str("placement.signed_at"), deref(r.TSign))
		fields = map[string]*string{
			fPlacementStart: r.TStart,
			fPlacementEnd:   r.TEnd,
			fPlacementRAL:   r.TRal,
			fPlacementFee:   r.TFee,
		}
	} else {
		fields = map[string]*string{
			fSubAmount:    r.TAmount,
			fSubRenewDay:  r.TRenewal,
			fSubCancelled: r.TCancelled,
		}
	}

	for field, target := range fields {
		file := str(field)
		if c, ok := byField[field]; ok && c.Decision != nil && *c.Decision == "keep_db" {
			// The user keeps the database value.
			after[field] = deref(c.DbValue)
			after[field+dbMarker] = "1"
			continue
		}
		switch {
		case file != "":
			after[field] = file
		case target != nil && *target != "":
			// The file is empty: the database value stays (a fill).
			after[field] = *target
			after[field+dbMarker] = "1"
		}
	}
	return after
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
