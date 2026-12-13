package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
)

// Stage jobs are unique per (import, kind): a stage is never enqueued twice.
// Chunk jobs are unique by their natural key, so a re-run split cannot
// enqueue a second job for the same chunk — while a second chunk still can.
func TestArgsUniqueness(t *testing.T) {
	d := dbtest.New(t)
	rc := newRiverClient(t, d)
	ctx := context.Background()
	id := uuid.New()

	skip := func(args river.JobArgs) bool {
		t.Helper()
		var dup bool
		err := d.WithTx(ctx, func(tx *db.Tx) error {
			res, err := rc.InsertTx(ctx, tx.SQL, args, nil)
			if err != nil {
				return err
			}
			dup = res.UniqueSkippedAsDuplicate
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return dup
	}

	if skip(ProfileArgs{ImportJobID: id}) {
		t.Fatal("first profile insert must not be skipped")
	}
	if !skip(ProfileArgs{ImportJobID: id}) {
		t.Fatal("second profile insert for the same import must be skipped")
	}

	chunk := ProcessChunkArgs{ImportJobID: id, SheetIndex: 1, ChunkIndex: 2, ChunkID: uuid.New()}
	if skip(chunk) {
		t.Fatal("first chunk insert must not be skipped")
	}
	if !skip(chunk) {
		t.Fatal("re-inserting the same chunk must be skipped")
	}
	// A different chunk of the same import is a new job.
	if skip(ProcessChunkArgs{ImportJobID: id, SheetIndex: 1, ChunkIndex: 3, ChunkID: uuid.New()}) {
		t.Fatal("a different chunk must not be skipped")
	}
	// Diff of a different scope is still one job per import.
	if skip(DiffArgs{ImportJobID: id, Scope: "all"}) {
		t.Fatal("first diff insert must not be skipped")
	}
	if !skip(DiffArgs{ImportJobID: id, Scope: "stale"}) {
		t.Fatal("diff uniqueness is per import, not per scope")
	}
}

// TestUniqueOpts_StageJobsReenqueueable: a COMPLETED stage job never blocks a
// new insert of the same kind for the same import (the diff and commit jobs
// are legitimately enqueued again after a stale re-diff or a returned
// commit), while a live duplicate still collapses to one job. The job row is
// marked completed directly in river_job, the way a worker run leaves it.
func TestUniqueOpts_StageJobsReenqueueable(t *testing.T) {
	d := dbtest.New(t)
	rc := newRiverClient(t, d)
	ctx := context.Background()
	id := uuid.New()

	insert := func(args river.JobArgs) (dup bool) {
		t.Helper()
		err := d.WithTx(ctx, func(tx *db.Tx) error {
			res, err := rc.InsertTx(ctx, tx.SQL, args, nil)
			if err != nil {
				return err
			}
			dup = res.UniqueSkippedAsDuplicate
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return dup
	}

	if insert(DiffArgs{ImportJobID: id, Scope: "all"}) {
		t.Fatal("first diff insert must not be skipped")
	}
	if _, err := d.X.NewQuery(`UPDATE river_job SET state = 'completed', finalized_at = now()
		WHERE kind = 'diff' AND args->>'import_job_id' = {:id}`).
		Bind(dbx.Params{"id": id.String()}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	if insert(DiffArgs{ImportJobID: id, Scope: "all"}) {
		t.Fatal("re-enqueueing the diff after its job completed must not be skipped")
	}
	var rows int
	if err := d.X.NewQuery(`SELECT count(*) FROM river_job
		WHERE kind = 'diff' AND args->>'import_job_id' = {:id}`).
		Bind(dbx.Params{"id": id.String()}).WithContext(ctx).Row(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("river_job rows for kind diff = %d, want 2 (the completed one and the new one)", rows)
	}

	// Same rule for the commit job.
	if insert(CommitArgs{ImportJobID: id}) {
		t.Fatal("first commit insert must not be skipped")
	}
	if _, err := d.X.NewQuery(`UPDATE river_job SET state = 'completed', finalized_at = now()
		WHERE kind = 'commit' AND args->>'import_job_id' = {:id}`).
		Bind(dbx.Params{"id": id.String()}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	if insert(CommitArgs{ImportJobID: id}) {
		t.Fatal("re-enqueueing the commit after its job completed must not be skipped")
	}

	// A live duplicate still collapses (TestArgsUniqueness's semantics).
	if !insert(CommitArgs{ImportJobID: id}) {
		t.Fatal("a live duplicate commit job must be skipped")
	}
}

// TestStageJobs_Timeouts pins the per-worker job timeouts: the five stage
// workers run 30 minutes and the chunk worker 5, both well below the River
// client's rescue threshold (1h) and far above the client's 1-minute default
// that used to kill every job in flight.
func TestStageJobs_Timeouts(t *testing.T) {
	d := &Deps{CfgPipeline: Defaults()}
	cases := []struct {
		name    string
		timeout func() time.Duration
		want    time.Duration
	}{
		{"profile", func() time.Duration { return profileWorker{deps: d}.Timeout(nil) }, 90 * time.Minute},
		{"split", func() time.Duration { return splitWorker{deps: d}.Timeout(nil) }, 30 * time.Minute},
		{"resolve", func() time.Duration { return resolveWorker{deps: d}.Timeout(nil) }, 30 * time.Minute},
		{"diff", func() time.Duration { return diffWorker{deps: d}.Timeout(nil) }, 30 * time.Minute},
		{"commit", func() time.Duration { return commitWorker{deps: d}.Timeout(nil) }, 30 * time.Minute},
		{"chunk", func() time.Duration { return chunkWorker{deps: d}.Timeout(nil) }, 5 * time.Minute},
	}
	for _, c := range cases {
		if got := c.timeout(); got != c.want {
			t.Errorf("%s worker Timeout = %s, want %s", c.name, got, c.want)
		}
	}
}
