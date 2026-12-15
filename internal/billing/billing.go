// Package billing implements billing runs: the calculation job, its River
// worker, and the after-import trigger.
package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/jobs"
	"gyver/internal/repository"
)

// Args is the River job args of a billing run.
type Args struct {
	RunID uuid.UUID `json:"run_id"`
}

func (Args) Kind() string { return "billing_run" }

func (Args) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       jobs.QueueDefault,
		MaxAttempts: jobs.DefaultMaxAttempts,
	}
}

// Register adds the billing run worker to ws.
func Register(ws *river.Workers, d *db.DB) {
	if d == nil {
		return
	}
	river.AddWorker(ws, &Worker{DB: d})
}

// StartRunTx creates a queued billing run and enqueues its job in the caller's
// transaction. A live run makes the insert a no-op and returns
// *repository.BillingRunRunningError with its id.
func StartRunTx(ctx context.Context, tx *db.Tx, rc *river.Client[*sql.Tx], trigger string, importJobID *uuid.UUID) (*repository.BillingRun, error) {
	if rc == nil {
		return nil, errors.New("billing: start run: River client not set")
	}
	var job any
	if importJobID != nil {
		job = importJobID.String()
	}
	var id uuid.UUID
	err := tx.X.NewQuery(`INSERT INTO billing_runs (trigger, status, import_job_id)
		VALUES ({:trigger}, 'queued', {:job}::uuid)
		ON CONFLICT DO NOTHING RETURNING id`).
		Bind(dbx.Params{"trigger": trigger, "job": job}).Row(&id)
	if errors.Is(err, sql.ErrNoRows) {
		live, lerr := (repository.BillingRuns{}).Live(ctx, tx.X)
		if lerr != nil {
			return nil, lerr
		}
		if live == nil {
			return nil, errors.New("billing: start run: live run conflict without a live row")
		}
		return nil, &repository.BillingRunRunningError{ID: *live}
	}
	if err != nil {
		return nil, fmt.Errorf("billing: insert run: %w", err)
	}
	if _, err := rc.InsertTx(ctx, tx.SQL, Args{RunID: id}, nil); err != nil {
		return nil, fmt.Errorf("billing: enqueue run %s: %w", id, err)
	}
	return (repository.BillingRuns{}).Get(ctx, tx.X, id)
}

// StartRun creates a queued billing run and enqueues its River job in one
// transaction.
func StartRun(ctx context.Context, d *db.DB, rc *river.Client[*sql.Tx], trigger string, importJobID *uuid.UUID) (*repository.BillingRun, error) {
	var out *repository.BillingRun
	err := d.WithTx(ctx, func(tx *db.Tx) error {
		var err error
		out, err = StartRunTx(ctx, tx, rc, trigger, importJobID)
		return err
	})
	return out, err
}

// AfterImportTrigger is the commit stage's BillingTrigger: when
// BILLING_RUN_AFTER_IMPORT is true it queues an import_commit run in the
// commit's final transaction.
type AfterImportTrigger struct {
	Cfg   config.Config
	DB    *db.DB
	River *river.Client[*sql.Tx]
}

func (t AfterImportTrigger) Trigger(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
	if !t.Cfg.BillingRunAfterImport {
		return nil
	}
	jobID := importJobID
	_, err := StartRunTx(ctx, tx, t.River, "import_commit", &jobID)
	var running *repository.BillingRunRunningError
	if errors.As(err, &running) {
		// A run is already queued/running: do not fail the commit; the live
		// run (or the next one) covers the newly committed data.
		slog.DebugContext(ctx, "billing: after-import run skipped, one is already live",
			"import_job_id", importJobID, "billing_run_id", running.ID)
		return nil
	}
	if err != nil {
		return fmt.Errorf("billing: after-import run: %w", err)
	}
	return nil
}
