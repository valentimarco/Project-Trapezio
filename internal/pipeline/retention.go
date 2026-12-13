package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"

	"gyver/internal/db"
)

// RetentionInterval is how often the retention job runs (daily).
const RetentionInterval = 24 * time.Hour

// retentionAge is how long after finishing an import keeps its staged rows
// and chunk files (design: 30 days, my call).
const retentionAge = 30 * 24 * time.Hour

// retentionRule is the set of imports whose staged data is due for deletion:
// terminal imports (completed, failed, cancelled) that finished more than 30
// days ago. The rule is shared by the id list and the delete, so both see the
// same rows.
const retentionRule = `
	SELECT id FROM import_jobs
	WHERE status::text IN ('completed', 'failed', 'cancelled')
	  AND finished_at IS NOT NULL
	  AND finished_at < now() - {:age}::interval`

type retentionWorker struct {
	river.WorkerDefaults[RetentionArgs]
	deps *Deps
}

func (w retentionWorker) Work(ctx context.Context, _ *river.Job[RetentionArgs]) error {
	return w.deps.retentionRun(ctx)
}

// retentionRun drops the staged rows and chunk files of imports that finished
// more than 30 days ago, keeping the import_jobs row and its report. It
// deletes the chunk rows (whose cascade takes the staged rows: staged_rows
// references import_chunks ON DELETE CASCADE) and the chunk files; the
// business tables are never touched.
func (deps *Deps) retentionRun(ctx context.Context) error {
	var doomed []struct {
		ID uuid.UUID `db:"id"`
	}
	err := deps.DB.X.NewQuery(retentionRule).
		Bind(dbx.Params{"age": fmt.Sprintf("%d days", int(retentionAge.Hours()/24))}).
		WithContext(ctx).All(&doomed)
	if err != nil {
		return fmt.Errorf("importer: retention: list imports: %w", err)
	}
	if len(doomed) == 0 {
		return nil
	}

	// One statement deletes every due import's chunk rows; the cascade
	// removes their staged rows with them.
	err = deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		_, err := tx.X.NewQuery(`DELETE FROM import_chunks WHERE import_job_id IN (` + retentionRule + `)`).
			Bind(dbx.Params{"age": fmt.Sprintf("%d days", int(retentionAge.Hours()/24))}).
			WithContext(ctx).Execute()
		return err
	})
	if err != nil {
		return fmt.Errorf("importer: retention: delete chunks: %w", err)
	}

	for _, r := range doomed {
		if err := deps.Store.DeletePrefix(ctx, "imports/"+r.ID.String()+"/chunks/"); err != nil {
			return fmt.Errorf("importer: retention: delete chunk files of %s: %w", r.ID, err)
		}
	}
	slog.InfoContext(ctx, "importer: retention: dropped staged rows and chunk files",
		"imports", len(doomed))
	return nil
}
