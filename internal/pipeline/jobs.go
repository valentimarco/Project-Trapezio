// Package importer holds the import pipeline's job plumbing: the shared Deps
// bundle, the River job args of every stage (declared in the args subpackage
// and re-exported here), worker registration with the periodic jobs, and the
// cancellation of an import's outstanding jobs.
//
// The stage workers themselves live in their own subpackages (profile, split,
// chunk, ...) which import the args package, not this one — this package
// registers their workers without an import cycle.
package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverdatabasesql"
	"github.com/riverqueue/river/rivertype"

	"gyver/internal/billing"
	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/jobs"
	"gyver/internal/llm"
	"gyver/internal/storage"
	"gyver/internal/telemetry"
)

// Deps bundles everything an import worker needs. It is shared by pointer so
// main can fill River after the client is built from the same workers bundle
// the workers were registered on.
type Deps struct {
	DB          *db.DB
	Store       storage.Storage
	LLM         llm.Client
	Tel         *telemetry.Client
	River       *river.Client[*sql.Tx]
	Cfg         config.Config
	CfgPipeline Config
	Billing     BillingTrigger
}

// ErrStageJobDuplicate reports a stage job insert was skipped as a unique
// duplicate: a job of the same kind for the same import is already live, or a
// previous one completed and the state gate let the caller through anyway.
// Silently returning 202 here would strand the import (the transition already
// committed, but no new job will run), so every caller treats it as a
// conflict — HTTP handlers answer 409, stage transitions roll their
// transaction back so River retries the whole step.
var ErrStageJobDuplicate = errors.New("importer: stage job already queued or completed")

// EnqueueStage inserts one stage job in the caller's transaction. A
// UniqueSkippedAsDuplicate result is ErrStageJobDuplicate, never a silent
// skip: the stage transition and the job insert are one transaction, so a
// dropped insert would leave the import in a state nothing will advance.
func EnqueueStage(ctx context.Context, rc *river.Client[*sql.Tx], tx *db.Tx, args river.JobArgs) error {
	if rc == nil {
		return errors.New("importer: enqueue stage: River client not set")
	}
	res, err := rc.InsertTx(ctx, tx.SQL, args, nil)
	if err != nil {
		return fmt.Errorf("importer: enqueue %s job: %w", args.Kind(), err)
	}
	if res.UniqueSkippedAsDuplicate {
		return fmt.Errorf("importer: %w: %s job", ErrStageJobDuplicate, args.Kind())
	}
	return nil
}

// CancelImportJobs cancels every non-final River job whose args carry this
// import_job_id, in the caller's transaction. Running jobs are marked for
// cancellation; queued ones never run.
func (deps *Deps) CancelImportJobs(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
	return CancelJobsWith(ctx, tx, deps.River, importJobID)
}

// CancelJobsWith is CancelImportJobs against an explicit River client: the
// HTTP handlers hold the client directly, without a Deps.
func CancelJobsWith(ctx context.Context, tx *db.Tx, rc *river.Client[*sql.Tx], importJobID uuid.UUID) error {
	if rc == nil {
		return errors.New("importer: cancel jobs: River client not set")
	}
	var rows []struct {
		ID int64 `db:"id"`
	}
	if err := tx.X.NewQuery(`
		SELECT id FROM river_job
		WHERE args->>'import_job_id' = {:id} AND state NOT IN ('completed', 'cancelled', 'discarded')`).
		Bind(dbx.Params{"id": importJobID}).WithContext(ctx).All(&rows); err != nil {
		return fmt.Errorf("importer: list jobs of import %s: %w", importJobID, err)
	}
	for _, row := range rows {
		if _, err := rc.JobCancelTx(ctx, tx.SQL, row.ID); err != nil && !errors.Is(err, rivertype.ErrNotFound) {
			return fmt.Errorf("importer: cancel job %d of import %s: %w", row.ID, importJobID, err)
		}
	}
	return nil
}

// The per-worker job timeouts (river.WorkerDefaults.Timeout overrides the
// client's 1-minute default, which killed every job in flight). They sit below
// jobs.New's RescueStuckJobsAfter (River's 1h default, unchanged here): a
// worker stuck past the timeout is killed by the timeout first, and the
// rescuer only ever re-runs a job whose worker vanished without a timeout.

