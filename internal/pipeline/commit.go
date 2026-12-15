// The commit stage (design doc, Stage 5): write the diff to the business
// tables, in small batches. There is no single big transaction: C0 claims the
// single-committer slot, C1 re-checks and creates entities and applies the
// match fills, C2 commits the records batch by batch, C3 finishes — and every
// step is a short, idempotent transaction, so a crash resumes with whatever
// is still uncommitted.
//
// This is the pipeline's safety-critical stage: it is the only place data
// lands in the business tables. Rules it must never break:
//   - one import commits at a time across all processes (the partial unique
//     index one_committing_import); a loser snoozes, it never proceeds;
//   - nothing is written behind a stale check: a target row (or linked
//     entity) that changed since the diff marks its record stale instead;
//   - a redone batch is harmless: the upserts are keyed on natural keys, the
//     charges are guarded by UNIQUE (placement_id), and committed records are
//     filtered out by committed_at;
//   - one bad record can't stall the commit: constraint errors fall back to
//     one record at a time with a savepoint each.
package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"

	"gyver/internal/db"
	"gyver/internal/events"
	"gyver/internal/telemetry"
)

// BillingTrigger is called by the commit stage in its final transaction,
// after the import moved to completed: implementations see the transaction
// and may write (or enqueue) whatever the future billing design needs. An
// error fails the commit's final transaction, so implementations must be
// careful: everything the commit wrote before is already safe, but the
// report and the completed status roll back and the job retries.
type BillingTrigger interface {
	Trigger(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error
}

// NoopBilling is the stand-in implementation: it logs and does nothing.
type NoopBilling struct{}

func (NoopBilling) Trigger(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
	slog.DebugContext(ctx, "billing: trigger (no-op)", "import_job_id", importJobID)
	return nil
}

// The batch sizes of the C1/C2 steps (the design's numbers).
const (
	rederiveBatch = 10000 // C1 step 3: re-derive the record ids
)

// lockTimeout / statementTimeout guard every batch transaction (the design's
// "SET LOCAL" guards): a batch that would wait too long fails fast and River
// retries it with backoff.
const (
	lockTimeout      = "3s"
	statementTimeout = "30s"
)

// CommitDeps is what the stage needs. Complete completes the commit job itself
// (river.JobCompleteTx), EnqueueDiff enqueues the stale re-diff, and
// Billing is the billing hook — all functions so RunCommit stays testable without
// a River client. IsFinalAttempt marks the job's last attempt: a failure
// then ends the stage through FailTerminal instead of retrying.
type CommitDeps struct {
	DB        *db.DB
	Pipeline  Config
	Tel       *telemetry.Client
	Billing   BillingTrigger
	BatchSize int

	// EnqueueDiff enqueues DiffArgs{Scope} in the caller's transaction (the
	// committing→diffing transition and the enqueue are one transaction).
	EnqueueDiff func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID, scope string) error
	// CancelJobs cancels the import's outstanding River jobs in the same
	// transaction as a terminal failure (importer.CancelImportJobs).
	CancelJobs CancelJobs
	// Complete completes the commit job (river.JobCompleteTx).
	Complete func(ctx context.Context, tx *db.Tx) error
	// IsFinalAttempt is true when the job is on its last attempt.
	IsFinalAttempt bool

	// Hook (tests only) runs at phase boundaries; a non-nil error aborts the
	// run — how tests inject a crash between two batch transactions.
	Hook func(phase string) error
}

func (deps CommitDeps) batchSize() int {
	if deps.BatchSize > 0 {
		return deps.BatchSize
	}
	return deps.Pipeline.orDefaults().CommitBatch
}

// errClaimed reports the import was not in commit_queued/committing when the
// job claimed it: someone moved it (cancel, a completed run) — clean exit.
var errClaimed = errors.New("commit: import not claimable")

