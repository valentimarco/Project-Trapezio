package pipeline

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gyver/internal/config"
	"gyver/internal/db/dbtest"
	"gyver/internal/jobs"
	"gyver/internal/llm"
)

// TestRegisterProfileWorker pins the wiring: pipeline.Register adds the
// profile worker, so an enqueued ProfileArgs runs and drives the import's
// state machine. Two pins in one flow:
//   - an attempt that is NOT the job's last one returns the error to River
//     (the job goes retryable) and the import stays where it is — the stage
//     does not fail on its first error;
//   - the FINAL attempt (MaxAttempts 1 on the second job) applies the terminal
//     rule: the import ends failed with the stage error.
func TestRegisterProfileWorker(t *testing.T) {
	d := dbtest.New(t)

	deps := &Deps{DB: d, LLM: &llm.Fake{}, Cfg: config.Config{DataDir: t.TempDir()}}
	ws := river.NewWorkers()
	Register(ws, deps)
	rc, err := jobs.New(d, jobs.Config{Workers: ws, Work: true})
	if err != nil {
		t.Fatal(err)
	}
	deps.River = rc

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := jobs.Start(ctx, rc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rc.Stop(context.Background()) })

	jobState := func(t *testing.T, id uuid.UUID, kind string) string {
		t.Helper()
		var state string
		if err := d.X.NewQuery(`SELECT state FROM river_job WHERE kind = {:kind}
			AND args->>'import_job_id' = {:id}`).
			Bind(dbx.Params{"kind": kind, "id": id.String()}).WithContext(ctx).Row(&state); err != nil {
			t.Fatalf("%s job not found: %v", kind, err)
		}
		return state
	}
	waitJobState := func(t *testing.T, id uuid.UUID, kind, want string) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for {
			if state := jobState(t, id, kind); state == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s job did not reach %q in time (state %q)", kind, want, jobState(t, id, kind))
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	// First attempt of a 5-attempt job: the error goes back to River, the
	// import does not fail (a missing file is a real error, but the retry
	// comes first).
	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_jobs
		(id, upload_id, storage_key, file_name, file_ext, file_size)
		VALUES ({:id}::uuid, {:up}, {:key}, 'missing.xlsx', 'xlsx', 10)`).
		Bind(dbx.Params{
			"id":  id,
			"up":  uuid.NewString(),
			"key": filepath.Join(t.TempDir(), "gone.xlsx"),
		}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := rc.Insert(ctx, ProfileArgs{ImportJobID: id}, nil); err != nil {
		t.Fatal(err)
	}
	waitJobState(t, id, "profile", string(rivertype.JobStateRetryable))
	var j struct {
		Status string  `db:"status"`
		Error  *string `db:"error"`
	}
	if err := d.X.NewQuery(`SELECT status::text AS status, error FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).One(&j); err != nil {
		t.Fatal(err)
	}
	if j.Status != "profiling" {
		t.Fatalf("status = %q after the first failed attempt, want profiling (not failed)", j.Status)
	}

	// Final attempt (max 1): the terminal rule applies — the import ends
	// failed with the stage error, and the job itself returns nil (River
	// completes it; a finished failure is never retried).
	id2 := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_jobs
		(id, upload_id, storage_key, file_name, file_ext, file_size)
		VALUES ({:id}::uuid, {:up}, {:key}, 'missing.xlsx', 'xlsx', 10)`).
		Bind(dbx.Params{
			"id":  id2,
			"up":  uuid.NewString(),
			"key": filepath.Join(t.TempDir(), "gone.xlsx"),
		}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := rc.Insert(ctx, ProfileArgs{ImportJobID: id2},
		&river.InsertOpts{MaxAttempts: 1}); err != nil {
		t.Fatal(err)
	}
	waitJobState(t, id2, "profile", "completed")
	if err := d.X.NewQuery(`SELECT status::text AS status, error FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id2}).WithContext(ctx).One(&j); err != nil {
		t.Fatal(err)
	}
	if j.Status != "failed" {
		t.Fatalf("status = %q, want failed after the final attempt", j.Status)
	}
	if j.Error == nil || !strings.Contains(*j.Error, "profile failed") {
		t.Fatalf("error = %v, want a profile stage failure", j.Error)
	}
}
