// Package args holds the River job args of every import pipeline stage.
//
// They live in their own leaf package so the stage workers (profile, split,
// ...) can enqueue the next stage's jobs without importing the importer
// package — the importer package registers their workers and would otherwise
// form an import cycle with them. The importer package re-exports every type
// under its own name.
package pipeline

import (
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gyver/internal/jobs"
)

// stageUniqueStates is the UniqueOpts state set of every stage job: the live
// states only — available, pending, running, retryable, scheduled — WITHOUT
// completed. River's default (rivertype.UniqueOptsByStateDefault) includes
// completed, which would silently drop a stage's second enqueue forever after
// its first job completed (the completed row keeps blocking until the job
// cleaner removes it): a diff is legitimately enqueued again after a stale
// re-diff, and a commit again after a completed or returned commit, so a
// completed stage job must never be a uniqueness blocker. cancelled and
// discarded are excluded too, so a cancelled or retried-out job never blocks a
// new enqueue either. A LIVE duplicate still collapses: every state a job
// passes through while it may still run is in the set (River requires
// available, pending, running and scheduled).
//
// ProcessChunkArgs keeps River's default instead: chunk jobs are enqueued once
// per chunk (the split job inserts them in its own completing transaction, and
// uniqueness makes a racing handoff collapse), a chunk's job never runs again
// after it completed, and a re-run split (a full restart) would want the
// completed jobs cleared anyway — the default's completed blocker matches the
// chunk's natural key semantics ("one job per chunk, ever").
var stageUniqueStates = []rivertype.JobState{
	rivertype.JobStateAvailable,
	rivertype.JobStatePending,
	rivertype.JobStateRunning,
	rivertype.JobStateRetryable,
	rivertype.JobStateScheduled,
}

// stageUniqueOpts is the UniqueOpts every stage job's InsertOpts carries.
func stageUniqueOpts() river.UniqueOpts {
	return river.UniqueOpts{ByArgs: true, ByState: stageUniqueStates}
}

// ProfileArgs kicks off a new import: hashing, sheet detection, plan.
type ProfileArgs struct {
	ImportJobID uuid.UUID `json:"import_job_id" river:"unique"`
}

func (ProfileArgs) Kind() string { return "profile" }

func (ProfileArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       jobs.QueueDefault,
		MaxAttempts: jobs.DefaultMaxAttempts,
		UniqueOpts:  stageUniqueOpts(),
	}
}

// SplitArgs chunks the file once the plan is confirmed.
type SplitArgs struct {
	ImportJobID uuid.UUID `json:"import_job_id" river:"unique"`
}

func (SplitArgs) Kind() string { return "split" }

func (SplitArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       jobs.QueueDefault,
		MaxAttempts: jobs.DefaultMaxAttempts,
		UniqueOpts:  stageUniqueOpts(),
	}
}

// ProcessChunkArgs applies the plan to one chunk and stages its rows.
// Uniqueness is the chunk's natural key, so a re-run split cannot enqueue a
// second job for the same chunk.
//
// Unlike the stage jobs above, the uniqueness keeps River's default state set
// (completed included): a chunk's job is enqueued once — the split job inserts
// it in the same transaction that completes the split — and a completed chunk
// job never needs to run again. See stageUniqueStates in this package for the
// full reasoning.
type ProcessChunkArgs struct {
	ImportJobID uuid.UUID `json:"import_job_id" river:"unique"`
	SheetIndex  int       `json:"sheet_index" river:"unique"`
	ChunkIndex  int       `json:"chunk_index" river:"unique"`
	ChunkID     uuid.UUID `json:"chunk_id"`
}

func (ProcessChunkArgs) Kind() string { return "process_chunk" }

func (ProcessChunkArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       jobs.QueueChunks,
		MaxAttempts: jobs.DefaultMaxAttempts,
		UniqueOpts:  river.UniqueOpts{ByArgs: true},
	}
}

// ResolveArgs matches the staged records against the business tables.
type ResolveArgs struct {
	ImportJobID uuid.UUID `json:"import_job_id" river:"unique"`
}

func (ResolveArgs) Kind() string { return "resolve" }

func (ResolveArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       jobs.QueueDefault,
		MaxAttempts: jobs.DefaultMaxAttempts,
		UniqueOpts:  stageUniqueOpts(),
	}
}

// DiffArgs builds the user-facing diff of what the commit would write.
// Scope is "all" for the first run or "stale" to refresh changed records;
// uniqueness stays per import, so a stale re-diff cannot double a running
// full diff.
type DiffArgs struct {
	ImportJobID uuid.UUID `json:"import_job_id" river:"unique"`
	Scope       string    `json:"scope"`
}

func (DiffArgs) Kind() string { return "diff" }

func (DiffArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       jobs.QueueDefault,
		MaxAttempts: jobs.DefaultMaxAttempts,
		UniqueOpts:  stageUniqueOpts(),
	}
}

// CommitArgs writes the diff to the business tables.
type CommitArgs struct {
	ImportJobID uuid.UUID `json:"import_job_id" river:"unique"`
}

func (CommitArgs) Kind() string { return "commit" }

func (CommitArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       jobs.QueueDefault,
		MaxAttempts: jobs.DefaultMaxAttempts,
		UniqueOpts:  stageUniqueOpts(),
	}
}

// WatchdogArgs is the periodic job that catches stuck imports.
type WatchdogArgs struct{}

func (WatchdogArgs) Kind() string { return "watchdog" }

func (WatchdogArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: jobs.DefaultMaxAttempts}
}

// RetentionArgs periodically deletes the staged rows and chunk files of
// imports finished more than 30 days ago.
type RetentionArgs struct{}

func (RetentionArgs) Kind() string { return "retention" }

func (RetentionArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: jobs.DefaultMaxAttempts}
}

// TusCleanupArgs periodically removes abandoned partial tus uploads.
type TusCleanupArgs struct{}

func (TusCleanupArgs) Kind() string { return "tus_cleanup" }

func (TusCleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: jobs.DefaultMaxAttempts}
}