// profileWorker runs the ProfileArgs job: hashing, sheet detection and plan.
type profileWorker struct {
	river.WorkerDefaults[ProfileArgs]
	deps   *Deps
	jobRow *rivertype.JobRow
}

// Timeout caps one profile run at 90 minutes: a 1M-row sampling pass takes
// about a minute, and the LLM call has its own 120s timeout with retries —
// but a real-model run does one call per unknown sheet at the model's own
// pace, which is what w.deps.CfgPipeline.ProfileJobTimeout's comment sizes for. Sits below
// jobs.New's RescueStuckJobsAfter (2h).
func (w profileWorker) Timeout(*river.Job[ProfileArgs]) time.Duration {
	return w.deps.CfgPipeline.ProfileJobTimeout
}

func (w profileWorker) Work(ctx context.Context, job *river.Job[ProfileArgs]) error {
	w.jobRow = (*job).JobRow
	return RunProfile(ctx, w.profileDeps(), job.Args.ImportJobID)
}

// profileDeps narrows the shared Deps to what the profile stage needs. The
// split enqueue goes through a function so the profile package can put the
// transition, the sheet rows and the split job insert in one transaction
// without importing this package.
func (w profileWorker) profileDeps() ProfileDeps {
	d := w.deps
	return ProfileDeps{
		Pipeline:       d.CfgPipeline,
		DB:             d.DB,
		LLM:            d.LLM,
		Tel:            d.Tel,
		Cfg:            d.Cfg,
		IsFinalAttempt: jobs.IsFinalAttempt(w.jobRow),
		EnqueueSplit: func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
			return EnqueueStage(ctx, d.River, tx, SplitArgs{ImportJobID: importJobID})
		},
	}
}

// splitWorker runs the SplitArgs job: chunk files, chunk rows, one
// ProcessChunk job per chunk, processing.
type splitWorker struct {
	river.WorkerDefaults[SplitArgs]
	deps *Deps
}

// Timeout caps one split run at 30 minutes (a 1M-row file streams in minutes).
func (w splitWorker) Timeout(*river.Job[SplitArgs]) time.Duration {
	return w.deps.CfgPipeline.StageJobTimeout
}

func (w splitWorker) Work(ctx context.Context, job *river.Job[SplitArgs]) error {
	return RunSplit(ctx, w.splitDeps(job.Args, job), job.Args.ImportJobID)
}

func (w splitWorker) splitDeps(splitArgs SplitArgs, job *river.Job[SplitArgs]) SplitDeps {
	d := w.deps
	return SplitDeps{
		Pipeline:       d.CfgPipeline,
		DB:             d.DB,
		Store:          d.Store,
		Tel:            d.Tel,
		Cfg:            d.Cfg,
		IsFinalAttempt: jobs.IsFinalAttempt((*job).JobRow),
		CancelJobs:     cancelJobsFor(d, splitArgs.ImportJobID),
		EnqueueChunks: func(ctx context.Context, tx *db.Tx, chunks []ProcessChunkArgs) error {
			if d.River == nil {
				return errors.New("importer: enqueue chunks: River client not set")
			}
			// InsertManyTx, not EnqueueStage: chunk jobs are unique by the
			// chunk's natural key with completed INCLUDED, so a duplicate
			// result can only mean the same chunk is being enqueued twice in
			// this very transaction — which the caller's chunk list already
			// deduplicates. (Split re-enqueues a completed chunk only on a
			// full re-run, which the split job's own completing transaction
			// makes unreachable; see ProcessChunkArgs.)
			params := make([]river.InsertManyParams, len(chunks))
			for i, c := range chunks {
				params[i] = river.InsertManyParams{Args: c}
			}
			_, err := d.River.InsertManyTx(ctx, tx.SQL, params)
			return err
		},
		EnqueueResolve: enqueueResolve(d),
		Complete: func(ctx context.Context, tx *db.Tx) error {
			_, err := river.JobCompleteTx[*riverdatabasesql.Driver](ctx, tx.SQL, job)
			return err
		},
	}
}

