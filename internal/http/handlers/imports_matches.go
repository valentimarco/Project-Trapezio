// The import pipeline's REST surface, part 3: review step 2, the match
// endpoints. GET /matches lists the resolved keys with their suggestions,
// PUT /matches applies the user's bulk decisions in one transaction (link /
// create / merge, with the one-level rule, the re-pointing and the
// second-link-becomes-merge rule), and POST /diff starts the diff stage once
// every match is decided and every create match carries its required
// attributes.
package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/pocketbase/dbx"

	"gyver/internal/apperr"
	"gyver/internal/db"
	"gyver/internal/http/validate"
	"gyver/internal/pipeline"
	"gyver/internal/repository"
	"gyver/internal/telemetry"
)

// matchOut is one row of GET /imports/:id/matches. suggestions carries the
// resolve-stage entries: {"id", "name", "score"} for database suggestions and
// {"id": null, "name", "score", "in_file_match_id"} for in-file ones. The
// jsonb columns pass through verbatim (json.RawMessage), never as a wrapper
// object.
type matchOut struct {
	ID            uuid.UUID       `db:"id" json:"id"`
	Entity        string          `db:"entity" json:"entity"`
	SourceKey     string          `db:"source_key" json:"source_key"`
	SourceDisplay string          `db:"source_display" json:"source_display"`
	Variants      []string        `db:"variants" json:"variants"`
	RowCount      int             `db:"row_count" json:"row_count"`
	Suggestions   json.RawMessage `db:"suggestions" json:"suggestions"`
	Decision      string          `db:"decision" json:"decision"`
	MatchedID     *uuid.UUID      `db:"matched_id" json:"matched_id"`
	MergedInto    *uuid.UUID      `db:"merged_into" json:"merged_into"`
	Attributes    json.RawMessage `db:"attributes" json:"attributes"`
	DecidedAt     *time.Time      `db:"decided_at" json:"decided_at"`
}

// matchEntities and matchDecisions are the two query-filter vocabularies of
// GET /matches (the enum values of migration 00003).
var (
	matchEntities  = []string{"client", "candidate", "account_manager"}
	matchDecisions = []string{"pending", "link", "create", "merge"}
)

// listMatches answers GET /imports/:id/matches, paginated, ordered by entity
// then source_display.
func (h importHandlers) listMatches(c *echo.Context) error {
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

	where := "import_job_id = {:id}::uuid"
	params := dbx.Params{"id": id}
	if s := c.QueryParam("entity"); s != "" {
		if !contains(matchEntities, s) {
			return apperr.BadRequest("unknown entity " + s)
		}
		where += " AND entity::text = {:entity}"
		params["entity"] = s
	}
	if s := c.QueryParam("decision"); s != "" {
		if !contains(matchDecisions, s) {
			return apperr.BadRequest("unknown decision " + s)
		}
		where += " AND decision::text = {:decision}"
		params["decision"] = s
	}

	out := repository.List[matchOut]{Items: []matchOut{}}
	if err := h.db.X.NewQuery(`SELECT count(*) FROM import_matches WHERE ` + where).
		Bind(params).WithContext(ctx).Row(&out.Total); err != nil {
		return err
	}
	bound := dbx.Params{"limit": page.Limit, "offset": page.Offset}
	for k, v := range params {
		bound[k] = v
	}
	err = h.db.X.NewQuery(`SELECT id, entity::text AS entity, source_key, source_display, variants,
			row_count, suggestions, decision::text AS decision, matched_id, merged_into, attributes, decided_at
		FROM import_matches WHERE ` + where + `
		ORDER BY entity::text, source_display LIMIT {:limit} OFFSET {:offset}`).
		Bind(bound).WithContext(ctx).All(&out.Items)
	if err != nil {
		return err
	}
	if out.Items == nil {
		out.Items = []matchOut{}
	}
	return c.JSON(http.StatusOK, out)
}

// putMatchDecision is one entry of PUT /imports/:id/matches.
//
// Attributes (and every map-shaped field in this file: the match attributes
// jsonb, the create-match attribute snapshots) are schema-flexible by design:
// the attribute set is the LLM-driven plan's match fields, per entity.
type putMatchDecision struct {
	MatchID             uuid.UUID      `json:"match_id" validate:"required"`
	Decision            string         `json:"decision" validate:"required,oneof=link create merge"`
	MatchedID           *uuid.UUID     `json:"matched_id"`
	MergedInto          *uuid.UUID     `json:"merged_into"`
	Attributes          map[string]any `json:"attributes"`
	ConfirmLeaveCreated bool           `json:"confirm_leave_created"`
}

type putMatchesIn struct {
	Decisions []putMatchDecision `json:"decisions" validate:"required,min=1,dive"`
}

