// The import pipeline's REST surface, part 2: review step 1. GET /plan shows
// each sheet's proposal with a live preview computed from the stored samples,
// PUT /plan saves the user's edits (only in awaiting_review), and POST
// /confirm validates the whole plan, upserts the remembered mapping, moves
// the import to splitting and enqueues the split job — all in one
// transaction.
package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/pocketbase/dbx"

	"gyver/internal/apperr"
	"gyver/internal/db"
	"gyver/internal/http/validate"
	"gyver/internal/pipeline"
	"gyver/internal/pipeline/plan"
	"gyver/internal/telemetry"
)

// sheetSamples is the jsonb stored on import_sheets.samples (profile's
// samplesPayload): the head rows and the sampled whole rows.
type sheetSamples struct {
	Head [][]string `json:"head"`
	Rows []struct {
		RowNumber int      `json:"row_number"`
		Values    []string `json:"values"`
	} `json:"rows"`
}

// sheetStats is the jsonb stored on import_sheets.column_stats: the true
// non-empty count per column and the pruned (empty) columns' names.
type sheetStats struct {
	Fill   []int    `json:"fill"`
	Pruned []string `json:"pruned"`
}

// planSheetRow is one import_sheets row as loaded for the plan endpoints.
type planSheetRow struct {
	ID              uuid.UUID              `db:"id"`
	SheetIndex      int                    `db:"sheet_index"`
	SheetName       string                 `db:"sheet_name"`
	Role            string                 `db:"role"`
	ContinuationOf  *uuid.UUID             `db:"continuation_of"`
	HeaderRow       *int                   `db:"header_row"`
	HeaderSignature []byte                 `db:"header_signature"`
	MappingID       *uuid.UUID             `db:"mapping_id"`
	Plan            db.JSONB[plan.Sheet]   `db:"plan"`
	PlanOriginal    db.JSONB[plan.Sheet]   `db:"plan_original"`
	PlanSource      string                 `db:"plan_source"`
	Samples         db.JSONB[sheetSamples] `db:"samples"`
	ColumnStats     db.JSONB[sheetStats]   `db:"column_stats"`
	TotalRows       int64                  `db:"total_rows"`
}

// planSheetOut is one sheet of GET /imports/:id/plan.
type planSheetOut struct {
	ID             uuid.UUID         `json:"id"`
	SheetIndex     int               `json:"sheet_index"`
	Name           string            `json:"name"`
	Role           string            `json:"role"`
	ContinuationOf *uuid.UUID        `json:"continuation_of,omitempty"`
	HeaderRow      *int              `json:"header_row"`
	MappingID      *uuid.UUID        `json:"mapping_id"`
	Plan           plan.Sheet        `json:"plan"`
	PlanOriginal   plan.Sheet        `json:"plan_original"`
	PlanSource     string            `json:"plan_source"`
	Samples        *sheetSamples     `json:"samples"`
	ColumnStats    *sheetStats       `json:"column_stats"`
	TotalRows      int64             `json:"total_rows"`
	Preview        []plan.PreviewRow `json:"preview"`
}

const planSheetCols = `id, sheet_index, sheet_name, role::text AS role, continuation_of, header_row,
	header_signature, mapping_id, plan, plan_original, plan_source, samples, column_stats, total_rows`

// loadSheets reads an import's sheets in canonical order (file order). The
// builder argument lets confirm read them inside its transaction.
func loadSheets(ctx context.Context, b dbx.Builder, id uuid.UUID) ([]planSheetRow, error) {
	var sheets []planSheetRow
	err := b.NewQuery(`SELECT ` + planSheetCols + ` FROM import_sheets
		WHERE import_job_id = {:id}::uuid ORDER BY sheet_index`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).All(&sheets)
	return sheets, err
}

