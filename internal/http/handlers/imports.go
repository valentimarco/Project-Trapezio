// The import pipeline's REST surface, part 1: the read endpoints every stage
// feeds — the list (with needs_action, upload_id and status filters) and the
// per-import detail with counters, error, report and timings. The review
// step 1 routes (plan, confirm) live in imports_plan.go.
package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"

	"gyver/internal/apperr"
	"gyver/internal/db"
	"gyver/internal/pipeline"
	"gyver/internal/repository"
	"gyver/internal/storage"
	"gyver/internal/telemetry"
)

// RegisterImports mounts /imports. The split and diff enqueues need the
// River client and the confirm capture the telemetry one; the server wiring
// only mounts these routes when the pipeline's River client exists. The
// store (optional) is what the delete endpoint uses for the chunk files.
func RegisterImports(e *echo.Echo, d *db.DB, rc *river.Client[*sql.Tx], tel *telemetry.Client, store storage.Storage) {
	h := importHandlers{
		db: d,
		split: func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
			return pipeline.EnqueueStage(ctx, rc, tx, pipeline.SplitArgs{ImportJobID: importJobID})
		},
		diff: func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
			return pipeline.EnqueueStage(ctx, rc, tx,
				pipeline.DiffArgs{ImportJobID: importJobID, Scope: "all"})
		},
		commitJob: func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
			return pipeline.EnqueueStage(ctx, rc, tx,
				pipeline.CommitArgs{ImportJobID: importJobID})
		},
		cancelJobs: func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
			return pipeline.CancelJobsWith(ctx, tx, rc, importJobID)
		},
		deleteFiles: func(ctx context.Context, importJobID uuid.UUID, storageKey string) error {
			if store != nil {
				if err := store.DeletePrefix(ctx, "imports/"+importJobID.String()+"/"); err != nil {
					return err
				}
			}
			// The tus upload file (storage_key is its path on disk) and its
			// .info sidecar; a duplicate import's file is already gone.
			for _, p := range []string{storageKey, storageKey + ".info"} {
				if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			return nil
		},
		tel: tel,
	}
	e.GET("/imports", h.listImports)
	e.GET("/imports/:id", h.getImport)
	e.GET("/imports/:id/plan", h.getPlan)
	e.GET("/imports/:id/plan/sheets/:sheetId", h.getPlanSheet)
	e.PUT("/imports/:id/plan", h.putPlan)
	e.POST("/imports/:id/confirm", h.confirm)
	e.GET("/imports/:id/matches", h.listMatches)
	e.PUT("/imports/:id/matches", h.putMatches)
	e.GET("/imports/:id/rows", h.listRows)
	e.PATCH("/imports/:id/sheets/:sheetId/rows/:row", h.patchRow)
	e.POST("/imports/:id/diff", h.startDiff)
	e.GET("/imports/:id/conflicts", h.listConflicts)
	e.PUT("/imports/:id/conflicts", h.putConflicts)
	e.POST("/imports/:id/reopen-matches", h.reopenMatches)
	e.POST("/imports/:id/commit", h.commit)
	e.POST("/imports/:id/cancel", h.cancelImport)
	e.DELETE("/imports/:id", h.deleteImport)
	e.GET("/import-mappings", h.listMappings)
	e.DELETE("/import-mappings/:id", h.deleteMapping)
}

// importHandlers serves /imports with the dependencies it needs.
type importHandlers struct {
	db    *db.DB
	split func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error
	diff  func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error
	// commitJob enqueues the commit stage's River job (pipeline.CommitArgs) in
	// the caller's transaction.
	commitJob func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error
	// cancelJobs cancels the import's outstanding River jobs in the caller's
	// transaction (pipeline.CancelJobsWith against the mounted client).
	cancelJobs func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error
	// deleteFiles removes the import's chunk files under storage and its tus
	// upload file (storage_key is the file's path) plus .info sidecar.
	deleteFiles func(ctx context.Context, importJobID uuid.UUID, storageKey string) error
	tel         *telemetry.Client
}