// matchState is the in-memory mirror of one import_matches row while the
// bulk PUT applies its decisions: each decision sees the state the previous
// ones left behind (a merge into a match that just became a merge is 422).
type matchState struct {
	ID         uuid.UUID  `db:"id"`
	Entity     string     `db:"entity"`
	Decision   string     `db:"decision"`
	MatchedID  *uuid.UUID `db:"matched_id"`
	MergedInto *uuid.UUID `db:"merged_into"`
}

// putMatches answers PUT /imports/:id/matches. Only in awaiting_matches, all
// decisions in one transaction under the import's row lock. The rules:
// link requires matched_id and create forbids it, merge requires merged_into
// (same entity, itself not a merge), matches merged into a new merge target
// are re-pointed one level up, a link to an entity another match of this
// import already links becomes a merge into that match, re-deciding a create
// match that already carries a matched_id (a resumed-commit artifact) needs
// confirm_leave_created, and every decided match gets decided_at.
func (h importHandlers) putMatches(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	var in putMatchesIn
	if err := validate.Bind(c, &in); err != nil {
		return err
	}
	if err := validate.Struct(&in); err != nil {
		return err
	}
	ctx := c.Request().Context()

	err = h.db.WithTx(ctx, func(tx *db.Tx) error {
		// Lock-first: the row lock serializes against the diff start and
		// against another PUT; the loser sees the moved-on status.
		var current string
		if err := tx.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid FOR UPDATE`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&current); err != nil {
			return err
		}
		if current != string(pipeline.StatusAwaitingMatches) {
			return wrongState(pipeline.Status(current))
		}

		var rows []matchState
		if err := tx.X.NewQuery(`SELECT id, entity::text AS entity, decision::text AS decision,
				matched_id, merged_into
			FROM import_matches WHERE import_job_id = {:job}::uuid`).
			Bind(dbx.Params{"job": id}).WithContext(ctx).All(&rows); err != nil {
			return err
		}
		byID := make(map[uuid.UUID]*matchState, len(rows))
		for i := range rows {
			byID[rows[i].ID] = &rows[i]
		}

		for _, d := range in.Decisions {
			m, ok := byID[d.MatchID]
			if !ok {
				return apperr.NotFound("match not found")
			}
			if err := applyDecision(ctx, tx, byID, id, m, d); err != nil {
				return err
			}
		}
		return nil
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
	return c.JSON(http.StatusOK, map[string]any{"updated": len(in.Decisions)})
}

// applyDecision validates and writes one decision of the bulk PUT, updating
// the in-memory mirror so later decisions of the same request see it.
func applyDecision(ctx context.Context, tx *db.Tx, byID map[uuid.UUID]*matchState, job uuid.UUID, m *matchState, d putMatchDecision) error {
	switch d.Decision {
	case "link":
		if d.MatchedID == nil {
			return apperr.Validation([]validate.FieldError{{
				Field: "decisions.matched_id", Rule: "required",
				Message: "a link decision requires matched_id",
			}})
		}
		if err := verifyEntity(ctx, tx, m.Entity, *d.MatchedID); err != nil {
			return err
		}
		// One existing entity, one match: if another match of this import
		// already links to the same entity, this link becomes a merge into
		// that match.
		for _, other := range byID {
			if other.ID != m.ID && other.Entity == m.Entity && other.Decision != "merge" &&
				other.MatchedID != nil && *other.MatchedID == *d.MatchedID {
				return writeMerge(ctx, tx, byID, m, other.ID)
			}
		}
		return writeDecision(ctx, tx, m, "link", d.MatchedID, nil, d.Attributes)

	case "create":
		if d.MatchedID != nil {
			return apperr.Validation([]validate.FieldError{{
				Field: "decisions.matched_id", Rule: "excluded",
				Message: "a create decision must not carry matched_id",
			}})
		}
		// A create match with matched_id set is the artifact of a resumed
		// commit (C1 already created the entity): leaving it behind needs
		// an explicit confirmation, the created entity stays.
		if m.MatchedID != nil && !d.ConfirmLeaveCreated {
			return apperr.Validation([]validate.FieldError{{
				Field: "decisions.confirm_leave_created", Rule: "required",
				Message: "this match already has matched_id set (the entity was created by a resumed commit); pass confirm_leave_created to leave the created entity behind",
			}})
		}
		return writeDecision(ctx, tx, m, "create", m.MatchedID, nil, d.Attributes)

	case "merge":
		if d.MergedInto == nil {
			return apperr.Validation([]validate.FieldError{{
				Field: "decisions.merged_into", Rule: "required",
				Message: "a merge decision requires merged_into",
			}})
		}
		target, ok := byID[*d.MergedInto]
		if !ok {
			return apperr.NotFound("match not found")
		}
		if target.ID == m.ID {
			return apperr.Validation([]validate.FieldError{{
				Field: "decisions.merged_into", Rule: "neq",
				Message: "a match cannot merge into itself",
			}})
		}
		if target.Entity != m.Entity {
			return apperr.Validation([]validate.FieldError{{
				Field: "decisions.merged_into", Rule: "entity",
				Message: "the merge target must be a match of the same entity",
			}})
		}
		if target.Decision == "merge" {
			return apperr.Validation([]validate.FieldError{{
				Field: "decisions.merged_into", Rule: "merge_target",
				Message: "the merge target must not itself be a merge",
			}})
		}
		return writeMerge(ctx, tx, byID, m, target.ID)

	default:
		return apperr.Validation([]validate.FieldError{{
			Field: "decisions.decision", Rule: "oneof",
			Message: "decision must be one of: link, create, merge",
		}})
	}
}

// writeMerge turns m into a merge into target and re-points every match
// merged into m one level up, in the same transaction.
func writeMerge(ctx context.Context, tx *db.Tx, byID map[uuid.UUID]*matchState, m *matchState, target uuid.UUID) error {
	for _, other := range byID {
		if other.ID != m.ID && other.MergedInto != nil && *other.MergedInto == m.ID {
			other.MergedInto = &target
		}
	}
	if err := writeDecision(ctx, tx, m, "merge", nil, &target, nil); err != nil {
		return err
	}
	_, err := tx.X.NewQuery(`UPDATE import_matches SET merged_into = {:target}::uuid
		WHERE merged_into = {:old}::uuid AND id <> {:id}::uuid`).
		Bind(dbx.Params{"target": target, "old": m.ID, "id": m.ID}).
		WithContext(ctx).Execute()
	return err
}

// writeDecision persists one decision and mirrors it in memory.
func writeDecision(ctx context.Context, tx *db.Tx, m *matchState, decision string, matchedID, mergedInto *uuid.UUID, attrs map[string]any) error {
	if attrs == nil {
		attrs = map[string]any{}
	}
	_, err := tx.X.NewQuery(`UPDATE import_matches SET
			decision = {:dec}::match_decision,
			matched_id = {:mid},
			merged_into = {:mi},
			attributes = attributes || {:attrs}::jsonb,
			decided_at = now()
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{
			"dec":   decision,
			"mid":   matchedID,
			"mi":    mergedInto,
			"attrs": attrs,
			"id":    m.ID,
		}).WithContext(ctx).Execute()
	if err != nil {
		return err
	}
	m.Decision = decision
	m.MatchedID = matchedID
	m.MergedInto = mergedInto
	return nil
}

// entityTables maps a match entity to the business table its matched_id
// points into. Read-only lookup table, safe for concurrent reads.
var entityTables = map[string]string{
	"client":          "clients",
	"candidate":       "candidates",
	"account_manager": "account_managers",
}

// verifyEntity checks that matched_id exists in the entity's own table —
// which also proves it has the right type (a candidate id is not a client).
func verifyEntity(ctx context.Context, tx *db.Tx, entity string, matchedID uuid.UUID) error {
	table, ok := entityTables[entity]
	if !ok {
		return apperr.Validation([]validate.FieldError{{
			Field: "decisions.matched_id", Rule: "entity",
			Message: "unknown match entity " + entity,
		}})
	}
	var one int
	err := tx.X.NewQuery(`SELECT 1 FROM ` + table + ` WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": matchedID}).WithContext(ctx).Row(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.Validation([]validate.FieldError{{
			Field: "decisions.matched_id", Rule: "entity",
			Message: "matched_id must be an existing " + entity,
		}})
	}
	return err
}

// diffJob is the import_jobs tail the diff start needs.
type diffJob struct {
	Status     string  `db:"status"`
	DistinctP  *string `db:"posthog_distinct_id"`
	SessionP   *string `db:"posthog_session_id"`
	DistinctID string  `db:"-"`
	SessionID  string  `db:"-"`
}

// startDiff answers POST /imports/:id/diff: only in awaiting_matches, and
// only when no match is pending and every create match carries the
// attributes its entity requires (client: fee_percentage; candidate:
// first_name, last_name, main_role) — otherwise 422 with the list. It moves the import
// to diffing by CAS, enqueues DiffArgs{Scope: "all"} in the same
// transaction, and captures import_matches_decided.
func (h importHandlers) startDiff(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()

	var j diffJob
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
	if j.Status != string(pipeline.StatusAwaitingMatches) {
		return wrongState(pipeline.Status(j.Status))
	}

	err = h.db.WithTx(ctx, func(tx *db.Tx) error {
		var current string
		if err := tx.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid FOR UPDATE`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&current); err != nil {
			return err
		}
		if current != string(pipeline.StatusAwaitingMatches) {
			return wrongState(pipeline.Status(current))
		}
		if err := diffReadiness(ctx, tx, id); err != nil {
			return err
		}
		if err := pipeline.Transition(ctx, tx, id,
			[]pipeline.Status{pipeline.StatusAwaitingMatches}, pipeline.StatusDiffing); err != nil {
			return err
		}
		return h.diff(ctx, tx, id)
	})
	var wrong pipeline.ErrWrongState
	switch {
	case errors.As(err, &wrong):
		return wrongState(wrong.Current)
	case errors.Is(err, sql.ErrNoRows):
		return apperr.NotFound("import not found")
	case errors.Is(err, pipeline.ErrStageJobDuplicate):
		return stageConflict("diff")
	case err != nil:
		return err
	}

	h.captureDecided(ctx, id, j)
	return c.JSON(http.StatusAccepted, map[string]any{"id": id, "status": string(pipeline.StatusDiffing)})
}

