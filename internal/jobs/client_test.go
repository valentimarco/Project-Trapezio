package jobs_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/jobs"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

type echoArgs struct {
	N int `json:"n"`
}

func (echoArgs) Kind() string { return "test_echo" }

type echoWorker struct {
	river.WorkerDefaults[echoArgs]
	ch chan int
}

func (w *echoWorker) Work(_ context.Context, j *river.Job[echoArgs]) error {
	w.ch <- j.Args.N
	return nil
}

func startWorking(t *testing.T, d *db.DB) (*river.Client[*sql.Tx], chan int) {
	t.Helper()
	ch := make(chan int, 10)
	ws := river.NewWorkers()
	river.AddWorker(ws, &echoWorker{ch: ch})
	c, err := jobs.New(d, jobs.Config{Workers: ws, Work: true, ChunkWorkers: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.Start(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = jobs.Stop(ctx, c)
	})
	return c, ch
}

func TestInsertTxAndWork(t *testing.T) {
	d := dbtest.New(t)
	c, ch := startWorking(t, d)
	ctx := context.Background()

	err := d.WithTx(ctx, func(tx *db.Tx) error {
		if _, err := c.InsertTx(ctx, tx.SQL, echoArgs{N: 1}, nil); err != nil {
			return err
		}
		return errors.New("rollback")
	})
	if err == nil {
		t.Fatal("expected rollback error")
	}
	select {
	case n := <-ch:
		t.Fatalf("rolled-back job ran: %d", n)
	case <-time.After(1500 * time.Millisecond):
	}

	if err := d.WithTx(ctx, func(tx *db.Tx) error {
		_, err := c.InsertTx(ctx, tx.SQL, echoArgs{N: 2}, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case n := <-ch:
		if n != 2 {
			t.Fatalf("got %d", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("job did not run")
	}
}

func TestUniqueByArgs(t *testing.T) {
	d := dbtest.New(t)
	c, err := jobs.New(d, jobs.Config{}) // insert-only
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	opts := &river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true}}
	var skipped []bool
	for range 2 {
		if err := d.WithTx(ctx, func(tx *db.Tx) error {
			r, err := c.InsertTx(ctx, tx.SQL, echoArgs{N: 7}, opts)
			if err != nil {
				return err
			}
			skipped = append(skipped, r.UniqueSkippedAsDuplicate)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if skipped[0] || !skipped[1] {
		t.Fatalf("skipped = %v", skipped)
	}
	var n int
	if err := d.SQL.QueryRow(`SELECT count(*) FROM river_job WHERE kind='test_echo'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("jobs = %d", n)
	}
}

func TestIsFinalAttempt(t *testing.T) {
	if !jobs.IsFinalAttempt(&rivertype.JobRow{Attempt: 5, MaxAttempts: 5}) {
		t.Fatal("5/5 should be final")
	}
	if jobs.IsFinalAttempt(&rivertype.JobRow{Attempt: 4, MaxAttempts: 5}) {
		t.Fatal("4/5 should not be final")
	}
}

// River refuses an empty Workers bundle; the placeholder keeps the binary
// startable until real job kinds exist.
func TestStartWithNoopWorker(t *testing.T) {
	d := dbtest.New(t)
	ws := river.NewWorkers()
	jobs.AddNoopWorker(ws)
	c, err := jobs.New(d, jobs.Config{Workers: ws, Work: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.Start(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := jobs.Stop(ctx, c); err != nil {
		t.Fatal(err)
	}
}

// blockArgs drives a worker that parks until a channel is closed, so the test
// controls when the job ends.
type blockArgs struct{}

func (blockArgs) Kind() string { return "test_block" }

type blockWorker struct {
	river.WorkerDefaults[blockArgs]
	started chan struct{}
	release chan struct{}
	jobCtx  chan context.Context
}

func (w *blockWorker) Work(ctx context.Context, _ *river.Job[blockArgs]) error {
	w.jobCtx <- ctx
	close(w.started)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.release:
		return nil
	}
}

// Cancelling the context passed to Start must NOT cancel running jobs: the
// client is started with a context detached from the signal context, and Stop /
// StopAndCancel orchestrate the shutdown instead.
func TestStart_DoesNotHardStopJobsOnCtxCancel(t *testing.T) {
	d := dbtest.New(t)
	w := &blockWorker{started: make(chan struct{}), release: make(chan struct{}), jobCtx: make(chan context.Context, 1)}
	ws := river.NewWorkers()
	river.AddWorker(ws, w)
	c, err := jobs.New(d, jobs.Config{Workers: ws, Work: true, ChunkWorkers: 2})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := jobs.Start(ctx, c); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer scancel()
		_ = jobs.Stop(sctx, c)
	})
	if _, err := c.Insert(context.Background(), blockArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}
	jctx := <-w.jobCtx

	cancel() // the signal fires; no Stop is called
	select {
	case <-jctx.Done():
		t.Fatal("job context was cancelled by the Start context")
	case <-time.After(500 * time.Millisecond):
	}

	// A later Stop must still soft-stop the client and return.
	close(w.release)
	stopped := make(chan error, 1)
	go func() { stopped <- jobs.Stop(context.Background(), c) }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("Stop: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not return")
	}
}

// StopGracefully escalates to StopAndCancel when a job is still running after
// the watchdog grace period: the job's context gets cancelled.
func TestStopGracefully_Escalates(t *testing.T) {
	d := dbtest.New(t)
	w := &blockWorker{started: make(chan struct{}), release: make(chan struct{}), jobCtx: make(chan context.Context, 1)}
	ws := river.NewWorkers()
	river.AddWorker(ws, w)
	c, err := jobs.New(d, jobs.Config{Workers: ws, Work: true, ChunkWorkers: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.Start(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Insert(context.Background(), blockArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.started:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not start")
	}
	jctx := <-w.jobCtx

	// The job stays parked: StopGracefully must escalate to StopAndCancel
	// after the watchdog grace period, cancelling the job's context.
	sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer scancel()
	jobs.SetStopWatchdog(300 * time.Millisecond)
	defer jobs.SetStopWatchdog(35 * time.Second)
	if err := jobs.StopGracefully(sctx, c); err != nil {
		t.Fatalf("StopGracefully: %v", err)
	}
	select {
	case <-jctx.Done():
	default:
		t.Fatal("job context was not cancelled by the watchdog")
	}
}