// importStatuses is every value of the import_status enum, for the ?status=
// filter's validation.
var importStatuses = []string{
	string(pipeline.StatusUploaded), string(pipeline.StatusProfiling),
	string(pipeline.StatusAwaitingReview), string(pipeline.StatusSplitting),
	string(pipeline.StatusProcessing), string(pipeline.StatusResolving),
	string(pipeline.StatusAwaitingMatches), string(pipeline.StatusDiffing),
	string(pipeline.StatusAwaitingCommit), string(pipeline.StatusCommitQueued),
	string(pipeline.StatusCommitting), string(pipeline.StatusCompleted),
	string(pipeline.StatusFailed), string(pipeline.StatusCancelled),
}

// importListItem is one row of GET /imports.
type importListItem struct {
	ID               uuid.UUID `db:"id" json:"id"`
	Status           string    `db:"status" json:"status"`
	FileName         string    `db:"file_name" json:"file_name"`
	FileExt          string    `db:"file_ext" json:"file_ext"`
	FileSize         int64     `db:"file_size" json:"file_size"`
	Error            *string   `db:"error" json:"error"`
	TotalRows        int64     `db:"total_rows" json:"total_rows"`
	ProcessedRows    int64     `db:"processed_rows" json:"processed_rows"`
	CommittedRecords int64     `db:"committed_records" json:"committed_records"`
	TotalRecords     *int64    `db:"total_records" json:"total_records"`
	CreatedAt        time.Time `db:"created_at" json:"created_at"`
	UpdatedAt        time.Time `db:"updated_at" json:"updated_at"`
}

// importDetail is GET /imports/:id: status, counters, error, report and the
// stage timings.
type importDetail struct {
	ID               uuid.UUID                `db:"id" json:"id"`
	UploadID         string                   `db:"upload_id" json:"upload_id"`
	FileName         string                   `db:"file_name" json:"file_name"`
	FileExt          string                   `db:"file_ext" json:"file_ext"`
	FileSize         int64                    `db:"file_size" json:"file_size"`
	Status           string                   `db:"status" json:"status"`
	DuplicateOf      *uuid.UUID               `db:"duplicate_of" json:"duplicate_of"`
	TotalRows        int64                    `db:"total_rows" json:"total_rows"`
	ProcessedRows    int64                    `db:"processed_rows" json:"processed_rows"`
	ValidRows        int64                    `db:"valid_rows" json:"valid_rows"`
	NeedsReviewRows  int64                    `db:"needs_review_rows" json:"needs_review_rows"`
	ErrorRows        int64                    `db:"error_rows" json:"error_rows"`
	SkippedRows      int64                    `db:"skipped_rows" json:"skipped_rows"`
	CommittedRecords int64                    `db:"committed_records" json:"committed_records"`
	TotalRecords     *int64                   `db:"total_records" json:"total_records"`
	DoneChunks       int                      `db:"done_chunks" json:"done_chunks"`
	TotalChunks      *int                     `db:"total_chunks" json:"total_chunks"`
	Error            *string                  `db:"error" json:"error"`
	Report           db.JSONB[map[string]any] `db:"report" json:"report"`
	StartedAt        *time.Time               `db:"started_at" json:"started_at"`
	FinishedAt       *time.Time               `db:"finished_at" json:"finished_at"`
	CreatedAt        time.Time                `db:"created_at" json:"created_at"`
	UpdatedAt        time.Time                `db:"updated_at" json:"updated_at"`
}

