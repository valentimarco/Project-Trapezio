// The import pipeline's REST surface, part 4: the saved sheet layouts. A
// mapping is what a confirm remembered for one header signature; the profile
// stage reuses it without an LLM call. Listing lets the user see (and pruning
// one lets them drop) what the pipeline has memorised.
package handlers

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/pocketbase/dbx"

	"gyver/internal/apperr"
	"gyver/internal/repository"
)

// mappingOut is one row of GET /import-mappings. The plan jsonb is left out of
// the list: the headers, usage counters and dates are what the screen needs,
// and the plan belongs to the import that shows its own preview.
type mappingOut struct {
	ID         uuid.UUID  `db:"id" json:"id"`
	Headers    []string   `db:"headers" json:"headers"`
	TimesUsed  int        `db:"times_used" json:"times_used"`
	LastUsedAt *time.Time `db:"last_used_at" json:"last_used_at"`
	CreatedAt  time.Time  `db:"created_at" json:"created_at"`
}

// listMappings answers GET /import-mappings, paginated, newest-used first
// (the mappings about to be reused are the ones worth seeing).
func (h importHandlers) listMappings(c *echo.Context) error {
	page, err := parsePage(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()

	out := repository.List[mappingOut]{Items: []mappingOut{}}
	if err := h.db.X.NewQuery(`SELECT count(*) FROM import_mappings`).
		WithContext(ctx).Row(&out.Total); err != nil {
		return err
	}
	if err := h.db.X.NewQuery(`SELECT id, headers, times_used, last_used_at, created_at
		FROM import_mappings
		ORDER BY last_used_at DESC NULLS LAST, created_at DESC
		LIMIT {:limit} OFFSET {:offset}`).
		Bind(dbx.Params{"limit": page.Limit, "offset": page.Offset}).
		WithContext(ctx).All(&out.Items); err != nil {
		return err
	}
	if out.Items == nil {
		out.Items = []mappingOut{}
	}
	return c.JSON(http.StatusOK, out)
}

// deleteMapping answers DELETE /import-mappings/:id: the mapping is forgotten
// (the next import of the same layout calls the LLM again). Sheets that used
// it keep their copy through import_sheets.mapping_id — the FK's ON DELETE SET
// NULL clears the reference.
func (h importHandlers) deleteMapping(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	res, err := h.db.X.NewQuery(`DELETE FROM import_mappings WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Execute()
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return apperr.NotFound("mapping not found")
	}
	return c.NoContent(http.StatusNoContent)
}
