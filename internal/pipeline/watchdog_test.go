package pipeline

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/jobs"
)

// probeArgs stands in for any pipeline job kind: the watchdog finds an
// import's jobs through the import_job_id key of the args JSON.
type probeArgs struct {
	ImportJobID uuid.UUID `json:"import_job_id"`
}

func (probeArgs) Kind() string { return "test_probe" }

// probeCommitArgs uses the real commit kind, since the watchdog checks the
// commit job kind for a commit_queued import.
type probeCommitArgs struct {
	ImportJobID uuid.UUID `json:"import_job_id"`
}

func (probeCommitArgs) Kind() string { return "commit" }

func newRiverClient(t *testing.T, d *db.DB) *river.Client[*sql.Tx] {
	t.Helper()
	rc, err := jobs.New(d, jobs.Config{}) // insert-only
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

func insertJob(t *testing.T, rc *river.Client[*sql.Tx], args river.JobArgs) *rivertype.JobRow {
	t.Helper()
	j, err := rc.Insert(context.Background(), args, nil)
	if err != nil {
		t.Fatal(err)
	}
	return j.Job
}

func setJobState(t *testing.T, d *db.DB, jobID int64, state string) {
	t.Helper()
	// Finalized states require finalized_at to be set (river_job's check
	// constraint); direct UPDATEs bypass River's own bookkeeping.
	if _, err := d.SQL.Exec(`UPDATE river_job
		SET state = $2::river_job_state,
		    finalized_at = CASE WHEN $2::text IN ('completed', 'cancelled', 'discarded') THEN now() ELSE finalized_at END
		WHERE id = $1`, jobID, state); err != nil {
		t.Fatal(err)
	}
}

func newImport(t *testing.T, d *db.DB, status string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := d.SQL.Exec(`INSERT INTO import_jobs (id, file_name, file_ext, file_size, upload_id, storage_key, status)
		VALUES ($1, 'f.xlsx', 'xlsx', 10, $2, 'imports/' || $2::text, $3::import_status)`,
		id, "up-"+id.String(), status)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// makeStale backdates updated_at, simulating an import whose last heartbeat
// is older than the watchdog threshold. The updated_at trigger must be
// disabled for the update to stick.
func makeStale(t *testing.T, d *db.DB, id uuid.UUID) {
	t.Helper()
	if _, err := d.SQL.Exec(`ALTER TABLE import_jobs DISABLE TRIGGER import_jobs_touch`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.SQL.Exec(`ALTER TABLE import_jobs ENABLE TRIGGER import_jobs_touch`) })
	if _, err := d.SQL.Exec(`UPDATE import_jobs SET updated_at = now() - interval '2 hours' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

func statusOf(t *testing.T, d *db.DB, id uuid.UUID) string {
	t.Helper()
	var s string
	if err := d.SQL.QueryRow(`SELECT status::text FROM import_jobs WHERE id = $1`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func errorText(t *testing.T, d *db.DB, id uuid.UUID) string {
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

func jobState(t *testing.T, d *db.DB, jobID int64) string {
	t.Helper()
	var s string
	if err := d.SQL.QueryRow(`SELECT state FROM river_job WHERE id = $1`, jobID).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// An import with a stale heartbeat whose only job sits in retryable backoff
// is alive: the job will run again, so the watchdog must leave it alone.
func TestWatchdog_IgnoresRetryableJob(t *testing.T) {
	d := dbtest.New(t)
	rc := newRiverClient(t, d)
	ctx := context.Background()

	id := newImport(t, d, "processing")
	makeStale(t, d, id)
	job := insertJob(t, rc, probeArgs{ImportJobID: id})
	setJobState(t, d, job.ID, "retryable")

	if err := (&Deps{DB: d, River: rc}).watchdogRun(ctx); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, d, id); got != "processing" {
		t.Fatalf("status = %s, want processing (job is retryable, not dead)", got)
	}
	if n := notifCount(t, d, "failed"); n != 0 {
		t.Fatalf("failed notifications = %d", n)
	}
}

// An import with a stale heartbeat and no live job is an orphan: it gets the
// terminal failure. (A live job of any state — even retryable backoff — keeps
// it alive; that is the retryable rule above.)
func TestWatchdog_FailsOrphan(t *testing.T) {
	d := dbtest.New(t)
	rc := newRiverClient(t, d)
	ctx := context.Background()

	id := newImport(t, d, "processing")
	makeStale(t, d, id)

	if err := (&Deps{DB: d, River: rc}).watchdogRun(ctx); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, d, id); got != "failed" {
		t.Fatalf("status = %s, want failed", got)
	}
	if errorText(t, d, id) == "" {
		t.Fatal("error not set")
	}
	if n := notifCount(t, d, "failed"); n != 1 {
		t.Fatalf("failed notifications = %d, want 1", n)
	}
}

// CancelImportJobs cancels every non-final job of an import in the caller's
// transaction; finalized jobs are left alone.
func TestCancelImportJobs(t *testing.T) {
	d := dbtest.New(t)
	rc := newRiverClient(t, d)
	ctx := context.Background()

	id := newImport(t, d, "processing")
	jobA := insertJob(t, rc, probeArgs{ImportJobID: id}) // available
	jobB := insertJob(t, rc, probeArgs{ImportJobID: id}) // second job, same import
	setJobState(t, d, jobB.ID, "completed")

	err := d.WithTx(ctx, func(tx *db.Tx) error {
		return (&Deps{DB: d, River: rc}).CancelImportJobs(ctx, tx, id)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := jobState(t, d, jobA.ID); got != "cancelled" {
		t.Fatalf("available job state = %s, want cancelled", got)
	}
	if got := jobState(t, d, jobB.ID); got != "completed" {
		t.Fatalf("completed job state = %s, want completed", got)
	}
}

// A stalled committing import follows the commit rule, not the failed rule:
// it returns to awaiting_commit with commit_failed (freeing the
// single-committer slot), never to failed.
func TestWatchdog_CommittingStalledReturnsToAwaitingCommit(t *testing.T) {
	d := dbtest.New(t)
	rc := newRiverClient(t, d)
	ctx := context.Background()

	id := newImport(t, d, "committing")
	makeStale(t, d, id)

	if err := (&Deps{DB: d, River: rc}).watchdogRun(ctx); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, d, id); got != "awaiting_commit" {
		t.Fatalf("status = %s, want awaiting_commit", got)
	}
	if errorText(t, d, id) == "" {
		t.Fatal("error not set")
	}
	if n := notifCount(t, d, "commit_failed"); n != 1 {
		t.Fatalf("commit_failed notifications = %d, want 1", n)
	}
	if n := notifCount(t, d, "failed"); n != 0 {
		t.Fatalf("failed notifications = %d, want 0", n)
	}

	// The single-committer slot must be free again: another import can commit.
	id2 := newImport(t, d, "commit_queued")
	if err := d.WithTx(ctx, func(tx *db.Tx) error {
		return Transition(ctx, tx, id2, []Status{StatusCommitQueued}, StatusCommitting)
	}); err != nil {
		t.Fatalf("committing slot not freed: %v", err)
	}
}

// A committing import with a live River job is alive, however stale its
// heartbeat: the commit is working (or will be retried), so the watchdog
// must leave it alone.
func TestWatchdog_CommittingWithLiveJobIgnored(t *testing.T) {
	d := dbtest.New(t)
	rc := newRiverClient(t, d)
	ctx := context.Background()

	id := newImport(t, d, "committing")
	makeStale(t, d, id)
	job := insertJob(t, rc, probeCommitArgs{ImportJobID: id})
	setJobState(t, d, job.ID, "retryable")

	if err := (&Deps{DB: d, River: rc}).watchdogRun(ctx); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, d, id); got != "committing" {
		t.Fatalf("status = %s, want committing (live job present)", got)
	}
	if n := notifCount(t, d, "commit_failed"); n != 0 {
		t.Fatalf("commit_failed notifications = %d, want 0", n)
	}
	if n := notifCount(t, d, "failed"); n != 0 {
		t.Fatalf("failed notifications = %d, want 0", n)
	}
}

// commit_queued is watched differently: without the staleness requirement,
// but only when no live commit job exists. A discarded commit job sends the
// import back to awaiting_commit with commit_failed; a retryable (snoozed)
// commit job keeps it waiting.
func TestWatchdog_CommitQueuedReturnsToAwaitingCommit(t *testing.T) {
	d := dbtest.New(t)
	rc := newRiverClient(t, d)
	ctx := context.Background()

	idStuck := newImport(t, d, "commit_queued")
	jobStuck := insertJob(t, rc, probeCommitArgs{ImportJobID: idStuck})
	setJobState(t, d, jobStuck.ID, "discarded")

	idLive := newImport(t, d, "commit_queued")
	jobLive := insertJob(t, rc, probeCommitArgs{ImportJobID: idLive})
	setJobState(t, d, jobLive.ID, "retryable")

	if err := (&Deps{DB: d, River: rc}).watchdogRun(ctx); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, d, idStuck); got != "awaiting_commit" {
		t.Fatalf("stuck import status = %s, want awaiting_commit", got)
	}
	if errorText(t, d, idStuck) == "" {
		t.Fatal("stuck import: error not set")
	}
	if n := notifCount(t, d, "commit_failed"); n != 1 {
		t.Fatalf("commit_failed notifications = %d, want 1", n)
	}
	if got := statusOf(t, d, idLive); got != "commit_queued" {
		t.Fatalf("live import status = %s, want commit_queued untouched", got)
	}
}