// listImports answers GET /imports with the needs_action, upload_id and
// status filters and the standard limit/offset pagination.
func (h importHandlers) listImports(c *echo.Context) error {
	page, err := parsePage(c)
	if err != nil {
		return err
	}
	where := "true"
	params := dbx.Params{}
	if s := c.QueryParam("needs_action"); s != "" {
		b, err := strconv.ParseBool(s)
		if err != nil {
			return apperr.BadRequest("needs_action must be a boolean")
		}
		if b {
			// Every state that waits on a person (design: "the user can
			// always find their work").
			where += ` AND status::text IN ('awaiting_review', 'awaiting_matches', 'awaiting_commit')`
		}
	}
	if s := c.QueryParam("upload_id"); s != "" {
		where += " AND upload_id = {:upload_id}"
		params["upload_id"] = s
	}
	if s := c.QueryParam("status"); s != "" {
		if !contains(importStatuses, s) {
			return apperr.BadRequest("unknown status " + strconv.Quote(s))
		}
		where += " AND status::text = {:status}"
		params["status"] = s
	}

	out := repository.List[importListItem]{Items: []importListItem{}}
	if err := h.db.X.NewQuery("SELECT count(*) FROM import_jobs WHERE " + where).
		Bind(params).WithContext(c.Request().Context()).Row(&out.Total); err != nil {
		return err
	}
	bound := dbx.Params{"limit": page.Limit, "offset": page.Offset}
	for k, v := range params {
		bound[k] = v
	}
	err = h.db.X.NewQuery(`SELECT id, status::text AS status, file_name, file_ext, file_size, error,
			total_rows, processed_rows, committed_records, total_records, created_at, updated_at
		FROM import_jobs WHERE ` + where + `
		ORDER BY id LIMIT {:limit} OFFSET {:offset}`).
		Bind(bound).WithContext(c.Request().Context()).All(&out.Items)
	if err != nil {
		return err
	}
	if out.Items == nil {
		out.Items = []importListItem{}
	}
	return c.JSON(http.StatusOK, out)
}