// diffReadiness refuses the diff with the list of what still blocks it:
// matches left pending, and create matches missing a required attribute.
func diffReadiness(ctx context.Context, tx *db.Tx, job uuid.UUID) error {
	var blockers []string

	var pendings []matchOut
	if err := tx.X.NewQuery(`SELECT id, entity::text AS entity, source_display
		FROM import_matches WHERE import_job_id = {:job}::uuid AND decision = 'pending'
		ORDER BY entity::text, source_display`).
		Bind(dbx.Params{"job": job}).WithContext(ctx).All(&pendings); err != nil {
		return err
	}
	for _, m := range pendings {
		blockers = append(blockers, m.Entity+" \""+m.SourceDisplay+"\" is still pending")
	}

	type createMatch struct {
		ID         uuid.UUID                `db:"id"`
		Entity     string                   `db:"entity"`
		Source     string                   `db:"source_display"`
		Attributes db.JSONB[map[string]any] `db:"attributes"`
	}
	var creates []createMatch
	if err := tx.X.NewQuery(`SELECT id, entity::text AS entity, source_display, attributes
		FROM import_matches WHERE import_job_id = {:job}::uuid AND decision = 'create'
		ORDER BY entity::text, source_display`).
		Bind(dbx.Params{"job": job}).WithContext(ctx).All(&creates); err != nil {
		return err
	}
	required := map[string][]string{
		"client":    {"fee_percentage"},
		"candidate": {"first_name", "last_name", "main_role"},
	}
	for _, m := range creates {
		var missing []string
		for _, attr := range required[m.Entity] {
			v, ok := m.Attributes.V[attr]
			if !ok {
				missing = append(missing, attr)
				continue
			}
			if s, isStr := v.(string); !isStr || strings.TrimSpace(s) == "" {
				missing = append(missing, attr)
			}
		}
		if len(missing) > 0 {
			blockers = append(blockers,
				m.Entity+" \""+m.Source+"\": missing "+strings.Join(missing, ", "))
		}
	}

	if len(blockers) > 0 {
		return apperr.Validation(blockers)
	}
	return nil
}

