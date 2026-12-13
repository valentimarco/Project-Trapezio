// Package jobs wires the River client on the database/sql driver so job
// inserts can join the same *sql.Tx as dbx queries.
package jobs

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverdatabasesql"

	"gyver/internal/db"
)

const (
	QueueDefault = "default"
	QueueChunks  = "chunks"

	DefaultMaxAttempts = 5

	softStopTimeout = 30 * time.Second
)

// stopWatchdog is how long StopGracefully waits after initiating a soft stop
// before escalating to StopAndCancel: softStopTimeout plus margin. A var so
// tests can shorten it (SetStopWatchdog).
var stopWatchdog = 35 * time.Second

// Config configures the River client. With Work false the client is
// insert-only: no queues, no workers.
type Config struct {
	Workers      *river.Workers
	Periodic     []*river.PeriodicJob
	ChunkWorkers int
	ErrorHandler river.ErrorHandler
	Work         bool
}

// New builds a River client on the pool's database/sql handle.
func New(d *db.DB, c Config) (*river.Client[*sql.Tx], error) {
	rc := &river.Config{
		MaxAttempts:     DefaultMaxAttempts,
		ErrorHandler:    c.ErrorHandler,
		SoftStopTimeout: softStopTimeout,
		// River's own default logger runs at Warn (job lifecycle like
		// "Job errored; retrying" is Info) — route it through our default
		// instead so LOG_LEVEL governs it.
		Logger: slog.Default(),
		// River's 1h default is below the profile stage's timeout for
		// real-model runs; a longer rescuer threshold keeps the invariant
		// "a job's Timeout kills it before the rescuer would re-run it".
		RescueStuckJobsAfter: 2 * time.Hour,
	}
	if c.Work {
		chunks := c.ChunkWorkers
		if chunks <= 0 {
			chunks = 8
		}
		rc.Queues = map[string]river.QueueConfig{
			QueueDefault: {MaxWorkers: 10},
			QueueChunks:  {MaxWorkers: chunks},
		}
		rc.Workers = c.Workers
		rc.PeriodicJobs = c.Periodic
		// A chunk job holds its Tx on the pool while working; every running
		// job pins one connection. If the pool is smaller than the queue
		// concurrency plus headroom, the pool can self-deadlock once jobs
		// start acquiring extra connections (see db.Open).
		if need := 10 + chunks + 4; int(d.Pool.Config().MaxConns) < need {
			slog.Warn("jobs: DB_MAX_CONNS smaller than queue concurrency; raise it to avoid pool self-deadlock",
				"max_conns", d.Pool.Config().MaxConns, "want", need)
		}
	}
	return river.NewClient(riverdatabasesql.NewWithPgxListener(d.SQL, d.Pool), rc)
}

// Start starts fetching and working jobs. The client is started with a context
// detached from ctx (WithoutCancel): cancelling ctx — a SIGTERM's signal
// context — must not hard-stop running jobs. Shutdown is orchestrated by
// StopGracefully instead.
func Start(ctx context.Context, c *river.Client[*sql.Tx]) error {
	return c.Start(context.WithoutCancel(ctx))
}

// Stop soft-stops the client: running jobs get up to 30s to finish before
// their contexts are cancelled.
func Stop(ctx context.Context, c *river.Client[*sql.Tx]) error { return c.Stop(ctx) }

// StopGracefully stops the client for process shutdown. It first soft-stops,
// giving running jobs up to softStopTimeout (30s) to finish; if the client is
// still running after the watchdog grace period, it escalates to
// StopAndCancel, cancelling every running job's context. It blocks until the
// client has stopped or ctx is done.
//
// Call it with the signal-derived stop flow: main passes context.Background()
// and Docker's stop_grace_period (45s) bounds the process.
func StopGracefully(ctx context.Context, c *river.Client[*sql.Tx]) error {
	watchdog := time.AfterFunc(stopWatchdog, func() {
		slog.Warn("jobs: graceful stop timed out; cancelling running jobs")
		_ = c.StopAndCancel(context.Background())
	})
	defer watchdog.Stop()
	if err := c.Stop(ctx); err != nil {
		slog.Warn("jobs: soft stop", "err", err)
	}
	select {
	case <-c.Stopped():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