// sheetOut turns one stored sheet row into its API shape: the plan, the
// samples, the column stats (with the hidden pruned columns), the provenance
// and the live preview over the head rows plus the sampled rows.
func sheetOut(s planSheetRow) planSheetOut {
	p := s.Plan.V
	// The preview runs the plan's parsers over the stored samples: the
	// head rows first, then the sampled whole rows, so the user sees
	// parse errors from the middle and end of the file too.
	rows := make([][]string, 0, len(s.Samples.V.Head)+len(s.Samples.V.Rows))
	rows = append(rows, s.Samples.V.Head...)
	for _, r := range s.Samples.V.Rows {
		rows = append(rows, r.Values)
	}
	return planSheetOut{
		ID:             s.ID,
		SheetIndex:     s.SheetIndex,
		Name:           s.SheetName,
		Role:           s.Role,
		ContinuationOf: s.ContinuationOf,
		HeaderRow:      s.HeaderRow,
		MappingID:      s.MappingID,
		Plan:           p,
		PlanOriginal:   s.PlanOriginal.V,
		PlanSource:     s.PlanSource,
		Samples:        &s.Samples.V,
		ColumnStats:    &s.ColumnStats.V,
		TotalRows:      s.TotalRows,
		Preview:        plan.Preview(p, rows),
	}
}