// getImport answers GET /imports/:id.
func (h importHandlers) getImport(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	var j importDetail
	err = h.db.X.NewQuery(`SELECT id, upload_id, file_name, file_ext, file_size, status::text AS status,
			duplicate_of, total_rows, processed_rows, valid_rows, needs_review_rows, error_rows, skipped_rows,
			committed_records, total_records, done_chunks, total_chunks, error, report,
			started_at, finished_at, created_at, updated_at
		FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(c.Request().Context()).One(&j)
	if err != nil {
		return notFoundOrErr(err, "import")
	}
	return c.JSON(http.StatusOK, j)
}

// contains reports whether the string list holds s.
func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// stageConflict renders pipeline.ErrStageJobDuplicate as a 409: the state gate
// let the action through, but a previous job of the stage is still live or
// completed — a double-click, a retried request, or a re-diff/re-commit after
// an earlier completed job. Answering 202 here would strand the import.
func stageConflict(stage string) error {
	return apperr.Conflict("stage_job_duplicate",
		"a "+stage+" is already queued or completed for this import")
}

// notFoundOrErr maps sql.ErrNoRows to a 404 naming the kind of record, and
// passes anything else through (the error handler renders it).
func notFoundOrErr(err error, kind string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.NotFound(kind + " not found")
	}
	return err
}

// cancelFromStates is every import state the cancel transition accepts: every
// state but committing (design: a running commit batch is never interrupted —
// cancel is refused there; committing is left to the commit job itself).
func cancelFromStates() []pipeline.Status {
	all := []pipeline.Status{
		pipeline.StatusUploaded, pipeline.StatusProfiling, pipeline.StatusAwaitingReview,
		pipeline.StatusSplitting, pipeline.StatusProcessing, pipeline.StatusResolving,
		pipeline.StatusAwaitingMatches, pipeline.StatusDiffing, pipeline.StatusAwaitingCommit,
		pipeline.StatusCommitQueued, pipeline.StatusCommitting, pipeline.StatusCompleted,
		pipeline.StatusFailed, pipeline.StatusCancelled,
	}
	out := make([]pipeline.Status, 0, len(all)-1)
	for _, s := range all {
		if s != pipeline.StatusCommitting {
			out = append(out, s)
		}
	}
	return out
}

// cancelImportTail is the import header the cancel handler reads up front:
// the PostHog ids for the telemetry event (the 404 comes from here too).
type cancelImportTail struct {
	DistinctID string `db:"distinct"`
	SessionID  string `db:"session"`
}

// cancelImport answers POST /imports/:id/cancel: any state except
// committing. In one transaction the import becomes cancelled (CAS), its
// outstanding River jobs are cancelled, and the report records what the
// cancel abandoned: committed vs dropped records and, when C1 ran, the
// entities it created. No notification is sent (the design's list has none
// for cancel); the SSE/GET surface shows the new state.
func (h importHandlers) cancelImport(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	var tail cancelImportTail
	if err := h.db.X.NewQuery(`SELECT COALESCE(posthog_distinct_id, '') AS distinct,
			COALESCE(posthog_session_id, '') AS session
		FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).One(&tail); err != nil {
		return notFoundOrErr(err, "import")
	}

	var report map[string]any
	err = h.db.WithTx(ctx, func(tx *db.Tx) error {
		if err := pipeline.Transition(ctx, tx, id, cancelFromStates(), pipeline.StatusCancelled); err != nil {
			return err
		}
		var rerr error
		report, rerr = buildCancelReport(ctx, tx, id)
		if rerr != nil {
			return rerr
		}
		raw, rerr := json.Marshal(report)
		if rerr != nil {
			return rerr
		}
		// jsonb || merges the cancel report over whatever is there (a C3
		// report's own keys survive; the cancel's counts win).
		if _, rerr := tx.X.NewQuery(`UPDATE import_jobs
			SET report = report || {:r}::jsonb WHERE id = {:id}::uuid`).
			Bind(dbx.Params{"id": id, "r": string(raw)}).WithContext(ctx).Execute(); rerr != nil {
			return rerr
		}
		return h.cancelJobs(ctx, tx, id)
	})
	var wrong pipeline.ErrWrongState
	switch {
	case errors.As(err, &wrong):
		// The CAS only refuses committing.
		return &apperr.Error{
			Status:  http.StatusConflict,
			Code:    "wrong_state",
			Message: "a committing import cannot be cancelled: wait for the commit to finish or fail",
			Details: map[string]any{"status": string(wrong.Current)},
		}
	case errors.Is(err, sql.ErrNoRows):
		return apperr.NotFound("import not found")
	case err != nil:
		return err
	}

	if h.tel != nil {
		telCtx := ctx
		if tail.DistinctID != "" {
			telCtx = telemetry.WithImport(ctx, tail.DistinctID, tail.SessionID)
		}
		counts, _ := report["counts"].(map[string]any)
		h.tel.Capture(telCtx, "import_cancelled", map[string]any{
			"import_job_id": id.String(),
			"committed":     counts["committed_records"],
			"dropped":       counts["dropped_records"],
		})
	}
	return c.JSON(http.StatusOK, map[string]any{"id": id, "status": string(pipeline.StatusCancelled)})
}