// captureDecided reports the funnel counters at diff start: the final counts
// per decision, and the preselections the user changed away from. The
// changed count is reconstructed — resolve never stored its preselection —
// as: every merge (resolve never pre-selects one), every create match that
// has suggestions (resolve only pre-selects create without any), and every
// link without matched_id (a pre-selected link always carries one).
func (h importHandlers) captureDecided(ctx context.Context, job uuid.UUID, j diffJob) {
	if h.tel == nil {
		return
	}
	var links, creates, merges, changed int
	if err := h.db.X.NewQuery(`SELECT
			count(*) FILTER (WHERE decision = 'link')::int,
			count(*) FILTER (WHERE decision = 'create')::int,
			count(*) FILTER (WHERE decision = 'merge')::int,
			(count(*) FILTER (WHERE decision = 'merge')
			 + count(*) FILTER (WHERE decision = 'create' AND suggestions::text <> '[]')
			 + count(*) FILTER (WHERE decision = 'link' AND matched_id IS NULL))::int
		FROM import_matches WHERE import_job_id = {:job}::uuid`).
		Bind(dbx.Params{"job": job}).WithContext(ctx).Row(&links, &creates, &merges, &changed); err != nil {
		return // telemetry is best effort
	}
	telCtx := ctx
	if j.DistinctID != "" {
		telCtx = telemetry.WithImport(ctx, j.DistinctID, j.SessionID)
	}
	h.tel.Capture(telCtx, "import_matches_decided", map[string]any{
		"import_job_id":         job.String(),
		"links":                 links,
		"creates":               creates,
		"merges":                merges,
		"changed_preselections": changed,
	})
}
