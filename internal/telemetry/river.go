package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/posthog/posthog-go/v2"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

type errorHandler struct{ c *Client }

// RiverErrorHandler captures failed and panicking jobs as $exception events.
func (c *Client) RiverErrorHandler() river.ErrorHandler { return errorHandler{c} }

func (h errorHandler) HandleError(ctx context.Context, job *rivertype.JobRow, err error) *river.ErrorHandlerResult {
	h.capture(ctx, job, "JobError", err.Error())
	return nil
}

func (h errorHandler) HandlePanic(ctx context.Context, job *rivertype.JobRow, v any, _ string) *river.ErrorHandlerResult {
	h.capture(ctx, job, "JobPanic", fmt.Sprint(v))
	return nil
}

func (h errorHandler) capture(ctx context.Context, job *rivertype.JobRow, title, desc string) {
	ex := posthog.NewDefaultException(time.Now(), h.c.distinctID(ctx), title, desc)
	p := posthog.NewProperties().Set("job_kind", job.Kind).Set("attempt", job.Attempt)
	var args struct {
		ImportJobID string `json:"import_job_id"`
	}
	if json.Unmarshal(job.EncodedArgs, &args) == nil && args.ImportJobID != "" {
		p.Set("import_job_id", args.ImportJobID)
	}
	ex.Properties = p
	_ = posthog.EnqueueWithContext(ctx, h.c.ph, ex)
}
