// Package state is the import state machine: compare-and-set transitions,
// heartbeats, and terminal failures with their notifications. It sits on
// import_jobs.status (import_status enum in migration 00003).
package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/db"
	"gyver/internal/events"
)

// Status is one value of the import_status enum.
type Status string

// All 14 values of import_status, in pipeline order.
const (
	StatusUploaded        Status = "uploaded"
	StatusProfiling       Status = "profiling"
	StatusAwaitingReview  Status = "awaiting_review"
	StatusSplitting       Status = "splitting"
	StatusProcessing      Status = "processing"
	StatusResolving       Status = "resolving"
	StatusAwaitingMatches Status = "awaiting_matches"
	StatusDiffing         Status = "diffing"
	StatusAwaitingCommit  Status = "awaiting_commit"
	StatusCommitQueued    Status = "commit_queued"
	StatusCommitting      Status = "committing"
	StatusCompleted       Status = "completed"
	StatusFailed          Status = "failed"
	StatusCancelled       Status = "cancelled"
)

// StageCommit is the FailTerminal stage of the commit job, watched
// differently from every other stage.
const StageCommit = "commit"

// WorkingStates are the machine-owned states the watchdog watches (the
// commit-stage states are watched through their own rule).
var WorkingStates = []Status{StatusProfiling, StatusSplitting, StatusProcessing, StatusResolving, StatusDiffing}

// ErrWrongState reports a transition whose CAS matched 0 rows: the import is
// no longer (or never was) in one of the expected states.
type ErrWrongState struct {
	Current Status
}

func (e ErrWrongState) Error() string {
	return fmt.Sprintf("import in state %q: transition not allowed", e.Current)
}

// Transition moves the import from one of the from states to to in one
// compare-and-set UPDATE, in the caller's transaction.
//
// updated_at is touched by the import_jobs_touch trigger. error is cleared
// whenever the import moves forward again (any state but failed/cancelled);
// finished_at is set on the terminal states failed/cancelled/completed.
//
// When no row matches, the import's current status is fetched and
// ErrWrongState is returned; a missing import reports sql.ErrNoRows. A
// caller treating ErrWrongState as "the import moved on" exits cleanly.
func Transition(ctx context.Context, tx *db.Tx, id uuid.UUID, from []Status, to Status) error {
	var current string
	params := fromParams(from)
	params["to"] = string(to)
	params["id"] = id
	err := tx.X.NewQuery(`
		UPDATE import_jobs SET
			status = {:to}::import_status,
			error = CASE WHEN {:to}::import_status IN ('failed', 'cancelled') THEN error ELSE NULL END,
			finished_at = CASE WHEN {:to}::import_status IN ('failed', 'cancelled', 'completed') THEN now() ELSE finished_at END
		WHERE id = {:id}` + fromClause(from) + `
		RETURNING status::text`).
		Bind(params).
		WithContext(ctx).Row(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return notMatched(ctx, tx, id)
	}
	if err != nil {
		return fmt.Errorf("state: transition %s->%s: %w", from, to, err)
	}
	return emitStageEvent(ctx, tx, id, to)
}

// stageFor maps the state a transition enters to the gyver_stage event it
// emits: a working state is a stage start, a review/terminal state completes
// the stage that owns the previous state. commit_queued is the commit's
// queued phase; a failed/cancelled import stops the whole pipeline.
var stageFor = map[Status][2]string{
	StatusProfiling:       {"profile", "started"},
	StatusAwaitingReview:  {"profile", "completed"},
	StatusSplitting:       {"split", "started"},
	StatusProcessing:      {"split", "completed"},
	StatusResolving:       {"resolve", "started"},
	StatusAwaitingMatches: {"resolve", "completed"},
	StatusDiffing:         {"diff", "started"},
	StatusAwaitingCommit:  {"diff", "completed"},
	StatusCommitQueued:    {"commit", "queued"},
	StatusCommitting:      {"commit", "started"},
	StatusCompleted:       {"commit", "completed"},
	StatusFailed:          {"pipeline", "stopped"},
	StatusCancelled:       {"pipeline", "stopped"},
}

// emitStageEvent writes the gyver_stage notification for a transition, in
// the same transaction (a rolled-back transition emits nothing). A state
// without a mapping (uploaded) emits nothing.
func emitStageEvent(ctx context.Context, tx *db.Tx, id uuid.UUID, to Status) error {
	ev, ok := stageFor[to]
	if !ok {
		return nil
	}
	return events.NotifyStage(ctx, tx, id, ev[0], ev[1])
}

// fromClause builds the CAS predicate. An empty from never matches.
func fromClause(from []Status) string {
	if len(from) == 0 {
		return " AND false"
	}
	marks := make([]string, len(from))
	for i := range from {
		marks[i] = fmt.Sprintf("{:f%d}", i)
	}
	return " AND status::text IN (" + strings.Join(marks, ", ") + ")"
}

func fromParams(from []Status) dbx.Params {
	params := dbx.Params{}
	for i, s := range from {
		params[fmt.Sprintf("f%d", i)] = string(s)
	}
	return params
}

// notMatched resolves why the CAS matched nothing: the import is gone
// (sql.ErrNoRows) or sits in an unexpected state (ErrWrongState).
func notMatched(ctx context.Context, tx *db.Tx, id uuid.UUID) error {
	var current string
	err := tx.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("state: import %s not found: %w", id, sql.ErrNoRows)
	}
	if err != nil {
		return fmt.Errorf("state: look up import %s: %w", id, err)
	}
	return ErrWrongState{Current: Status(current)}
}