// chunkWorker runs one ProcessChunkArgs job.
type chunkWorker struct {
	river.WorkerDefaults[ProcessChunkArgs]
	deps *Deps
}

// Timeout caps one chunk at 5 minutes: a 5,000-row chunk parses and stages in
// seconds; the limit bounds a pathological chunk (a wide file, a slow store).
func (w chunkWorker) Timeout(*river.Job[ProcessChunkArgs]) time.Duration {
	return w.deps.CfgPipeline.ChunkJobTimeout
}

func (w chunkWorker) Work(ctx context.Context, job *river.Job[ProcessChunkArgs]) error {
	return RunChunk(ctx, w.chunkDeps(job.Args, job), job.Args, job.Attempt)
}

func (w chunkWorker) chunkDeps(jobArgs ProcessChunkArgs, job *river.Job[ProcessChunkArgs]) ChunkDeps {
	d := w.deps
	return ChunkDeps{
		Pipeline:       d.CfgPipeline,
		DB:             d.DB,
		Store:          d.Store,
		Tel:            d.Tel,
		Cfg:            d.Cfg,
		IsFinalAttempt: jobs.IsFinalAttempt((*job).JobRow),
		CancelJobs:     cancelJobsFor(d, jobArgs.ImportJobID),
		EnqueueResolve: enqueueResolve(d),
		Complete: func(ctx context.Context, tx *db.Tx) error {
			_, err := river.JobCompleteTx[*riverdatabasesql.Driver](ctx, tx.SQL, job)
			return err
		},
	}
}

// resolveWorker runs the ResolveArgs job: match the staged rows against the
// business tables.
type resolveWorker struct {
	river.WorkerDefaults[ResolveArgs]
	deps *Deps
}

// Timeout caps one resolve run at 30 minutes (the trigram suggestions are the
// long pole; TestResolve_SuggestionsSingleStatement pins 2,000 keys at ~5s).
func (w resolveWorker) Timeout(*river.Job[ResolveArgs]) time.Duration {
	return w.deps.CfgPipeline.StageJobTimeout
}

func (w resolveWorker) Work(ctx context.Context, job *river.Job[ResolveArgs]) error {
	return RunResolve(ctx, w.resolveDeps(job), job.Args.ImportJobID)
}

func (w resolveWorker) resolveDeps(job *river.Job[ResolveArgs]) ResolveDeps {
	d := w.deps
	return ResolveDeps{
		Pipeline:       d.CfgPipeline,
		DB:             d.DB,
		Tel:            d.Tel,
		IsFinalAttempt: jobs.IsFinalAttempt((*job).JobRow),
		CancelJobs:     cancelJobsFor(d, job.Args.ImportJobID),
		Complete: func(ctx context.Context, tx *db.Tx) error {
			_, err := river.JobCompleteTx[*riverdatabasesql.Driver](ctx, tx.SQL, job)
			return err
		},
	}
}

// diffWorker runs the DiffArgs job: build the records, find the conflicts
// with the database and inside the file, and check the post-commit result.
type diffWorker struct {
	river.WorkerDefaults[DiffArgs]
	deps *Deps
}

// Timeout caps one diff run at 30 minutes (one big transaction; a stale
// re-diff is a fraction of a full one).
func (w diffWorker) Timeout(*river.Job[DiffArgs]) time.Duration {
	return w.deps.CfgPipeline.StageJobTimeout
}

func (w diffWorker) Work(ctx context.Context, job *river.Job[DiffArgs]) error {
	return RunDiff(ctx, w.diffDeps(job), job.Args)
}

func (w diffWorker) diffDeps(job *river.Job[DiffArgs]) DiffDeps {
	d := w.deps
	return DiffDeps{
		Pipeline:       d.CfgPipeline,
		DB:             d.DB,
		Tel:            d.Tel,
		IsFinalAttempt: jobs.IsFinalAttempt((*job).JobRow),
		CancelJobs:     cancelJobsFor(d, job.Args.ImportJobID),
		Complete: func(ctx context.Context, tx *db.Tx) error {
			_, err := river.JobCompleteTx[*riverdatabasesql.Driver](ctx, tx.SQL, job)
			return err
		},
	}
}