// RunCommit drives one import through the commit stage. It returns nil once the
// import is completed, back in awaiting_matches (send-back), handed to the
// stale re-diff, or failed terminally; river.JobSnooze when another import
// holds the committer slot; a returned error means the bookkeeping itself
// failed (River retries it, and the final attempt fails the stage).
func RunCommit(ctx context.Context, deps CommitDeps, jobArgs CommitArgs) error {
	id := jobArgs.ImportJobID

	// C0: claim the single-committer slot.
	if err := claim(ctx, deps.DB, id); err != nil {
		return err
	}

	fileName, err := loadCommitting(ctx, deps.DB, id)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errClaimed) {
		return nil // gone, or moved on between claim and load: clean exit
	}
	if err != nil {
		return deps.fail(ctx, id, err)
	}

	start := time.Now()
	// C1: re-checks, create entities, re-derive the ids, apply the fills.
	createdFailed, err := c1(ctx, deps, id)
	if err != nil {
		switch {
		case errors.Is(err, errSentBack):
			return nil // back in awaiting_matches: the job is done
		case errors.As(err, new(ErrWrongState)):
			// The import left committing while a transaction ran
			// (cancelled): nothing was written, this attempt is done.
			return nil
		default:
			return deps.fail(ctx, id, err)
		}
	}

	// C2: the records, in batches.
	batches, err := c2(ctx, deps, id)
	if err != nil {
		return deps.fail(ctx, id, err)
	}

	// C3: stale parts go back through the re-diff; otherwise report,
	// completed, billing trigger.
	return deps.finish(ctx, id, fileName, batches, createdFailed, start)
}

// claim is the design's C0: one UPDATE that moves the import from
// commit_queued (or, for a resumed run, committing) to committing. The
// partial unique index one_committing_import lets only one import commit
// across all processes; the loser gets 23505 (or a 40P01 deadlock, same
// treatment) and snoozes. Zero rows: the import already moved on — clean
// exit.
func claim(ctx context.Context, d *db.DB, id uuid.UUID) error {
	err := d.WithTx(ctx, func(tx *db.Tx) error {
		res, err := tx.SQL.ExecContext(ctx, `
			UPDATE import_jobs SET status = 'committing'
			WHERE id = $1::uuid AND status::text IN ('commit_queued', 'committing')`, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return errClaimed
		}
		return nil
	})
	switch {
	case errors.Is(err, errClaimed):
		return nil
	case db.PgCode(err) == "23505" || db.PgCode(err) == "40P01":
		return river.JobSnooze(30 * time.Second)
	case err != nil:
		return fmt.Errorf("commit: claim %s: %w", id, err)
	}
	return nil
}