// Heartbeat touches updated_at: long stages call it periodically (every
// 10,000 rows, per chunk transaction, per commit batch) so the watchdog
// never mistakes a healthy long stage for a dead one. The trigger sets
// updated_at = now() on any UPDATE.
func Heartbeat(ctx context.Context, d *db.DB, id uuid.UUID) error {
	if _, err := d.X.NewQuery(`UPDATE import_jobs SET updated_at = now() WHERE id = {:id}`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Execute(); err != nil {
		return fmt.Errorf("state: heartbeat %s: %w", id, err)
	}
	return nil
}

// CancelJobs is how FailTerminal cancels the import's outstanding River jobs
// in the same transaction as the state change.
type CancelJobs func(ctx context.Context, tx *db.Tx) error

// Capture is the optional import_failed telemetry hook FailTerminal calls once
// per successful terminal transition, in the same transaction as the state
// change: the CAS gate means the event fires exactly once per terminal failure
// (a re-entry whose import already moved on captures nothing). Called inside
// the transaction; it must not fail (the telemetry client's Capture only
// logs). The commit stage deliberately captures nothing: its terminal rule
// returns the import to awaiting_commit instead of failed, so the funnel sees
// the retry through the next import_conflicts_decided / import_committed.
type Capture func(ctx context.Context, id uuid.UUID, stage string, cause error)

// FailTerminal ends a stage for good, in the caller's transaction.
//
// Every stage except the commit stage: the import becomes failed with error
// set, a failed notification is sent, and the outstanding jobs are cancelled
// through cancelJobs (pass nil when there is nothing to cancel).
//
// The commit stage (import in committing or commit_queued): the import
// returns to awaiting_commit with error set and a commit_failed
// notification — that frees the single-committer slot at once, so one bad
// import never blocks the others. Everything already committed stays
// committed; pressing commit again resumes with the uncommitted records.
//
// When the CAS matches 0 rows the import already left the stage (cancelled,
// failed, moved on): FailTerminal returns nil without side effects, so a
// final-attempt job exits cleanly.
//
// capture (nil-safe) is invoked on a matched CAS, inside the transaction (see
// Capture).
func FailTerminal(ctx context.Context, tx *db.Tx, id uuid.UUID, stage string, cause error, cancelJobs CancelJobs, capture Capture) error {
	if stage == StageCommit {
		return failCommit(ctx, tx, id, stage, cause)
	}
	return failOther(ctx, tx, id, stage, cause, cancelJobs, capture)
}

func failCommit(ctx context.Context, tx *db.Tx, id uuid.UUID, stage string, cause error) error {
	var one int
	err := tx.X.NewQuery(`
		UPDATE import_jobs SET status = 'awaiting_commit', error = {:err}
		WHERE id = {:id} AND status::text IN ('committing', 'commit_queued')
		RETURNING 1`).
		Bind(dbx.Params{"id": id, "err": causeMessage(stage, cause)}).
		WithContext(ctx).Row(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // already moved on: clean exit
	}
	if err != nil {
		return fmt.Errorf("state: fail commit stage for %s: %w", id, err)
	}
	return notifyTerminal(ctx, tx, id, "commit_failed", "Commit failed", stage, cause)
}

func failOther(ctx context.Context, tx *db.Tx, id uuid.UUID, stage string, cause error, cancelJobs CancelJobs, capture Capture) error {
	var one int
	err := tx.X.NewQuery(`
		UPDATE import_jobs SET status = 'failed', error = {:err}, finished_at = now()
		WHERE id = {:id} AND status::text = ANY({:working}::text[])
		RETURNING 1`).
		Bind(dbx.Params{"id": id, "err": causeMessage(stage, cause), "working": workingText()}).
		WithContext(ctx).Row(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // already moved on: clean exit
	}
	if err != nil {
		return fmt.Errorf("state: fail %s stage for %s: %w", stage, id, err)
	}
	if err := notifyTerminal(ctx, tx, id, "failed", "Import failed", stage, cause); err != nil {
		return err
	}
	// The stage-stopped event rides the same transaction (FailTerminal
	// updates the status directly, bypassing Transition's own emission).
	if err := emitStageEvent(ctx, tx, id, StatusFailed); err != nil {
		return err
	}
	if capture != nil {
		capture(ctx, id, stage, cause)
	}
	if cancelJobs != nil {
		return cancelJobs(ctx, tx)
	}
	return nil
}

// workingText renders WorkingStates as a Postgres text[] literal.
func workingText() string {
	parts := make([]string, len(WorkingStates))
	for i, s := range WorkingStates {
		parts[i] = string(s)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func causeMessage(stage string, cause error) string {
	if cause == nil {
		return stage + " failed"
	}
	return stage + " failed: " + cause.Error()
}

func notifyTerminal(ctx context.Context, tx *db.Tx, id uuid.UUID, kind, title, stage string, cause error) error {
	jobID := id
	_, err := events.Notify(ctx, tx, events.Notification{
		Kind:        kind,
		ImportJobID: &jobID,
		Title:       title,
		Payload:     map[string]any{"stage": stage, "error": causeMessage(stage, cause)},
	})
	if err != nil {
		return fmt.Errorf("state: %s notification: %w", kind, err)
	}
	return nil
}