// commitWorker runs the CommitArgs job: the batched commit. It is the
// pipeline's only writer of the business tables.
type commitWorker struct {
	river.WorkerDefaults[CommitArgs]
	deps *Deps
}

// Timeout caps one commit run at 30 minutes (a 1M-record commit is ~1,000
// short batch transactions; River retries, and a rescued run resumes from
// committed_at).
func (w commitWorker) Timeout(*river.Job[CommitArgs]) time.Duration {
	return w.deps.CfgPipeline.StageJobTimeout
}

func (w commitWorker) Work(ctx context.Context, job *river.Job[CommitArgs]) error {
	return RunCommit(ctx, w.commitDeps(job), job.Args)
}

func (w commitWorker) commitDeps(job *river.Job[CommitArgs]) CommitDeps {
	d := w.deps
	return CommitDeps{
		Pipeline:  d.CfgPipeline,
		DB:        d.DB,
		Tel:       d.Tel,
		Billing:   d.Billing,
		BatchSize: d.Cfg.CommitBatch,
		EnqueueDiff: func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID, scope string) error {
			return EnqueueStage(ctx, d.River, tx, DiffArgs{ImportJobID: importJobID, Scope: scope})
		},
		CancelJobs:     cancelJobsFor(d, job.Args.ImportJobID),
		IsFinalAttempt: jobs.IsFinalAttempt((*job).JobRow),
		Complete: func(ctx context.Context, tx *db.Tx) error {
			_, err := river.JobCompleteTx[*riverdatabasesql.Driver](ctx, tx.SQL, job)
			return err
		},
	}
}

// cancelJobsFor narrows Deps.CancelImportJobs to the CancelJobs shape:
// the import id is already known to the stage.
func cancelJobsFor(d *Deps, importJobID uuid.UUID) CancelJobs {
	return func(ctx context.Context, tx *db.Tx) error {
		return d.CancelImportJobs(ctx, tx, importJobID)
	}
}

// enqueueResolve is the resolve enqueue shared by the split (empty-import
// shortcut) and chunk (last chunk) stages. ResolveArgs is unique by args, a
// second guard against a double handoff.
func enqueueResolve(d *Deps) func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
	return func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
		return EnqueueStage(ctx, d.River, tx, ResolveArgs{ImportJobID: importJobID})
	}
}

// Register adds every implemented worker to ws and returns the periodic
// jobs: the watchdog, the daily retention and the hourly tus cleanup.
func Register(ws *river.Workers, deps *Deps) []*river.PeriodicJob {
	river.AddWorker(ws, profileWorker{deps: deps})
	river.AddWorker(ws, splitWorker{deps: deps})
	river.AddWorker(ws, chunkWorker{deps: deps})
	river.AddWorker(ws, resolveWorker{deps: deps})
	river.AddWorker(ws, diffWorker{deps: deps})
	river.AddWorker(ws, commitWorker{deps: deps})
	river.AddWorker(ws, watchdogWorker{deps: deps})
	river.AddWorker(ws, retentionWorker{deps: deps})
	river.AddWorker(ws, tusCleanupWorker{deps: deps})
	billing.Register(ws, deps.DB)
	// TODO(schedule): daily cron for the billing run's schedule trigger.
	return []*river.PeriodicJob{
		river.NewPeriodicJob(
			river.PeriodicInterval(WatchdogInterval),
			func() (river.JobArgs, *river.InsertOpts) { return WatchdogArgs{}, nil },
			&river.PeriodicJobOpts{ID: "watchdog", RunOnStart: true},
		),
		river.NewPeriodicJob(
			river.PeriodicInterval(RetentionInterval),
			func() (river.JobArgs, *river.InsertOpts) { return RetentionArgs{}, nil },
			&river.PeriodicJobOpts{ID: "retention", RunOnStart: true},
		),
		river.NewPeriodicJob(
			river.PeriodicInterval(TusCleanupInterval),
			func() (river.JobArgs, *river.InsertOpts) { return TusCleanupArgs{}, nil },
			&river.PeriodicJobOpts{ID: "tus_cleanup", RunOnStart: true},
		),
	}
}
