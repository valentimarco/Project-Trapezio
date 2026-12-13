// The import pipeline's REST surface, part 4: review step 2, the row
// endpoints. GET /rows lists the staged rows with their issues, PATCH
// /sheets/:sheetId/rows/:row re-validates one row with the chunk stage's own
// code (pipeline.Reprocess), moves the status counters, and — when a client,
// candidate or account manager name changes — recomputes the row's key:
// it adjusts row_count on the old and new match, creates a missing match
// with a focused trigram lookup, and deletes a match left at zero rows that
// has no matched_id (resetting its merged matches to pending first).
package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/pocketbase/dbx"
	"github.com/shopspring/decimal"

	"gyver/internal/apperr"
	"gyver/internal/db"
	"gyver/internal/http/validate"
	"gyver/internal/pipeline"
	"gyver/internal/pipeline/parse"
	"gyver/internal/pipeline/plan"
	"gyver/internal/repository"
)

// stagedRowStatuses is every value of the staged_row_status enum, for the
// ?status= filter's validation. skipped is a review-time status (set by the
// PATCH below); the others are what the chunk stage computes.
var stagedRowStatuses = []string{
	pipeline.StatusValid, pipeline.StatusNeedsReview, pipeline.StatusError, "skipped",
}

// rowOut is one row of GET /imports/:id/rows. data, extra and issues pass
// through verbatim (json.RawMessage), never as a wrapper object.
type rowOut struct {
	ImportSheetID     uuid.UUID       `db:"import_sheet_id" json:"import_sheet_id"`
	SheetIndex        int             `db:"sheet_index" json:"sheet_index"`
	SheetName         string          `db:"sheet_name" json:"sheet_name"`
	RowNumber         int             `db:"row_number" json:"row_number"`
	Status            string          `db:"status" json:"status"`
	Data              json.RawMessage `db:"data" json:"data"`
	Extra             json.RawMessage `db:"extra" json:"extra"`
	Issues            json.RawMessage `db:"issues" json:"issues"`
	PlacementReady    bool            `db:"placement_ready" json:"placement_ready"`
	SubscriptionReady bool            `db:"subscription_ready" json:"subscription_ready"`
}

const rowOutCols = `r.import_sheet_id, s.sheet_index, s.sheet_name, r.row_number,
	r.status::text AS status, r.data, r.extra, r.issues,
	r.placement_ready, r.subscription_ready`

// listRows answers GET /imports/:id/rows?status=, paginated, ordered by
// sheet_index then row_number.
func (h importHandlers) listRows(c *echo.Context) error {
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

	where := "r.import_job_id = {:id}::uuid"
	params := dbx.Params{"id": id}
	if s := c.QueryParam("status"); s != "" {
		if !contains(stagedRowStatuses, s) {
			return apperr.BadRequest("unknown status " + strconv.Quote(s))
		}
		where += " AND r.status::text = {:status}"
		params["status"] = s
	}

	out := repository.List[rowOut]{Items: []rowOut{}}
	if err := h.db.X.NewQuery(`SELECT count(*) FROM staged_rows r WHERE ` + where).
		Bind(params).WithContext(ctx).Row(&out.Total); err != nil {
		return err
	}
	bound := dbx.Params{"limit": page.Limit, "offset": page.Offset}
	for k, v := range params {
		bound[k] = v
	}
	err = h.db.X.NewQuery(`SELECT ` + rowOutCols + `
		FROM staged_rows r JOIN import_sheets s ON s.id = r.import_sheet_id
		WHERE ` + where + `
		ORDER BY s.sheet_index, r.row_number LIMIT {:limit} OFFSET {:offset}`).
		Bind(bound).WithContext(ctx).All(&out.Items)
	if err != nil {
		return err
	}
	if out.Items == nil {
		out.Items = []rowOut{}
	}
	return c.JSON(http.StatusOK, out)
}

// patchRowIn is the body of PATCH /imports/:id/sheets/:sheetId/rows/:row:
// raw values keyed by plan target (or extra header), and the skip flag.
type patchRowIn struct {
	Values map[string]string `json:"values"`
	Skip   bool              `json:"skip"`
}

