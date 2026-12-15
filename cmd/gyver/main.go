// Command gyver is the entrypoint: serve, worker and migrate subcommands.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/riverqueue/river"

	"gyver/internal/billing"
	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/events"
	apphttp "gyver/internal/http"
	"gyver/internal/jobs"
	"gyver/internal/llm"
	"gyver/internal/pipeline"
	"gyver/internal/storage"
	"gyver/internal/telemetry"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage: gyver <command> [flags]

commands:
  serve [--with-workers]   run the HTTP API
  worker                   run background workers
  migrate                  apply database migrations
  healthcheck              ping the database (exit 0 = healthy, 1 = not)
`

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "serve":
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		withWorkers := fs.Bool("with-workers", false, "also run background workers in-process")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return exitCode(serve(*withWorkers))
	case "worker":
		fs := flag.NewFlagSet("worker", flag.ContinueOnError)
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return exitCode(worker())
	case "migrate":
		fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return exitCode(migrate())
	case "healthcheck":
		fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return exitCode(healthcheck())
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func exitCode(err error) int {
	if err != nil {
		slog.Error("fatal", "err", err)
		return 1
	}
	return 0
}

// newTelemetry builds the PostHog client, routes slog errors through it and
// returns a close func for deferral.
func newTelemetry(cfg config.Config, service string) (*telemetry.Client, func(), error) {
	tel, err := telemetry.New(cfg, service)
	if err != nil {
		return nil, nil, err
	}
	// Wrap a standalone handler: slog.Default().Handler() writes through the log
	// package, which SetDefault redirects back into slog, deadlocking on log's mutex.
	level := slog.LevelInfo
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		return nil, nil, fmt.Errorf("telemetry: bad LOG_LEVEL %q: %w", cfg.LogLevel, err)
	}
	slog.SetDefault(slog.New(tel.SlogHandler(slog.NewTextHandler(os.Stderr,
		&slog.HandlerOptions{Level: level}))))
	return tel, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tel.Close(ctx); err != nil {
			slog.Warn("telemetry close", "err", err)
		}
	}, nil
}

func migrate() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	d, err := db.Open(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := db.Migrate(ctx, d.SQL, cfg.MigrationsDir); err != nil {
		return err
	}
	slog.Info("migrations applied")
	return nil
}

// healthcheck pings the database: used by the compose healthcheck. It prints
// nothing on success and the error on failure; run() maps it to 0/1.
func healthcheck() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d, err := db.Open(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Ping(ctx); err != nil {
		return fmt.Errorf("db ping: %w", err)
	}
	return nil
}

// newJobs builds the River client: importer workers on the workers bundle,
// periodic jobs from the importer package. Deps is shared by pointer so the
// River client can be filled in after the client exists (periodic job
// constructors need the workers bundle, which needs deps). Later tasks hand
// the Deps to HTTP handlers and tus hooks as well.
func newJobs(cfg config.Config, d *db.DB, tel *telemetry.Client, work bool) (*river.Client[*sql.Tx], *pipeline.Deps, error) {
	ws := river.NewWorkers()
	deps := &pipeline.Deps{
		DB:          d,
		Store:       storage.NewLocal(cfg.DataDir),
		LLM:         llm.NewHTTP(cfg.LLMBaseURL, cfg.LLMAPIKey, cfg.LLMModel, cfg.LLMTemperature, cfg.LLMRequireParameters, tel),
		Tel:         tel,
		Cfg:         cfg,
		CfgPipeline: pipeline.ConfigFrom(cfg),
	}
	periodic := pipeline.Register(ws, deps)
	jc, err := jobs.New(d, jobs.Config{
		Workers:      ws,
		Periodic:     periodic,
		ChunkWorkers: cfg.ChunkWorkers,
		ErrorHandler: tel.RiverErrorHandler(),
		Work:         work,
	})
	if err != nil {
		return nil, nil, err
	}
	deps.River = jc
	deps.Billing = billing.AfterImportTrigger{Cfg: cfg, DB: d, River: jc}
	return jc, deps, nil
}

func worker() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	tel, closeTel, err := newTelemetry(cfg, "worker")
	if err != nil {
		return err
	}
	defer closeTel()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	d, err := db.Open(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		return err
	}
	defer d.Close()
	jc, _, err := newJobs(cfg, d, tel, true) // deps.River is set; workers carry it
	if err != nil {
		return err
	}
	if err := jobs.Start(ctx, jc); err != nil {
		return err
	}
	slog.Info("workers started")
	<-ctx.Done()
	slog.Info("stopping workers")
	// Soft stop first (30s), with a StopAndCancel watchdog at 35s. Docker's
	// stop_grace_period (45s in compose.yaml) bounds the process itself.
	return jobs.StopGracefully(context.Background(), jc)
}

func serve(withWorkers bool) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	tel, closeTel, err := newTelemetry(cfg, "api")
	if err != nil {
		return err
	}
	defer closeTel()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	d, err := db.Open(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	if err != nil {
		return err
	}
	defer d.Close()

	hub := events.NewHub(d)
	hubCtx, cancelHub := context.WithCancel(ctx)
	hubDone := make(chan struct{})
	go func() {
		defer close(hubDone)
		if err := hub.Run(hubCtx); err != nil {
			slog.Error("event hub", "err", err)
		}
	}()
	defer func() { cancelHub(); <-hubDone }()

	jc, deps, err := newJobs(cfg, d, tel, withWorkers)
	if err != nil {
		return err
	}

	e := apphttp.NewServer(apphttp.Deps{
		Config:    cfg,
		Health:    d.Ping,
		Telemetry: tel,
		Hub:       hub,
		DB:        d,
		Store:     deps.Store,
		Importer:  deps, // mounts the tus handler (Store and River are set)
	})
	if withWorkers {
		if err := jobs.Start(ctx, jc); err != nil {
			return err
		}
		defer func() {
			if err := jobs.StopGracefully(context.Background(), jc); err != nil {
				slog.Error("stop workers", "err", err)
			}
		}()
	}

	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: e, ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.HTTPAddr, "version", cfg.Version, "build", version)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	slog.Info("shutting down")
	shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Stop the hub first: it closes subscriber channels so open SSE streams end
	// and Shutdown does not wait out the full timeout.
	cancelHub()
	return srv.Shutdown(shutCtx)
}