// buildCancelReport counts what a cancel keeps and what it drops: committed
// vs dropped records (the rest of the total), and the created entities when
// the commit's C1 ran (a create match got its matched_id, or any match was
// applied) — those stay, like on the design's cancel rule.
// buildCancelReport builds the cancelled import's report jsonb. The report
// maps are open-keyed by design: counts gains blocked_records and the C3
// report's created_entities lists entities per type, so the cancel report
// reuses the commit report's shape instead of its own struct (both are
// jsonb blobs the UI renders generically).
func buildCancelReport(ctx context.Context, tx *db.Tx, id uuid.UUID) (map[string]any, error) {
	var total, committed int64
	err := tx.X.NewQuery(`SELECT COALESCE(total_records, 0), committed_records
		FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&total, &committed)
	if err != nil {
		return nil, fmt.Errorf("handlers: cancel report counters of %s: %w", id, err)
	}
	dropped := total - committed
	if dropped < 0 {
		dropped = 0
	}
	report := map[string]any{
		"counts": map[string]any{
			"total_records":     total,
			"committed_records": committed,
			"dropped_records":   dropped,
		},
	}

	var ran bool
	err = tx.X.NewQuery(`SELECT EXISTS (SELECT 1 FROM import_matches
			WHERE import_job_id = {:id}::uuid
			  AND (applied_at IS NOT NULL
			       OR (decision = 'create' AND matched_id IS NOT NULL)))`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&ran)
	if err != nil {
		return nil, fmt.Errorf("handlers: cancel report created check of %s: %w", id, err)
	}
	if !ran {
		return report, nil
	}

	// Same shape the commit's C3 report uses.
	var clientIDs, candidateIDs, amIDs []string
	err = tx.X.NewQuery(`SELECT
			COALESCE((SELECT array_agg(matched_id::text) FROM import_matches
				WHERE import_job_id = {:id}::uuid AND decision = 'create'
				  AND matched_id IS NOT NULL AND entity = 'client'), '{}'),
			COALESCE((SELECT array_agg(matched_id::text) FROM import_matches
				WHERE import_job_id = {:id}::uuid AND decision = 'create'
				  AND matched_id IS NOT NULL AND entity = 'candidate'), '{}'),
			COALESCE((SELECT array_agg(matched_id::text) FROM import_matches
				WHERE import_job_id = {:id}::uuid AND decision = 'create'
				  AND matched_id IS NOT NULL AND entity = 'account_manager'), '{}')`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&clientIDs, &candidateIDs, &amIDs)
	if err != nil {
		return nil, fmt.Errorf("handlers: cancel report created entities of %s: %w", id, err)
	}
	report["created_entities"] = map[string]any{
		"clients":          clientIDs,
		"candidates":       candidateIDs,
		"account_managers": amIDs,
	}
	return report, nil
}

// deleteImport answers DELETE /imports/:id, allowed for completed, failed and
// cancelled imports only (409 otherwise). The transaction deletes the
// import_jobs row — every import table cascades, invoices lose their
// import_job_id and other imports' duplicate_of is set to NULL — and the
// files (chunk files under storage, the tus upload file) go afterwards,
// best-effort.
func (h importHandlers) deleteImport(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	var key string
	err = h.db.WithTx(ctx, func(tx *db.Tx) error {
		var status string
		if err := tx.X.NewQuery(`SELECT status::text, storage_key FROM import_jobs WHERE id = {:id}::uuid`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&status, &key); err != nil {
			return err
		}
		if !contains([]string{string(pipeline.StatusCompleted), string(pipeline.StatusFailed),
			string(pipeline.StatusCancelled)}, status) {
			return &apperr.Error{
				Status:  http.StatusConflict,
				Code:    "wrong_state",
				Message: "only completed, failed or cancelled imports can be deleted",
				Details: map[string]any{"status": status},
			}
		}
		_, err := tx.X.NewQuery(`DELETE FROM import_jobs WHERE id = {:id}::uuid`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Execute()
		return err
	})
	var wrong pipeline.ErrWrongState
	switch {
	case errors.As(err, &wrong):
		return wrongState(wrong.Current)
	case errors.Is(err, sql.ErrNoRows):
		return apperr.NotFound("import not found")
	case err != nil:
		return err
	}

	if err := h.deleteFiles(ctx, id, key); err != nil {
		// The DB row is gone and cannot come back; leftover files only leak
		// disk space, so the delete still succeeds.
		slog.WarnContext(ctx, "handlers: delete import files", "import_job_id", id, "err", err)
	}
	return c.NoContent(http.StatusNoContent)
}