// sheetPlanRow is the sheet's effective plan: a continuation sheet shares
// its parent's columns and defaults.
type sheetPlanRow struct {
	Role       string               `db:"role"`
	Plan       db.JSONB[plan.Sheet] `db:"plan"`
	ParentID   *uuid.UUID           `db:"parent_id"`
	ParentPlan db.JSONB[plan.Sheet] `db:"parent_plan"`
}

func (s sheetPlanRow) effective() plan.Sheet {
	if s.Role == string(plan.RoleContinuation) && s.ParentID != nil {
		return s.ParentPlan.V
	}
	return s.Plan.V
}

// stagedRowDB is one staged_rows row as the PATCH loads it. Data, Extra and
// Issues are schema-flexible by design (keys are the LLM-driven plan targets
// plus the file's extra headers; issues vary per parser) — the staged jsonb
// shape is the pipeline's contract, a struct would defeat the mapping.
type stagedRowDB struct {
	ImportSheetID uuid.UUID                  `db:"import_sheet_id"`
	RowNumber     int                        `db:"row_number"`
	Status        string                     `db:"status"`
	Data          db.JSONB[map[string]any]   `db:"data"`
	Extra         db.JSONB[map[string]any]   `db:"extra"`
	Issues        db.JSONB[[]map[string]any] `db:"issues"`
}

