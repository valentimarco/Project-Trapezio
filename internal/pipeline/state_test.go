package pipeline_test

import (
	"context"
	"database/sql"
	"errors"
	"gyver/internal/pipeline"
	"testing"

	"github.com/google/uuid"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
)

func newImport(t *testing.T, d *db.DB, status pipeline.Status) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := d.SQL.Exec(`INSERT INTO import_jobs (id, file_name, file_ext, file_size, upload_id, storage_key, status)
		VALUES ($1, 'clienti.xlsx', 'xlsx', 100, $2, 'imports/' || $2::text, $3::import_status)`,
		id, "up-"+id.String(), string(status))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func statestatusOf(t *testing.T, d *db.DB, id uuid.UUID) pipeline.Status {
	t.Helper()
	var s string
	if err := d.SQL.QueryRow(`SELECT status::text FROM import_jobs WHERE id = $1`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return pipeline.Status(s)
}

func stateerrorOf(t *testing.T, d *db.DB, id uuid.UUID) string {
	t.Helper()
	var s sql.NullString
	if err := d.SQL.QueryRow(`SELECT error FROM import_jobs WHERE id = $1`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s.String
}

func notifCount(t *testing.T, d *db.DB, kind string) int {
	t.Helper()
	var n int
	if err := d.SQL.QueryRow(`SELECT count(*) FROM notifications WHERE kind = $1::notification_kind`, kind).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTransition_CAS(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	id := newImport(t, d, pipeline.StatusUploaded)

	err := d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.Transition(ctx, tx, id, []pipeline.Status{pipeline.StatusUploaded}, pipeline.StatusProfiling)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := statestatusOf(t, d, id); got != pipeline.StatusProfiling {
		t.Fatalf("status = %s", got)
	}

	// Repeating the same transition must fail with the current state reported.
	err = d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.Transition(ctx, tx, id, []pipeline.Status{pipeline.StatusUploaded}, pipeline.StatusProfiling)
	})
	var wrong pipeline.ErrWrongState
	if !errors.As(err, &wrong) {
		t.Fatalf("want ErrWrongState, got %v", err)
	}
	if wrong.Current != pipeline.StatusProfiling {
		t.Fatalf("Current = %s, want profiling", wrong.Current)
	}
	if got := statestatusOf(t, d, id); got != pipeline.StatusProfiling {
		t.Fatalf("status changed on rejected transition: %s", got)
	}
}

func TestTransition_ClearsErrorOnForward(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	id := newImport(t, d, pipeline.StatusAwaitingCommit)
	if _, err := d.SQL.Exec(`UPDATE import_jobs SET error = 'previous failure' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}

	err := d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.Transition(ctx, tx, id, []pipeline.Status{pipeline.StatusAwaitingCommit}, pipeline.StatusCommitQueued)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := statestatusOf(t, d, id); got != pipeline.StatusCommitQueued {
		t.Fatalf("status = %s", got)
	}
	if e := stateerrorOf(t, d, id); e != "" {
		t.Fatalf("error not cleared on forward transition: %q", e)
	}
}

func TestFailTerminal_CommitReturnsToAwaitingCommit(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	id := newImport(t, d, pipeline.StatusCommitting)

	err := d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.FailTerminal(ctx, tx, id, pipeline.StageCommit, errors.New("boom"), nil, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := statestatusOf(t, d, id); got != pipeline.StatusAwaitingCommit {
		t.Fatalf("status = %s, want awaiting_commit", got)
	}
	if e := stateerrorOf(t, d, id); e == "" {
		t.Fatal("error not set")
	}
	if n := notifCount(t, d, "commit_failed"); n != 1 {
		t.Fatalf("commit_failed notifications = %d", n)
	}

	// The single-committer slot must be free again: another import can commit.
	id2 := newImport(t, d, pipeline.StatusCommitQueued)
	err = d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.Transition(ctx, tx, id2, []pipeline.Status{pipeline.StatusCommitQueued}, pipeline.StatusCommitting)
	})
	if err != nil {
		t.Fatalf("committing slot not freed: %v", err)
	}
}

func TestFailTerminal_OtherStageFails(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	id := newImport(t, d, pipeline.StatusProcessing)

	err := d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.FailTerminal(ctx, tx, id, "processing", errors.New("bad row"), nil, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := statestatusOf(t, d, id); got != pipeline.StatusFailed {
		t.Fatalf("status = %s, want failed", got)
	}
	if e := stateerrorOf(t, d, id); e == "" {
		t.Fatal("error not set")
	}
	if n := notifCount(t, d, "failed"); n != 1 {
		t.Fatalf("failed notifications = %d", n)
	}
}

// When the import already left the stage (cancelled by the user, already
// failed, or moved on), FailTerminal exits cleanly: nothing changes, no
// notification, no error.
func TestFailTerminal_CleanExit(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()

	id := newImport(t, d, pipeline.StatusCancelled)
	err := d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.FailTerminal(ctx, tx, id, "processing", errors.New("late failure"), nil, nil)
	})
	if err != nil {
		t.Fatalf("non-commit stage: %v", err)
	}
	if got := statestatusOf(t, d, id); got != pipeline.StatusCancelled {
		t.Fatalf("status = %s, want cancelled", got)
	}

	id2 := newImport(t, d, pipeline.StatusFailed)
	err = d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.FailTerminal(ctx, tx, id2, pipeline.StageCommit, errors.New("late failure"), nil, nil)
	})
	if err != nil {
		t.Fatalf("commit stage: %v", err)
	}
	if got := statestatusOf(t, d, id2); got != pipeline.StatusFailed {
		t.Fatalf("status = %s, want failed", got)
	}
	if n := notifCount(t, d, "failed") + notifCount(t, d, "commit_failed"); n != 0 {
		t.Fatalf("clean exit produced %d notifications", n)
	}
}

// The capture hook fires exactly once per terminal failure: once on a matched
// CAS, never on a clean exit (the import already left the stage), and never on
// the commit stage's return to awaiting_commit (the import is not failed).
func TestFailTerminal_CaptureFiresOnce(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()

	var fires int
	capture := func(ctx context.Context, id uuid.UUID, stage string, cause error) {
		fires++
		if stage != "processing" || cause == nil {
			t.Errorf("unexpected capture: stage %q cause %v", stage, cause)
		}
	}

	id := newImport(t, d, pipeline.StatusProcessing)
	err := d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.FailTerminal(ctx, tx, id, "processing", errors.New("bad row"), nil, capture)
	})
	if err != nil {
		t.Fatal(err)
	}
	if fires != 1 {
		t.Fatalf("capture fired %d times, want 1", fires)
	}

	// The import is already failed: a second call captures nothing.
	err = d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.FailTerminal(ctx, tx, id, "processing", errors.New("late failure"), nil, capture)
	})
	if err != nil {
		t.Fatal(err)
	}
	if fires != 1 {
		t.Fatalf("clean exit captured (%d), want still 1", fires)
	}

	// The commit stage returns to awaiting_commit: no capture.
	id2 := newImport(t, d, pipeline.StatusCommitting)
	err = d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.FailTerminal(ctx, tx, id2, pipeline.StageCommit, errors.New("boom"), nil, capture)
	})
	if err != nil {
		t.Fatal(err)
	}
	if fires != 1 {
		t.Fatalf("commit-stage terminal captured (%d), want still 1", fires)
	}
}

// Transition emits gyver_stage pre/post events in the same transaction: a
// working state is "started", a review/terminal state completes the stage
// that owns the previous state.
func TestTransitionEmitsStageEvents(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	id := newImport(t, d, pipeline.StatusUploaded)

	err := d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.Transition(ctx, tx, id,
			[]pipeline.Status{pipeline.StatusUploaded}, pipeline.StatusProfiling)
	})
	if err != nil {
		t.Fatalf("-> profiling: %v", err)
	}
	err = d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.Transition(ctx, tx, id,
			[]pipeline.Status{pipeline.StatusProfiling}, pipeline.StatusAwaitingReview)
	})
	if err != nil {
		t.Fatalf("-> awaiting_review: %v", err)
	}

	var events string
	if err := d.SQL.QueryRow(`SELECT string_agg(kind::text || ':' || (payload->>'stage') || ':' || (payload->>'phase'), ', ' ORDER BY id)
		FROM notifications WHERE import_job_id = $1::uuid`, id.String()).Scan(&events); err != nil {
		t.Fatal(err)
	}
	want := "gyver_stage:profile:started, gyver_stage:profile:completed"
	if events != want {
		t.Fatalf("events = %q, want %q", events, want)
	}
}

// A stage failure emits the pipeline:stopped event even though FailTerminal
// updates the status directly (not through Transition).
func TestFailTerminalEmitsStopped(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	id := newImport(t, d, pipeline.StatusProfiling)

	err := d.WithTx(ctx, func(tx *db.Tx) error {
		return pipeline.FailTerminal(ctx, tx, id, "profile", errors.New("boom"), nil, nil)
	})
	if err != nil {
		t.Fatalf("FailTerminal: %v", err)
	}

	var ev string
	if err := d.SQL.QueryRow(`SELECT payload->>'phase' FROM notifications
		WHERE import_job_id = $1::uuid AND kind = 'gyver_stage' ORDER BY id DESC LIMIT 1`, id.String()).Scan(&ev); err != nil {
		t.Fatal(err)
	}
	if ev != "stopped" {
		t.Fatalf("last stage event phase = %q, want stopped", ev)
	}
}
