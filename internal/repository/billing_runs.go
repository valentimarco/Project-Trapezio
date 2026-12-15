package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gyver/internal/db"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

// BillingRunCounts is the contract's BillingRunCounts object. Fields have no
// omitempty: the stored '{}' default renders as all zeros.
type BillingRunCounts struct {
	Created        int `json:"created"`
	Recalculated   int `json:"recalculated"`
	Unchanged      int `json:"unchanged"`
	Blocked        int `json:"blocked"`
	ReadyForReview int `json:"ready_for_review"`
}

// BillingRun is one row of billing_runs.
type BillingRun struct {
	ID          uuid.UUID                  `db:"id" json:"id"`
	Trigger     string                     `db:"trigger" json:"trigger"`
	Status      string                     `db:"status" json:"status"`
	ImportJobID *uuid.UUID                 `db:"import_job_id" json:"import_job_id"`
	Counts      db.JSONB[BillingRunCounts] `db:"counts" json:"counts"`
	Error       *string                    `db:"error" json:"error"`
	StartedAt   *time.Time                 `db:"started_at" json:"started_at"`
	FinishedAt  *time.Time                 `db:"finished_at" json:"finished_at"`
	CreatedAt   time.Time                  `db:"created_at" json:"created_at"`
}

// BillingRunRunningError reports the live run that blocks a new one (409
// billing_run_running details.billing_run_id).
type BillingRunRunningError struct{ ID uuid.UUID }

func (e *BillingRunRunningError) Error() string { return "store: a billing run is already live" }

// BillingRuns is the billing_runs repository.
type BillingRuns struct{}

const billingRunSelect = `SELECT id, trigger, status, import_job_id, counts, error,
	started_at, finished_at, created_at FROM billing_runs`

func (BillingRuns) List(ctx context.Context, b dbx.Builder, p Page) (List[BillingRun], error) {
	p = p.Normalize()
	out := List[BillingRun]{Items: []BillingRun{}}
	if err := b.NewQuery("SELECT count(*) FROM billing_runs").WithContext(ctx).Row(&out.Total); err != nil {
		return out, err
	}
	err := b.NewQuery(billingRunSelect + " ORDER BY created_at DESC, id DESC LIMIT {:limit} OFFSET {:offset}").
		Bind(dbx.Params{"limit": p.Limit, "offset": p.Offset}).
		WithContext(ctx).All(&out.Items)
	if out.Items == nil {
		out.Items = []BillingRun{}
	}
	return out, err
}

func (BillingRuns) Get(ctx context.Context, b dbx.Builder, id uuid.UUID) (*BillingRun, error) {
	return one[BillingRun](ctx, b, billingRunSelect+" WHERE id = {:id}", dbx.Params{"id": id})
}

// Latest returns the newest billing run, or nil when none exists.
func (BillingRuns) Latest(ctx context.Context, b dbx.Builder) (*BillingRun, error) {
	run, err := one[BillingRun](ctx, b,
		billingRunSelect+" ORDER BY created_at DESC, id DESC LIMIT 1", dbx.Params{})
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return run, err
}

// Live returns the currently queued or running run, or nil when none is live.
func (BillingRuns) Live(ctx context.Context, b dbx.Builder) (*uuid.UUID, error) {
	var id uuid.UUID
	err := b.NewQuery(`SELECT id FROM billing_runs
		WHERE status IN ('queued', 'running') ORDER BY created_at, id LIMIT 1`).
		WithContext(ctx).Row(&id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &id, nil
}
