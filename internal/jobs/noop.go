package jobs

import (
	"context"

	"github.com/riverqueue/river"
)

// NoopArgs is a placeholder job kind. River refuses to start with an empty
// Workers bundle, so the binary registers this until real job kinds exist.
// It is never enqueued.
type NoopArgs struct{}

func (NoopArgs) Kind() string { return "gyver_noop" }

type noopWorker struct{ river.WorkerDefaults[NoopArgs] }

func (noopWorker) Work(context.Context, *river.Job[NoopArgs]) error { return nil }

// AddNoopWorker registers the placeholder worker on ws.
func AddNoopWorker(ws *river.Workers) { river.AddWorker(ws, noopWorker{}) }