// loadCommitting returns the import's file name once it is committing (the
// cancel guard: a cancelled import stops before anything is written).
func loadCommitting(ctx context.Context, d *db.DB, id uuid.UUID) (string, error) {
	var status, fileName string
	err := d.X.NewQuery(`SELECT status::text, file_name FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&status, &fileName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("commit: load import %s: %w", id, err)
	}
	if err == nil && status != string(StatusCommitting) {
		return "", errClaimed
	}
	return fileName, err
}

// stillCommitting is the per-batch cancel guard: the import may be cancelled
// between two batch transactions.
func stillCommitting(ctx context.Context, d *db.DB, id uuid.UUID) (bool, error) {
	var status string
	err := d.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("commit: check status of %s: %w", id, err)
	}
	return status == string(StatusCommitting), nil
}

// finish is C3. It counts the stale records and stale matches:
//   - some stale: the import is partly committed (every committed batch is
//     complete and consistent), status → diffing scoped to the stale parts,
//     the re-diff enqueued in the same transaction, and the user asked to
//     review;
//   - none: the report, status → completed, the completed notification, the
//     billing trigger and the telemetry, all in one final transaction.
//     Blocked records are not an obstacle: they are listed in the report as
//     not_imported, like rows that weren't ready.
func (deps CommitDeps) finish(ctx context.Context, id uuid.UUID, fileName string, batches int, createdFailed []createFailure, start time.Time) error {
	var staleRecords, staleMatches int64
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		return tx.X.NewQuery(`SELECT
				(SELECT count(*) FROM import_records WHERE import_job_id = {:job}::uuid AND stale),
				(SELECT count(*) FROM import_matches WHERE import_job_id = {:job}::uuid AND stale)`).
			Bind(dbx.Params{"job": id}).WithContext(ctx).Row(&staleRecords, &staleMatches)
	})
	if err != nil {
		return deps.fail(ctx, id, fmt.Errorf("commit: count stale of %s: %w", id, err))
	}
	if staleRecords > 0 || staleMatches > 0 {
		return deps.finishStale(ctx, id, staleRecords, staleMatches, batches, start)
	}
	return deps.finishCompleted(ctx, id, fileName, batches, createdFailed, start)
}

// finishStale hands the stale parts over to the re-diff: the transition and
// the enqueue are one transaction. No conflicts_ready notification here — the
// stale re-diff's own finish sends it, with the recomputed counts (a second
// notification from the handover would be a lie before the re-diff runs).
func (deps CommitDeps) finishStale(ctx context.Context, id uuid.UUID, staleRecords, staleMatches int64, batches int, start time.Time) error {
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		if err := Transition(ctx, tx, id,
			[]Status{StatusCommitting}, StatusDiffing); err != nil {
			return fmt.Errorf("commit: back to diffing: %w", err)
		}
		if deps.EnqueueDiff == nil {
			return errors.New("commit: no diff enqueue configured")
		}
		if err := deps.EnqueueDiff(ctx, tx, id, "stale"); err != nil {
			return fmt.Errorf("commit: enqueue stale re-diff: %w", err)
		}
		return deps.complete(ctx, tx)
	})
	if err != nil {
		return deps.fail(ctx, id, err)
	}
	capture(ctx, deps, id, 0, int64(batches), staleRecords+staleMatches, start)
	return nil
}

// finishCompleted is C3's happy path: the report, status → completed, the
// completed notification, the billing trigger and the telemetry, all in one
// final transaction. Blocked records are not an obstacle: they are listed in
// the report as not_imported, like rows that weren't ready.
func (deps CommitDeps) finishCompleted(ctx context.Context, id uuid.UUID, fileName string, batches int, createdFailed []createFailure, start time.Time) error {
	var committed int64
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		report, committedCount, err := buildReport(ctx, tx, id, createdFailed)
		if err != nil {
			return err
		}
		committed = committedCount
		if _, err := tx.SQL.ExecContext(ctx,
			`UPDATE import_jobs SET report = $2::jsonb WHERE id = $1`, id, db.JSONB[map[string]any]{V: report}); err != nil {
			return fmt.Errorf("commit: write report of %s: %w", id, err)
		}
		if err := Transition(ctx, tx, id,
			[]Status{StatusCommitting}, StatusCompleted); err != nil {
			return fmt.Errorf("commit: complete: %w", err)
		}
		if err := notifyCompleted(ctx, tx, id, fileName, report); err != nil {
			return err
		}
		if err := notifyClientsCreated(ctx, tx, id); err != nil {
			return err
		}
		if deps.Billing == nil {
			deps.Billing = NoopBilling{}
		}
		if err := deps.Billing.Trigger(ctx, tx, id); err != nil {
			return fmt.Errorf("commit: billing trigger: %w", err)
		}
		return deps.complete(ctx, tx)
	})
	var wrong ErrWrongState
	if errors.As(err, &wrong) {
		// The import left committing while the transaction ran (cancelled):
		// nothing of the finish was written.
		return nil
	}
	if err != nil {
		return deps.fail(ctx, id, err)
	}
	capture(ctx, deps, id, committed, int64(batches), 0, start)
	return nil
}

// complete completes the River job in the caller's transaction (nil-safe).
func (deps CommitDeps) complete(ctx context.Context, tx *db.Tx) error {
	if deps.Complete == nil {
		return nil
	}
	return deps.Complete(ctx, tx)
}

// fail applies the terminal rule and reports nil so River does not retry a
// finished failure: on the job's final attempt the import goes back to
// awaiting_commit (freeing the single-committer slot at once) with a
// commit_failed notification; on an earlier attempt the error goes back to
// River for the retry.
func (deps CommitDeps) fail(ctx context.Context, id uuid.UUID, cause error) error {
	if !deps.IsFinalAttempt {
		return cause
	}
	slog.ErrorContext(ctx, "commit: final attempt failed", "import_job_id", id, "err", cause)
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		return FailTerminal(ctx, tx, id, StageCommit, cause, deps.CancelJobs, nil)
	})
	if err != nil {
		return fmt.Errorf("commit: terminal failure for %s: %w", id, err)
	}
	return nil
}

func notifyCompleted(ctx context.Context, tx *db.Tx, id uuid.UUID, fileName string, report map[string]any) error {
	committed := report["counts"].(map[string]any)["committed_records"]
	blocked := report["counts"].(map[string]any)["blocked_records"]
	jobID := id
	if _, err := events.Notify(ctx, tx, events.Notification{
		Kind:        "completed",
		ImportJobID: &jobID,
		Title:       "Import completed: " + fileName,
		Payload: map[string]any{
			"committed": committed, "blocked": blocked,
		},
	}); err != nil {
		return fmt.Errorf("commit: completed notification: %w", err)
	}
	return nil
}

// notifyClientsCreated writes the clients_created notification once per
// import when the commit created new clients (the same import_matches source
// as the client decoration's created_by_import_id). It is idempotent: an
// existing notification for the import is left alone.
func notifyClientsCreated(ctx context.Context, tx *db.Tx, id uuid.UUID) error {
	var exists bool
	if err := tx.X.NewQuery(`SELECT EXISTS (SELECT 1 FROM notifications
		WHERE import_job_id = {:job}::uuid AND kind = 'clients_created')`).
		Bind(dbx.Params{"job": id}).WithContext(ctx).Row(&exists); err != nil {
		return fmt.Errorf("commit: check clients_created notification: %w", err)
	}
	if exists {
		return nil
	}
	var rows []struct {
		MatchedID uuid.UUID `db:"matched_id"`
	}
	if err := tx.X.NewQuery(`SELECT matched_id FROM import_matches
		WHERE import_job_id = {:job}::uuid AND entity = 'client'
		  AND decision = 'create' AND matched_id IS NOT NULL
		ORDER BY id`).
		Bind(dbx.Params{"job": id}).WithContext(ctx).All(&rows); err != nil {
		return fmt.Errorf("commit: list created clients of %s: %w", id, err)
	}
	if len(rows) == 0 {
		return nil
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.MatchedID.String()
	}
	count := len(ids)
	title := fmt.Sprintf("%d new clients need billing rules", count)
	if count == 1 {
		title = "1 new client needs billing rules"
	}
	jobID := id
	if _, err := events.Notify(ctx, tx, events.Notification{
		Kind:        "clients_created",
		ImportJobID: &jobID,
		Title:       title,
		Payload: map[string]any{
			"import_job_id": id.String(),
			"client_ids":    ids,
			"count":         count,
		},
	}); err != nil {
		return fmt.Errorf("commit: clients_created notification: %w", err)
	}
	return nil
}

func capture(ctx context.Context, deps CommitDeps, id uuid.UUID, records, batches, stale int64, start time.Time) {
	if deps.Tel == nil {
		return
	}
	deps.Tel.Capture(ctx, "import_committed", map[string]any{
		"import_job_id": id.String(),
		"records":       records,
		"batches":       batches,
		"stale":         stale,
		"duration_ms":   time.Since(start).Milliseconds(),
	})
}

// setLocalTimeouts guards one batch transaction: statements fail fast
// instead of waiting on a busy writer forever.
func setLocalTimeouts(ctx context.Context, tx *db.Tx) error {
	if _, err := tx.SQL.ExecContext(ctx,
		fmt.Sprintf("SET LOCAL lock_timeout = '%s'", lockTimeout)); err != nil {
		return fmt.Errorf("commit: set local lock_timeout: %w", err)
	}
	if _, err := tx.SQL.ExecContext(ctx,
		fmt.Sprintf("SET LOCAL statement_timeout = '%s'", statementTimeout)); err != nil {
		return fmt.Errorf("commit: set local statement_timeout: %w", err)
	}
	return nil
}