// patchRow answers PATCH /imports/:id/sheets/:sheetId/rows/:row, only in
// awaiting_matches. It re-runs the chunk stage's parse → defaults → validate
// code over the patched row (pipeline.Reprocess), writes the recomputed
// data/extra/issues/status/readiness/hash back, and moves the import's
// counters from the old status to the new one in the same transaction. When
// the patch changes an identity name, the row's match is recomputed. The job
// stays in awaiting_matches.
func (h importHandlers) patchRow(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	sheetID, err := uuid.Parse(c.Param("sheetId"))
	if err != nil {
		return apperr.NotFound("sheet not found")
	}
	rowNumber, err := strconv.Atoi(c.Param("row"))
	if err != nil || rowNumber < 1 {
		return apperr.BadRequest("row must be a positive row number")
	}
	var in patchRowIn
	if err := validate.Bind(c, &in); err != nil {
		return err
	}
	// A body with neither values nor skip has nothing to do; refusing it
	// beats answering a silent 200 that changed nothing.
	if len(in.Values) == 0 && !in.Skip {
		return apperr.Validation([]validate.FieldError{{
			Field: "values", Rule: "required_without",
			Message: "nothing to do: provide values or skip",
		}})
	}
	ctx := c.Request().Context()

	var out rowOut
	err = h.db.WithTx(ctx, func(tx *db.Tx) error {
		// Lock-first: the row lock serializes against the diff start and a
		// concurrent PUT /matches; the loser sees the moved-on status.
		var current string
		if err := tx.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid FOR UPDATE`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&current); err != nil {
			return err
		}
		if current != string(pipeline.StatusAwaitingMatches) {
			return wrongState(pipeline.Status(current))
		}

		// The trigram threshold of every similarity in this transaction:
		// the design's 0.3, like resolve.
		if _, err := tx.SQL.ExecContext(ctx, `SET LOCAL pg_trgm.similarity_threshold = '0.3'`); err != nil {
			return err
		}

		var row stagedRowDB
		err := tx.X.NewQuery(`SELECT import_sheet_id, row_number, status::text AS status, data, extra, issues
			FROM staged_rows
			WHERE import_job_id = {:job}::uuid AND import_sheet_id = {:sheet}::uuid AND row_number = {:row}`).
			Bind(dbx.Params{"job": id, "sheet": sheetID, "row": rowNumber}).
			WithContext(ctx).One(&row)
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.NotFound("row not found")
		}
		if err != nil {
			return err
		}

		var sp sheetPlanRow
		if err := tx.X.NewQuery(`SELECT s.role::text AS role, s.plan, p.id AS parent_id, p.plan AS parent_plan
			FROM import_sheets s LEFT JOIN import_sheets p ON p.id = s.continuation_of
			WHERE s.id = {:id}::uuid`).
			Bind(dbx.Params{"id": sheetID}).WithContext(ctx).One(&sp); err != nil {
			return err
		}

		oldStatus := row.Status
		newStatus := oldStatus
		newData := row.Data.V
		switch {
		case in.Skip && len(in.Values) == 0:
			// Marking a row skipped keeps everything as it is — data, extra,
			// issues, readiness, hash — only the status moves.
			newStatus = "skipped"
			if _, err := tx.X.NewQuery(`UPDATE staged_rows SET status = 'skipped'
				WHERE import_sheet_id = {:sheet}::uuid AND row_number = {:row}`).
				Bind(dbx.Params{"sheet": sheetID, "row": rowNumber}).
				WithContext(ctx).Execute(); err != nil {
				return err
			}
			if err := moveRowCounter(ctx, tx, id, oldStatus, newStatus); err != nil {
				return err
			}
			if err := recomputeRowMatches(ctx, tx, id, oldStatus, row.Data.V, newStatus, newData); err != nil {
				return err
			}
		case len(in.Values) > 0:
			rp := pipeline.Reprocess(sp.effective(), row.Data.V, row.Extra.V,
				replayParserIssues(row.Issues.V, sp.effective(), in.Values))
			newData = rp.Data
			newStatus = rp.Status
			if in.Skip {
				// A skipped row with values keeps whatever issues the
				// reprocess found: it is just out of the pipeline.
				newStatus = "skipped"
			}
			issues := make([]map[string]any, 0, len(rp.Issues))
			for _, i := range rp.Issues {
				issues = append(issues, map[string]any{
					"field": i.Field, "code": i.Code, "message": i.Message, "raw": i.Raw,
				})
			}
			if _, err := tx.X.NewQuery(`UPDATE staged_rows SET
					status = {:status}::staged_row_status, data = {:data}::jsonb,
					extra = {:extra}::jsonb, issues = {:issues}::jsonb,
					placement_ready = {:pr}, subscription_ready = {:sr}, row_hash = {:hash}
				WHERE import_sheet_id = {:sheet}::uuid AND row_number = {:row}`).
				Bind(dbx.Params{
					"status": newStatus,
					"data":   newData,
					"extra":  rp.Extra,
					"issues": issues,
					"pr":     rp.PlacementReady,
					"sr":     rp.SubscriptionReady,
					"hash":   rp.Hash,
					"sheet":  sheetID,
					"row":    rowNumber,
				}).WithContext(ctx).Execute(); err != nil {
				return err
			}
			if oldStatus != newStatus {
				if err := moveRowCounter(ctx, tx, id, oldStatus, newStatus); err != nil {
					return err
				}
			}
			if err := recomputeRowMatches(ctx, tx, id, oldStatus, row.Data.V, newStatus, newData); err != nil {
				return err
			}
		}

		return tx.X.NewQuery(`SELECT ` + rowOutCols + `
			FROM staged_rows r JOIN import_sheets s ON s.id = r.import_sheet_id
			WHERE r.import_sheet_id = {:sheet}::uuid AND r.row_number = {:row}`).
			Bind(dbx.Params{"sheet": sheetID, "row": rowNumber}).WithContext(ctx).One(&out)
	})
	var wrong pipeline.ErrWrongState
	switch {
	case errors.As(err, &wrong):
		return wrongState(wrong.Current)
	case errors.Is(err, sql.ErrNoRows):
		return apperr.NotFound("row not found")
	case err != nil:
		return err
	}
	return c.JSON(http.StatusOK, out)
}

// moveRowCounter moves one row's counter contribution from the old status
// bucket to the new one on import_jobs.
func moveRowCounter(ctx context.Context, tx *db.Tx, job uuid.UUID, oldStatus, newStatus string) error {
	_, err := tx.X.NewQuery(`UPDATE import_jobs SET
		valid_rows = valid_rows + {:vin} - {:vout},
		needs_review_rows = needs_review_rows + {:rin} - {:rout},
		error_rows = error_rows + {:ein} - {:eout},
		skipped_rows = skipped_rows + {:sin} - {:sout}
		WHERE id = {:job}::uuid`).
		Bind(dbx.Params{
			"vin":  boolInt(newStatus == pipeline.StatusValid),
			"vout": boolInt(oldStatus == pipeline.StatusValid),
			"rin":  boolInt(newStatus == pipeline.StatusNeedsReview),
			"rout": boolInt(oldStatus == pipeline.StatusNeedsReview),
			"ein":  boolInt(newStatus == pipeline.StatusError),
			"eout": boolInt(oldStatus == pipeline.StatusError),
			"sin":  boolInt(newStatus == "skipped"),
			"sout": boolInt(oldStatus == "skipped"),
			"job":  job,
		}).WithContext(ctx).Execute()
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// replayParserIssues re-feeds the raw cells behind the row's stored parser
// issues (unparseable / name_ambiguous / out_of_range on targets the patch
// does not touch). Their raw is only recorded on the issue — the target has
// no value in data — so re-running them through the same parser reproduces
// the issue instead of silently dropping it (the stored fee check, dates and
// names the user did not fix keep meaning what they meant). Sheet-default
// issues are left out: applyDefaults re-runs them. The parser issues always
// come with a nil value, so a replayed cell never overwrites a stored value.
func replayParserIssues(stored []map[string]any, p plan.Sheet, patches map[string]string) map[string]string {
	out := make(map[string]string, len(patches))
	for k, v := range patches {
		out[k] = v
	}
	mapped := map[plan.Target]bool{}
	for _, c := range p.Columns {
		mapped[c.Target] = true
	}
	for _, i := range stored {
		code, _ := i["code"].(string)
		switch code {
		case parse.IssueUnparseable, parse.IssueNameAmbiguous, parse.IssueOutOfRange:
		default:
			continue
		}
		field, _ := i["field"].(string)
		if _, patched := patches[field]; patched {
			continue // the patch replaces that cell
		}
		if !mapped[plan.Target(field)] {
			continue // the issue came from a sheet default; defaults re-run
		}
		if _, exists := out[field]; !exists {
			raw, _ := i["raw"].(string)
			out[field] = raw
		}
	}
	return out
}

// keySpell is one row's contribution to an entity's match: the entity, the
// spelling the file shows, and — for candidates, whose key is a person's
// two names — the name halves. `row` is the data of the row whose patch
// touched the key (the data after the patch for new keys, before for old
// ones): it stands in for resolve's modal values when a match is created or
// a candidate's birth date rule is applied. A row only contributes while
// its status is valid or needs_review, exactly like resolve's spell sets.
type keySpell struct {
	entity   string
	spelling string
	first    string
	last     string
	row      map[string]any
}

// contributingStatus reports whether a row status contributes to matches:
// valid and needs_review do; error and skipped rows contribute nothing.
func contributingStatus(s string) bool {
	return s == pipeline.StatusValid || s == pipeline.StatusNeedsReview
}

// rowKeys extracts the keys a staged row contributes, given its data and
// status.
func rowKeys(data map[string]any, status string) []keySpell {
	if !contributingStatus(status) {
		return nil
	}
	str := func(key string) string {
		s, _ := data[key].(string)
		return s
	}
	var out []keySpell
	if v := str("client.name"); v != "" {
		out = append(out, keySpell{entity: "client", spelling: v, row: data})
	}
	first, last := str("candidate.first_name"), str("candidate.last_name")
	if first != "" && last != "" {
		out = append(out, keySpell{entity: "candidate", spelling: first + " " + last, first: first, last: last, row: data})
	}
	if v := str("account_manager.name"); v != "" {
		out = append(out, keySpell{entity: "account_manager", spelling: v, row: data})
	}
	return out
}

// recomputeRowMatches reconciles the import_matches rows after a row patch:
// for every identity whose contribution changed (a name moved, or the row
// moved between the contributing statuses and error/skipped), the affected
// key's match is recomputed from the staged rows. One statement per
// affected key.
func recomputeRowMatches(ctx context.Context, tx *db.Tx, job uuid.UUID, oldStatus string, oldData map[string]any, newStatus string, newData map[string]any) error {
	oldByName := map[string]keySpell{}
	for _, k := range rowKeys(oldData, oldStatus) {
		oldByName[k.entity] = k
	}
	newByName := map[string]keySpell{}
	for _, k := range rowKeys(newData, newStatus) {
		newByName[k.entity] = k
	}

	var touched []keySpell
	seen := map[string]bool{}
	add := func(k keySpell) {
		id := k.entity + "\x00" + k.spelling
		if !seen[id] {
			seen[id] = true
			touched = append(touched, k)
		}
	}
	for _, entity := range []string{"client", "candidate", "account_manager"} {
		o, okO := oldByName[entity]
		n, okN := newByName[entity]
		switch {
		case !okO && !okN:
			// no contribution before or after
		case okO != okN || o.spelling != n.spelling:
			// The row moved keys (or moved in or out of contributing): both
			// keys' matches must be recomputed.
			if okO {
				add(o)
			}
			if okN {
				add(n)
			}
		}
		// Same key, still contributing (or still not): the count is
		// unchanged, nothing to do.
	}

	for _, k := range touched {
		if err := recomputeOneMatch(ctx, tx, job, k); err != nil {
			return err
		}
	}
	return nil
}

// entityKeySQL holds the per-entity SQL the key recompute needs: how the
// key is normalized from this handler's parameters, how the staged rows'
// data spells the key (the name itself, or the two name halves joined, as
// resolve builds it), which data columns must be non-empty for a row to
// contribute (resolve's spell-set conditions).
var entityKeySQL = map[string]struct{ normParam, normData, spell, nonEmpty string }{
	"client": {
		normParam: `norm_company({:spelling})`,
		normData:  `norm_company(r.data->>'client.name')`,
		spell:     `r.data->>'client.name'`,
		nonEmpty:  `coalesce(r.data->>'client.name', '') <> ''`,
	},
	"candidate": {
		normParam: `norm_person({:first}, {:last})`,
		normData:  `norm_person(r.data->>'candidate.first_name', r.data->>'candidate.last_name')`,
		spell:     `(r.data->>'candidate.first_name') || ' ' || (r.data->>'candidate.last_name')`,
		nonEmpty:  `coalesce(r.data->>'candidate.first_name', '') <> '' AND coalesce(r.data->>'candidate.last_name', '') <> ''`,
	},
	"account_manager": {
		normParam: `norm_am({:spelling})`,
		normData:  `norm_am(r.data->>'account_manager.name')`,
		spell:     `r.data->>'account_manager.name'`,
		nonEmpty:  `coalesce(r.data->>'account_manager.name', '') <> ''`,
	},
}

// keyAgg is the recomputed aggregate of one key over the import's ready
// staged rows.
type keyAgg struct {
	N        int      `db:"n"`
	Variants []string `db:"variants"`
	Display  string   `db:"display"`
}

// recomputeOneMatch recomputes the aggregates of one key from the import's
// staged rows — row_count, variants and the modal source_display, the same
// spell/counts/modal logic as resolve's per-entity inserts restricted to
// the key. A match for a key that contributes again is created with the
// trigram suggestion lookup; a match left at zero rows is deleted unless it
// carries a matched_id (a link, or an entity this import created), in which
// case it just drops to zero rows.
func recomputeOneMatch(ctx context.Context, tx *db.Tx, job uuid.UUID, k keySpell) error {
	kq := entityKeySQL[k.entity]

	// The spell set of this key among the ready rows: the row count, the
	// distinct spellings and the modal display (ties: lexicographically
	// smallest, like resolve).
	var a keyAgg
	err := tx.X.NewQuery(`
		WITH spell AS (
			SELECT ` + kq.spell + ` AS spelling
			FROM staged_rows r
			WHERE r.import_job_id = {:job}::uuid
			  AND r.status IN ('valid', 'needs_review')
			  AND ` + kq.nonEmpty + `
			  AND ` + kq.normData + ` = ` + kq.normParam + `
		)
		SELECT count(*)::int AS n,
			coalesce(array_agg(DISTINCT spelling ORDER BY spelling), '{}') AS variants,
			coalesce((SELECT spelling FROM spell GROUP BY spelling
				ORDER BY count(*) DESC, spelling LIMIT 1), {:display}) AS display
		FROM spell`).
		Bind(keyParams(k, dbx.Params{"job": job, "display": k.spelling})).
		WithContext(ctx).One(&a)
	if err != nil {
		return err
	}

	var m struct {
		ID        uuid.UUID  `db:"id"`
		MatchedID *uuid.UUID `db:"matched_id"`
	}
	err = tx.X.NewQuery(`SELECT id, matched_id FROM import_matches
		WHERE import_job_id = {:job}::uuid AND entity = {:entity}::match_entity
		  AND source_key = ` + kq.normParam).
		Bind(keyParams(k, dbx.Params{"job": job, "entity": k.entity})).
		WithContext(ctx).One(&m)
	hasMatch := true
	if errors.Is(err, sql.ErrNoRows) {
		hasMatch = false
	} else if err != nil {
		return err
	}

	switch {
	case a.N == 0 && !hasMatch:
		return nil // nothing contributes and nothing to update
	case a.N == 0 && m.MatchedID != nil:
		// A match with matched_id is never deleted; it drops to zero rows.
		_, err := tx.X.NewQuery(`UPDATE import_matches
			SET row_count = 0, variants = '{}' WHERE id = {:id}::uuid`).
			Bind(dbx.Params{"id": m.ID}).WithContext(ctx).Execute()
		return err
	case a.N == 0:
		// Before deleting: matches merged into it go back to pending, so
		// nothing silently follows a deleted decision.
		if _, err := tx.X.NewQuery(`UPDATE import_matches
			SET decision = 'pending', merged_into = NULL
			WHERE merged_into = {:id}::uuid`).
			Bind(dbx.Params{"id": m.ID}).WithContext(ctx).Execute(); err != nil {
			return err
		}
		_, err := tx.X.NewQuery(`DELETE FROM import_matches WHERE id = {:id}::uuid`).
			Bind(dbx.Params{"id": m.ID}).WithContext(ctx).Execute()
		return err
	case !hasMatch:
		return createMatchForKey(ctx, tx, job, k, a)
	default:
		_, err := tx.X.NewQuery(`UPDATE import_matches
			SET row_count = {:n}, variants = {:variants}, source_display = {:display}
			WHERE id = {:id}::uuid`).
			Bind(dbx.Params{"n": a.N, "variants": a.Variants, "display": a.Display, "id": m.ID}).
			WithContext(ctx).Execute()
		return err
	}
}

// keyParams binds the parameters a key's SQL needs: the name halves for
// candidates, the spelling for the other entities, plus the caller's own.
func keyParams(k keySpell, extra dbx.Params) dbx.Params {
	params := dbx.Params{
		"spelling": k.spelling,
		"first":    k.first,
		"last":     k.last,
	}
	for name, v := range extra {
		params[name] = v
	}
	return params
}

// createMatchForKey inserts an import_matches row for a key no match holds
// yet — a row fix moved rows onto it — and pre-selects its decision the
// resolve way: an exact normalized name pre-selects link (candidates only
// when the birth dates are equal or both missing), no suggestion at all
// pre-selects create, everything else stays pending. The suggestion lookup
// is ONE statement: database hits and in-file hits ranked together, top 5
// by score. The patched row's own values stand in for resolve's modal
// values when pre-filling a create match's attributes.
func createMatchForKey(ctx context.Context, tx *db.Tx, job uuid.UUID, k keySpell, a keyAgg) error {
	kq := entityKeySQL[k.entity]

	// Per entity: the business table, its display-name and normalized-key
	// expressions, and the birth date the candidate rule checks.
	sel := map[string]struct{ from, name, key, birth string }{
		"client": {"clients c", "c.name", "norm_company(c.name)", "NULL::text"},
		"candidate": {"candidates c", "c.first_name || ' ' || c.last_name",
			"c.name_key", "c.birth_date::text"},
		"account_manager": {"account_managers c", "c.name", "norm_am(c.name)", "NULL::text"},
	}[k.entity]

	var exactID string
	var exactBirth sql.NullString
	err := tx.X.NewQuery(`SELECT c.id::text, `+sel.birth+` FROM `+sel.from+`
		WHERE `+sel.key+` = `+kq.normParam+` LIMIT 1`).
		Bind(keyParams(k, nil)).WithContext(ctx).Row(&exactID, &exactBirth)
	hasExact := !errors.Is(err, sql.ErrNoRows)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	// Suggestions in one statement (the resolve shape for one key).
	var s struct {
		List db.JSONB[[]any] `db:"list"`
	}
	err = tx.X.NewQuery(`SELECT coalesce(jsonb_agg(
			jsonb_build_object('id', t.eid, 'name', t.name, 'score', t.sc)
			|| CASE WHEN t.other IS NOT NULL
				THEN jsonb_build_object('in_file_match_id', t.other) ELSE '{}'::jsonb END
			ORDER BY t.sc DESC, t.name), '[]'::jsonb) AS list
		FROM (
			SELECT e.eid, e.name, e.sc, e.other,
				row_number() OVER (ORDER BY e.sc DESC, e.name) AS rn
			FROM (
				SELECT f.cid AS eid, f.name AS name, f.score AS sc, NULL::text AS other
				FROM (
					SELECT c.id::text AS cid, ` + sel.name + ` AS name,
						similarity(` + sel.key + `, ` + kq.normParam + `) AS score
					FROM ` + sel.from + `
					WHERE ` + sel.key + ` % ` + kq.normParam + `
					ORDER BY score DESC, name ASC
					LIMIT 5
				) f
				UNION ALL
				SELECT NULL::text, o.source_display AS name,
					similarity(o.source_key, ` + kq.normParam + `) AS sc, o.id::text AS other
				FROM import_matches o
				WHERE o.import_job_id = {:job}::uuid AND o.entity = {:entity}::match_entity
				  AND o.source_key % ` + kq.normParam + `
			) e
		) t
		WHERE t.rn <= 5`).
		Bind(keyParams(k, dbx.Params{"job": job, "entity": k.entity})).
		WithContext(ctx).One(&s)
	if err != nil {
		return err
	}

	// Pre-selection per resolve.
	var matched any
	decision := "pending"
	switch {
	case hasExact && k.entity != "candidate":
		decision, matched = "link", exactID
	case hasExact && rowBirthEquals(rowDataOf(k), exactBirth.String):
		decision, matched = "link", exactID
	case len(s.List.V) == 0:
		decision = "create"
	}

	_, err = tx.X.NewQuery(`INSERT INTO import_matches
		(import_job_id, entity, source_key, source_display, variants, row_count,
		 suggestions, decision, matched_id, attributes)
		VALUES ({:job}::uuid, {:entity}::match_entity, ` + kq.normParam + `, {:display},
			{:variants}, {:n}, {:suggestions}::jsonb, {:decision}::match_decision,
			{:mid}::uuid, {:attrs}::jsonb)`).
		Bind(keyParams(k, dbx.Params{
			"job":         job,
			"entity":      k.entity,
			"display":     a.Display,
			"variants":    a.Variants,
			"n":           a.N,
			"suggestions": s.List.V,
			"decision":    decision,
			"mid":         matched,
			"attrs":       prefillAttributes(k.entity, rowDataOf(k), decision),
		})).WithContext(ctx).Execute()
	return err
}

// rowDataOf returns the data of the row whose patch touched the key: the
// stand-in for resolve's modal values in the pre-selection helpers.
func rowDataOf(k keySpell) map[string]any {
	return k.row
}

// rowBirthEquals applies resolve's candidate rule: an exact name pre-selects
// link only when the file's and the database's birth dates are equal or
// both missing.
func rowBirthEquals(rowData map[string]any, dbBirth string) bool {
	fileBirth, _ := rowData["candidate.birth_date"].(string)
	return fileBirth == dbBirth
}

// feeRawRe mirrors resolve's guard on the file's fee values (resolve.go's
// modal queries): only a plain non-negative decimal with at most 3 integer
// digits and an optional fraction may prefill a create client's
// fee_percentage. Anything else (negatives, exponents, prose) resolve would
// have left absent, and prefill must not let the diff gate pass on it.
var feeRawRe = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,6})?$`)

// prefillAttributes pre-fills a create match's attributes from the row the
// patch fixed — the per-row stand-in for resolve's modal values. Clients
// need fee_percentage (from the client column, else the placement column,
// guarded by resolve's fee shape, stored as resolve's two-decimal text);
// candidates get the name halves.
func prefillAttributes(entity string, rowData map[string]any, decision string) map[string]any {
	attrs := map[string]any{}
	if decision != "create" || rowData == nil {
		return attrs
	}
	str := func(key string) string {
		s, _ := rowData[key].(string)
		return s
	}
	switch entity {
	case "client":
		v := str("client.fee_percentage")
		if v == "" {
			v = str("placement.fee_percentage")
		}
		if feeRawRe.MatchString(v) {
			if d, err := decimal.NewFromString(v); err == nil {
				attrs["fee_percentage"] = d.StringFixed(2)
			}
		}
	case "candidate":
		if f := str("candidate.first_name"); f != "" {
			attrs["first_name"] = f
		}
		if l := str("candidate.last_name"); l != "" {
			attrs["last_name"] = l
		}
	}
	return attrs
}