// getPlan answers GET /imports/:id/plan: the import's sheets, paginated
// (limit/offset like every list), each with the plan, samples, column stats,
// provenance and preview. total counts the whole set, not the page.
func (h importHandlers) getPlan(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	page, err := parsePage(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	if err := h.importExists(ctx, id); err != nil {
		return err
	}
	var sheets []planSheetRow
	if err := h.db.X.NewQuery(`SELECT ` + planSheetCols + ` FROM import_sheets
		WHERE import_job_id = {:id}::uuid ORDER BY sheet_index
		LIMIT {:limit} OFFSET {:offset}`).
		Bind(dbx.Params{"id": id, "limit": page.Limit, "offset": page.Offset}).
		WithContext(ctx).All(&sheets); err != nil {
		return err
	}
	var total int
	if err := h.db.X.NewQuery(`SELECT count(*) FROM import_sheets WHERE import_job_id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&total); err != nil {
		return err
	}
	out := make([]planSheetOut, 0, len(sheets))
	for _, s := range sheets {
		out = append(out, sheetOut(s))
	}
	return c.JSON(http.StatusOK, map[string]any{"sheets": out, "total": total})
}

// getPlanSheet answers GET /imports/:id/plan/sheets/:sheetId: one sheet's
// full review payload (same shape as one item of the plan list), so the
// review screen can load one sheet at a time.
func (h importHandlers) getPlanSheet(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	sheetID, err := uuid.Parse(c.Param("sheetId"))
	if err != nil {
		return apperr.NotFound("sheet not found")
	}
	ctx := c.Request().Context()
	if err := h.importExists(ctx, id); err != nil {
		return err
	}
	var s planSheetRow
	err = h.db.X.NewQuery(`SELECT ` + planSheetCols + ` FROM import_sheets
		WHERE import_job_id = {:id}::uuid AND id = {:sheet}::uuid`).
		Bind(dbx.Params{"id": id, "sheet": sheetID}).WithContext(ctx).One(&s)
	if err != nil {
		return notFoundOrErr(err, "sheet")
	}
	return c.JSON(http.StatusOK, sheetOut(s))
}

// importExists maps a missing import to a 404.
func (h importHandlers) importExists(ctx context.Context, id uuid.UUID) error {
	var one int
	err := h.db.X.NewQuery(`SELECT 1 FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&one)
	return notFoundOrErr(err, "import")
}

// putPlanSheet is one sheet edit of PUT /imports/:id/plan.
type putPlanSheet struct {
	SheetID uuid.UUID  `json:"sheet_id" validate:"required"`
	Plan    plan.Sheet `json:"plan"`
}

type putPlanIn struct {
	Sheets []putPlanSheet `json:"sheets" validate:"required,min=1,dive"`
}

// wrongState builds the 409 the review endpoints return outside their state,
// with the current status in the details.
func wrongState(current pipeline.Status) error {
	return &apperr.Error{
		Status:  http.StatusConflict,
		Code:    "wrong_state",
		Message: "this action is only allowed while the review step waits",
		Details: map[string]any{"status": string(current)},
	}
}

// putPlan answers PUT /imports/:id/plan: it saves the edited plans on the
// named sheets, cleaning each through plan.Validate (whose warnings come
// back) and syncing the sheet's role and header row columns. Only in
// awaiting_review.
func (h importHandlers) putPlan(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	var in putPlanIn
	if err := validate.Bind(c, &in); err != nil {
		return err
	}
	if err := validate.Struct(&in); err != nil {
		return err
	}
	ctx := c.Request().Context()

	// The sheet's column count comes from the stored fill stats: Validate
	// needs it to drop out-of-range columns with a warning.
	var stats []struct {
		ID    uuid.UUID            `db:"id"`
		Stats db.JSONB[sheetStats] `db:"column_stats"`
	}
	if err := h.db.X.NewQuery(`SELECT id, column_stats FROM import_sheets WHERE import_job_id = {:job}::uuid`).
		Bind(dbx.Params{"job": id}).WithContext(ctx).All(&stats); err != nil {
		return err
	}
	columnCount := make(map[uuid.UUID]int, len(stats))
	for _, s := range stats {
		columnCount[s.ID] = len(s.Stats.V.Fill)
	}

	type edit struct {
		row     putPlanSheet
		cleaned plan.Sheet
	}
	edits := make([]edit, 0, len(in.Sheets))
	var warnings []string
	for _, s := range in.Sheets {
		count, ok := columnCount[s.SheetID]
		if !ok {
			return apperr.NotFound("sheet not found")
		}
		if !containsSheetRole(s.Plan.Role) {
			return apperr.Validation([]validate.FieldError{{
				Field: "sheets.plan.role", Rule: "oneof",
				Message: "must be one of: records, continuation, skip",
			}})
		}
		if s.Plan.HeaderRow < 0 {
			return apperr.Validation([]validate.FieldError{{
				Field: "sheets.plan.header_row", Rule: "min",
				Message: "must be a positive row number",
			}})
		}
		p := s.Plan
		for _, w := range plan.Validate(&p, count) {
			warnings = append(warnings, "sheet "+planLabel(s.Plan.Name, s.Plan.Role)+": "+w)
		}
		edits = append(edits, edit{row: s, cleaned: p})
	}

	var warningsOut = warnings
	err = h.db.WithTx(ctx, func(tx *db.Tx) error {
		// The row lock serializes this edit against confirm: whichever
		// transaction wins, the other sees the moved-on status (confirm's
		// CAS fails here, this check fails after a confirm).
		var current string
		if err := tx.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid FOR UPDATE`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&current); err != nil {
			return err
		}
		if current != string(pipeline.StatusAwaitingReview) {
			return wrongState(pipeline.Status(current))
		}
		for _, e := range edits {
			var headerRow any
			if e.cleaned.HeaderRow > 0 {
				headerRow = e.cleaned.HeaderRow
			}
			res, err := tx.X.NewQuery(`UPDATE import_sheets SET
					plan = {:plan}::jsonb, role = {:role}::sheet_role, header_row = {:header_row}
				WHERE id = {:sheet}::uuid AND import_job_id = {:job}::uuid`).
				Bind(dbx.Params{
					"plan":       db.JSONB[plan.Sheet]{V: e.cleaned},
					"role":       string(e.cleaned.Role),
					"header_row": headerRow,
					"sheet":      e.row.SheetID,
					"job":        id,
				}).WithContext(ctx).Execute()
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err == nil && n == 0 {
				return apperr.NotFound("sheet not found")
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if warningsOut == nil {
		warningsOut = []string{}
	}
	return c.JSON(http.StatusOK, map[string]any{"warnings": warningsOut})
}

// containsSheetRole reports whether r is a sheet_role value.
func containsSheetRole(r plan.SheetRole) bool {
	for _, v := range plan.AllRoles() {
		if v == r {
			return true
		}
	}
	return false
}

// planLabel names a sheet in warnings: its name, or "unnamed <role> sheet".
func planLabel(name string, role plan.SheetRole) string {
	if name != "" {
		return name
	}
	return "unnamed " + string(role) + " sheet"
}

// confirmJob is the import_jobs tail the confirm handler needs.
type confirmJob struct {
	Status     string  `db:"status"`
	DistinctP  *string `db:"posthog_distinct_id"`
	SessionP   *string `db:"posthog_session_id"`
	DistinctID string  `db:"-"`
	SessionID  string  `db:"-"`
}

// confirm answers POST /imports/:id/confirm. A fatal finding of
// plan.ConfirmCheck refuses with 422 and the list; otherwise one transaction
// — which takes the import's row lock, so a racing plan edit or a second
// confirm serializes against it — upserts the remembered mappings (column
// plan only), moves awaiting_review→splitting by CAS, and enqueues the split
// job. The telemetry capture reports columns_changed against plan_original.
func (h importHandlers) confirm(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()

	var j confirmJob
	if err := h.db.X.NewQuery(`SELECT status::text AS status, posthog_distinct_id, posthog_session_id
		FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).One(&j); err != nil {
		return notFoundOrErr(err, "import")
	}
	if j.DistinctP != nil {
		j.DistinctID = *j.DistinctP
	}
	if j.SessionP != nil {
		j.SessionID = *j.SessionP
	}

	// Fast path: already moved on (or gone) — no transaction needed.
	if j.Status != string(pipeline.StatusAwaitingReview) {
		return wrongState(pipeline.Status(j.Status))
	}

	changed := 0
	err = h.db.WithTx(ctx, func(tx *db.Tx) error {
		// The row lock serializes this confirm against plan edits (whose
		// transaction FOR UPDATEs the same row) and against a second
		// confirm: whoever wins, the loser sees the moved-on status.
		var current string
		if err := tx.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid FOR UPDATE`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&current); err != nil {
			return err
		}
		if current != string(pipeline.StatusAwaitingReview) {
			return wrongState(pipeline.Status(current))
		}
		sheets, err := loadSheets(ctx, tx.X, id)
		if err != nil {
			return err
		}
		plans := make([]plan.Sheet, 0, len(sheets))
		for _, s := range sheets {
			plans = append(plans, s.Plan.V)
		}
		if fatal, _ := plan.ConfirmCheck(plans); len(fatal) > 0 {
			return apperr.Validation(fatal)
		}
		for _, s := range sheets {
			changed += columnsChanged(s.PlanOriginal.V, s.Plan.V)
			// Skip sheets remember nothing: their plan is not a layout the
			// next file with the same header should inherit. Neither is a plan
			// that maps nothing (a failed LLM call's fallback): remembered, it
			// would stand in for the LLM on every later file with that header.
			if s.Role == string(plan.RoleSkip) || s.HeaderSignature == nil || plan.MapsNothing(s.Plan.V) {
				continue
			}
			if _, err := upsertMapping(ctx, tx, s); err != nil {
				return err
			}
		}
		if err := pipeline.Transition(ctx, tx, id,
			[]pipeline.Status{pipeline.StatusAwaitingReview}, pipeline.StatusSplitting); err != nil {
			return err
		}
		return h.split(ctx, tx, id)
	})
	var wrong pipeline.ErrWrongState
	switch {
	case errors.As(err, &wrong):
		return wrongState(wrong.Current)
	case errors.Is(err, sql.ErrNoRows):
		return apperr.NotFound("import not found")
	case errors.Is(err, pipeline.ErrStageJobDuplicate):
		return stageConflict("split")
	case err != nil:
		return err
	}

	if h.tel != nil {
		telCtx := ctx
		if j.DistinctID != "" {
			telCtx = telemetry.WithImport(ctx, j.DistinctID, j.SessionID)
		}
		h.tel.Capture(telCtx, "import_plan_confirmed", map[string]any{
			"import_job_id":   id.String(),
			"columns_changed": changed,
		})
	}
	return c.JSON(http.StatusAccepted, map[string]any{"id": id, "status": string(pipeline.StatusSplitting)})
}

// upsertMapping remembers one sheet's column plan by header signature: on
// match the user's edited plan replaces the stored one and the usage counters
// move; on miss a new mapping starts at zero uses (the profile stage bumps
// them when it reuses the mapping). It returns the mapping's id, which the
// confirm transaction then writes back onto the sheet (import_sheets.mapping_id
// — a newly created mapping was previously only linked through the signature).
func upsertMapping(ctx context.Context, tx *db.Tx, s planSheetRow) (uuid.UUID, error) {
	var mappingID uuid.UUID
	err := tx.X.NewQuery(`INSERT INTO import_mappings (header_signature, headers, plan)
		VALUES ({:sig}, {:headers}, {:plan}::jsonb)
		ON CONFLICT (header_signature) DO UPDATE
			SET plan = EXCLUDED.plan,
				times_used = import_mappings.times_used + 1,
				last_used_at = now()
		RETURNING id`).
		Bind(dbx.Params{
			"sig":     s.HeaderSignature,
			"headers": sheetHeaders(s),
			"plan":    db.JSONB[plan.Sheet]{V: plan.ColumnPlanOnly(s.Plan.V)},
		}).WithContext(ctx).Row(&mappingID)
	if err != nil {
		return uuid.Nil, err
	}
	if _, err := tx.X.NewQuery(`UPDATE import_sheets SET mapping_id = {:m}::uuid
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"m": mappingID, "id": s.ID}).WithContext(ctx).Execute(); err != nil {
		return uuid.Nil, err
	}
	return mappingID, nil
}

// sheetHeaders extracts the header row's values from the stored samples: the
// head rows include the header itself (header_row is 1-based over them).
func sheetHeaders(s planSheetRow) []string {
	if s.HeaderRow != nil && *s.HeaderRow > 0 && int(*s.HeaderRow) <= len(s.Samples.V.Head) {
		return s.Samples.V.Head[*s.HeaderRow-1]
	}
	return []string{}
}

// columnsChanged counts the columns whose target, parser or options differ
// between the proposal and the confirmed plan; a column added or removed
// counts too. nil and empty parser options compare equal: asKey funnels the
// empty map to nil, so both sides marshal to "null" and canonicalEqual (a
// canonical-JSON compare: encoding/json sorts map keys recursively, so the
// encoding is deterministic) sees them equal, like the old reflect.DeepEqual.
func columnsChanged(original, confirmed plan.Sheet) int {
	type key struct {
		Target plan.Target
		Parser plan.Parser
		Opts   map[string]any
	}
	asKey := func(c plan.Column) key {
		opts := c.ParserOptions
		if len(opts) == 0 {
			opts = nil
		}
		return key{c.Target, c.Parser, opts}
	}
	orig := make(map[int]key, len(original.Columns))
	for _, c := range original.Columns {
		orig[c.Index] = asKey(c)
	}
	seen := make(map[int]bool, len(confirmed.Columns))
	changed := 0
	for _, c := range confirmed.Columns {
		seen[c.Index] = true
		o, ok := orig[c.Index]
		if !ok {
			changed++
			continue
		}
		n := asKey(c)
		if o.Target != n.Target || o.Parser != n.Parser || !canonicalEqual(o.Opts, n.Opts) {
			changed++
		}
	}
	for _, c := range original.Columns {
		if !seen[c.Index] {
			changed++
		}
	}
	return changed
}
