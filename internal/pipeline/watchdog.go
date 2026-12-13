package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"

	"gyver/internal/db"
)

// WatchdogInterval is how often the watchdog runs.
const WatchdogInterval = 5 * time.Minute

// watchdogStaleAfter is how long an import may go without a heartbeat and
// without a live River job before the watchdog declares it dead. Generous on
// purpose: River's rescuer picks up vanished workers first, retries give jobs
// more chances, and only then does this fire.
const watchdogStaleAfter = 30 * time.Minute

type watchdogWorker struct {
	river.WorkerDefaults[WatchdogArgs]
	deps *Deps
}

func (w watchdogWorker) Work(ctx context.Context, _ *river.Job[WatchdogArgs]) error {
	return w.deps.watchdogRun(ctx)
}

type stalledRow struct {
	ID     uuid.UUID `db:"id"`
	Status string    `db:"status"`
}

// watchdogRun finds imports the pipeline lost track of and applies the
// terminal rule:
//
//   - a working state (profiling, splitting, processing, resolving, diffing,
//     committing) with no heartbeat for watchdogStaleAfter AND no live River
//     job (any state but completed/cancelled/discarded) goes through
//     FailTerminal. Committing is a commit-stage state, so it maps to
//     StageCommit: the import returns to awaiting_commit with a
//     commit_failed notification (the single-committer slot is freed).
//     Every other working state becomes failed (the other-stage rule).
//   - commit_queued with no live commit job (any age — waiting for another
//     import's commit is normal, a snoozed commit job counts as live)
//     returns to awaiting_commit with a commit_failed notification.
func (deps *Deps) watchdogRun(ctx context.Context) error {
	// Working states, committing included: both staleness and no-live-job
	// must hold. The status decides which FailTerminal rule applies below.
	var stalledWorking []stalledRow
	err := deps.DB.X.NewQuery(`
		SELECT id, status::text AS status FROM import_jobs j
		WHERE (status::text = ANY({:working}::text[]) OR status::text = 'committing')
		  AND updated_at < now() - {:stale}::interval
		  AND NOT EXISTS (
			SELECT 1 FROM river_job rj
			WHERE rj.args->>'import_job_id' = j.id::text
			  AND rj.state NOT IN ('completed', 'cancelled', 'discarded'))`).
		Bind(dbx.Params{
			"working": stateText(WorkingStates),
			"stale":   fmt.Sprintf("%d minutes", int(watchdogStaleAfter.Minutes())),
		}).
		WithContext(ctx).All(&stalledWorking)
	if err != nil {
		return fmt.Errorf("importer: watchdog: query working states: %w", err)
	}

	// commit_queued: only the live commit job matters, staleness does not.
	var stalledCommit []stalledRow
	err = deps.DB.X.NewQuery(`
		SELECT id, 'commit_queued' AS status FROM import_jobs j
		WHERE status::text = 'commit_queued'
		  AND NOT EXISTS (
			SELECT 1 FROM river_job rj
			WHERE rj.args->>'import_job_id' = j.id::text
			  AND rj.kind = 'commit'
			  AND rj.state NOT IN ('completed', 'cancelled', 'discarded'))`).
		WithContext(ctx).All(&stalledCommit)
	if err != nil {
		return fmt.Errorf("importer: watchdog: query commit_queued: %w", err)
	}

	for _, s := range stalledWorking {
		stage := s.Status
		if Status(s.Status) == StatusCommitting {
			// A stalled committing import follows the commit rule: back to
			// awaiting_commit, not failed — failOther must never CAS a
			// committing import.
			stage = StageCommit
		}
		deps.fail(ctx, s.ID, stage, "stalled: no heartbeat and no live job")
	}
	for _, s := range stalledCommit {
		deps.fail(ctx, s.ID, StageCommit, "commit job lost: no live commit job")
	}
	return nil
}

// fail applies the terminal rule to one import in its own transaction. The
// import_failed capture rides the same transaction (the CAS gate makes it
// once-per-terminal-failure); without a telemetry client it stays nil.
func (deps *Deps) fail(ctx context.Context, id uuid.UUID, stage, cause string) {
	jobID := id
	cancel := func(ctx context.Context, tx *db.Tx) error {
		return deps.CancelImportJobs(ctx, tx, jobID)
	}
	var capture Capture
	if deps.Tel != nil {
		capture = func(ctx context.Context, id uuid.UUID, stage string, cause error) {
			deps.Tel.Capture(ctx, "import_failed", map[string]any{
				"import_job_id": id.String(),
				"stage":         stage,
			})
		}
	}
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		return FailTerminal(ctx, tx, id, stage, fmt.Errorf("%s", cause), cancel, capture)
	})
	if err != nil {
		// Not fatal for the watchdog itself: the next run retries, and the
		// import has no heartbeat, so it is found again.
		slog.ErrorContext(ctx, "importer: watchdog: terminal failure failed", "import_job_id", id, "err", err)
		return
	}
	slog.WarnContext(ctx, "importer: watchdog: ended stuck import", "import_job_id", id, "stage", stage)
}

// stateText renders statuses as a Postgres text[] literal.
func stateText(statuses []Status) string {
	out := "{"
	for i, s := range statuses {
		if i > 0 {
			out += ","
		}
		out += string(s)
	}
	return out + "}"
}
