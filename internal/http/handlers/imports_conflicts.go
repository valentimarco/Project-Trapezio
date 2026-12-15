// The import pipeline's REST surface, part 4: review step 3. GET /conflicts
// lists the diff's conflicts (with a summary of what the commit would do),
// PUT /conflicts applies the user's db_vs_file decisions and within_file picks
// in one transaction — writing every pick to its owner, recomputing the
// affected db_vs_file conflicts against the expected snapshots and re-running
// the post-commit check — POST /reopen-matches goes back to awaiting_matches
// while the commit has written nothing, and POST /commit enqueues the commit.
package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/pocketbase/dbx"
	"github.com/shopspring/decimal"

	"gyver/internal/apperr"
	"gyver/internal/db"
	"gyver/internal/events"
	"gyver/internal/http/validate"
	"gyver/internal/pipeline"
	"gyver/internal/repository"
	"gyver/internal/telemetry"
)

// conflictOwnerOut is the contract's ConflictOwner: what a conflict is about,
// in names (from the matches, so it also works for entities the import will
// create).
type conflictOwnerOut struct {
	Label         string     `json:"label"`
	ClientID      *uuid.UUID `json:"client_id"`
	ClientName    *string    `json:"client_name"`
	CandidateName *string    `json:"candidate_name"`
	SignedAt      *string    `json:"signed_at"`
	StartedAt     *string    `json:"started_at"`
}

// conflictOut is one row of GET /imports/:id/conflicts. options passes
// through verbatim (json.RawMessage), never as a wrapper object.
type conflictOut struct {
	ID            uuid.UUID        `db:"id" json:"id"`
	Kind          string           `db:"kind" json:"kind"`
	Entity        string           `db:"entity" json:"entity"`
	EntityID      *uuid.UUID       `db:"entity_id" json:"entity_id"`
	RecordSeq     *int64           `db:"record_seq" json:"record_seq"`
	ImportMatchID *uuid.UUID       `db:"import_match_id" json:"import_match_id"`
	Field         string           `db:"field" json:"field"`
	DbValue       *string          `db:"db_value" json:"db_value"`
	FileValue     *string          `db:"file_value" json:"file_value"`
	Options       json.RawMessage  `db:"options" json:"options"`
	ChosenValue   *string          `db:"chosen_value" json:"chosen_value"`
	SourceRows    []int32          `db:"source_rows" json:"source_rows"`
	Decision      *string          `db:"decision" json:"decision"`
	DecidedAt     *time.Time       `db:"decided_at" json:"decided_at"`
	Owner         conflictOwnerOut `json:"owner"`
}

// conflictRow is the query row: conflictOut's columns plus the owner-derived
// columns computed by conflictOwnerSelect.
type conflictRow struct {
	ID                 uuid.UUID       `db:"id"`
	Kind               string          `db:"kind"`
	Entity             string          `db:"entity"`
	EntityID           *uuid.UUID      `db:"entity_id"`
	RecordSeq          *int64          `db:"record_seq"`
	ImportMatchID      *uuid.UUID      `db:"import_match_id"`
	Field              string          `db:"field"`
	DbValue            *string         `db:"db_value"`
	FileValue          *string         `db:"file_value"`
	Options            json.RawMessage `db:"options"`
	ChosenValue        *string         `db:"chosen_value"`
	SourceRows         []int32         `db:"source_rows"`
	Decision           *string         `db:"decision"`
	DecidedAt          *time.Time      `db:"decided_at"`
	OwnerClientID      *uuid.UUID      `db:"owner_client_id"`
	OwnerClientName    *string         `db:"owner_client_name"`
	OwnerCandidateName *string         `db:"owner_candidate_name"`
	OwnerSignedAt      *string         `db:"owner_signed_at"`
	OwnerStartedAt     *string         `db:"owner_started_at"`
	OwnerAMName        *string         `db:"owner_am_name"`
}

// conflictOwnerSelect computes each conflict's owner from its record or
// match: the existing entity when linked/created, else the import match id
// (for a client the import creates), and the names from the database or the
// match attributes/source display.
const conflictOwnerSelect = `SELECT c.id, c.import_job_id, c.kind::text AS kind, c.entity::text AS entity, c.entity_id,
		c.record_seq, c.import_match_id, c.field, c.db_value, c.file_value,
		COALESCE(c.options, 'null'::jsonb) AS options,
		c.chosen_value, c.source_rows, c.decision::text AS decision, c.decided_at,
		COALESCE(r.client_id, cm.matched_id, cm.id) AS owner_client_id,
		COALESCE(cli.name, NULLIF(cm.attributes->>'name', ''), cm.source_display) AS owner_client_name,
		COALESCE(NULLIF(btrim(cand.first_name || ' ' || cand.last_name), ''),
			NULLIF(btrim(COALESCE(km.attributes->>'first_name', '') || ' ' ||
				COALESCE(km.attributes->>'last_name', '')), ''),
			km.source_display) AS owner_candidate_name,
		CASE WHEN r.kind::text = 'placement' THEN NULLIF(r.data->>'placement.signed_at', '') END AS owner_signed_at,
		CASE WHEN r.kind::text = 'subscription' THEN NULLIF(r.data->>'subscription.started_at', '') END AS owner_started_at,
		am.source_display AS owner_am_name
	FROM import_conflicts c
	LEFT JOIN import_records r ON r.import_job_id = c.import_job_id AND r.seq = c.record_seq
	LEFT JOIN import_matches cm0 ON cm0.id = CASE
		WHEN c.record_seq IS NOT NULL THEN r.client_match_id
		WHEN c.entity::text = 'client' THEN c.import_match_id END
	LEFT JOIN import_matches cm ON cm.id = CASE
		WHEN cm0.decision::text = 'merge' THEN cm0.merged_into ELSE cm0.id END
	LEFT JOIN clients cli ON cli.id = COALESCE(r.client_id, cm.matched_id)
	LEFT JOIN import_matches km0 ON km0.id = CASE
		WHEN c.record_seq IS NOT NULL AND r.kind::text = 'placement' THEN r.candidate_match_id
		WHEN c.entity::text = 'candidate' THEN c.import_match_id END
	LEFT JOIN import_matches km ON km.id = CASE
		WHEN km0.decision::text = 'merge' THEN km0.merged_into ELSE km0.id END
	LEFT JOIN candidates cand ON cand.id = km.matched_id
	LEFT JOIN import_matches am ON am.id = CASE
		WHEN c.entity::text = 'account_manager' THEN c.import_match_id END`

const conflictSelectCols = `id, kind, entity, entity_id, record_seq, import_match_id, field,
	db_value, file_value, options, chosen_value, source_rows, decision, decided_at,
	owner_client_id, owner_client_name, owner_candidate_name, owner_signed_at,
	owner_started_at, owner_am_name`

func ownerLabel(entity string, r conflictRow) string {
	deref := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	clientName := deref(r.OwnerClientName)
	candidateName := deref(r.OwnerCandidateName)
	base := ""
	switch entity {
	case "client":
		base = clientName
	case "candidate":
		base = candidateName
	case "account_manager":
		base = deref(r.OwnerAMName)
	}
	if base == "" {
		switch {
		case candidateName != "" && clientName != "":
			base = candidateName + " @ " + clientName
		case candidateName != "":
			base = candidateName
		case clientName != "":
			base = clientName
		case deref(r.OwnerAMName) != "":
			base = deref(r.OwnerAMName)
		default:
			base = entity
		}
	}
	month := func(s string) string {
		if len(s) >= 7 {
			return s[:7]
		}
		return s
	}
	if s := deref(r.OwnerSignedAt); s != "" {
		base += " · signed " + month(s)
	} else if s := deref(r.OwnerStartedAt); s != "" {
		base += " · started " + month(s)
	}
	return base
}

func (r conflictRow) out() conflictOut {
	return conflictOut{
		ID: r.ID, Kind: r.Kind, Entity: r.Entity, EntityID: r.EntityID,
		RecordSeq: r.RecordSeq, ImportMatchID: r.ImportMatchID, Field: r.Field,
		DbValue: r.DbValue, FileValue: r.FileValue, Options: r.Options,
		ChosenValue: r.ChosenValue, SourceRows: r.SourceRows,
		Decision: r.Decision, DecidedAt: r.DecidedAt,
		Owner: conflictOwnerOut{
			Label:         ownerLabel(r.Entity, r),
			ClientID:      r.OwnerClientID,
			ClientName:    r.OwnerClientName,
			CandidateName: r.OwnerCandidateName,
			SignedAt:      r.OwnerSignedAt,
			StartedAt:     r.OwnerStartedAt,
		},
	}
}

// blockedReasonCount is one entry of the summary's blocked list.
type blockedReasonCount struct {
	Reason string `db:"reason" json:"reason"`
	Count  int    `db:"count" json:"count"`
}

// conflictsSummary is what the commit would do, computed from the records:
// the ones to create (no target), the ones to update, the ones the commit
// will skip (blocked), the already-invoiced fees and the blocked reasons
// with their counts.
type conflictsSummary struct {
	ToCreate        int                  `json:"to_create"`
	ToUpdate        int                  `json:"to_update"`
	NotImported     int                  `json:"not_imported"`
	AlreadyInvoiced int                  `json:"already_invoiced"`
	Blocked         []blockedReasonCount `json:"blocked"`
}

// conflictListOut is GET /imports/:id/conflicts: the page plus the summary.
type conflictListOut struct {
	repository.List[conflictOut]
	Summary conflictsSummary `json:"summary"`
}

// conflictKinds and conflictEntities are the query-filter vocabularies of
// GET /conflicts (the enum values of migration 00003).
var (
	conflictKinds    = []string{"db_vs_file", "within_file"}
	conflictEntities = []string{"client", "placement", "subscription", "candidate", "account_manager"}
)

// listConflicts answers GET /imports/:id/conflicts, paginated, filterable by
// kind and entity, ordered grouped by entity.
func (h importHandlers) listConflicts(c *echo.Context) error {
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
	if s := c.QueryParam("kind"); s != "" {
		if !contains(conflictKinds, s) {
			return apperr.BadRequest("unknown kind " + s)
		}
		where += " AND kind = {:kind}"
		params["kind"] = s
	}
	if s := c.QueryParam("entity"); s != "" {
		if !contains(conflictEntities, s) {
			return apperr.BadRequest("unknown entity " + s)
		}
		where += " AND entity = {:entity}"
		params["entity"] = s
	}
	if clientID, err := uuidQuery(c, "client_id"); err != nil {
		return err
	} else if clientID != nil {
		where += " AND owner_client_id = {:client}::uuid"
		params["client"] = *clientID
	}

	out := repository.List[conflictOut]{Items: []conflictOut{}}
	with := "WITH base AS (" + conflictOwnerSelect + ") "
	if err := h.db.X.NewQuery(with + `SELECT count(*) FROM base WHERE ` + where).
		Bind(params).WithContext(ctx).Row(&out.Total); err != nil {
		return err
	}
	bound := dbx.Params{"limit": page.Limit, "offset": page.Offset}
	for k, v := range params {
		bound[k] = v
	}
	var rows []conflictRow
	err = h.db.X.NewQuery(with + `SELECT ` + conflictSelectCols + ` FROM base WHERE ` + where + `
		ORDER BY entity, kind, record_seq NULLS LAST, import_match_id, field
		LIMIT {:limit} OFFSET {:offset}`).
		Bind(bound).WithContext(ctx).All(&rows)
	if err != nil {
		return err
	}
	for _, r := range rows {
		out.Items = append(out.Items, r.out())
	}
	if out.Items == nil {
		out.Items = []conflictOut{}
	}

	var sum conflictsSummary
	sum.Blocked = []blockedReasonCount{}
	// to_create/to_update exclude what the commit will skip anyway: blocked
	// records (their reason is the summary's own blocked list) and the ones
	// already committed (a partly-committed import awaiting a re-commit).
	if err := h.db.X.NewQuery(`SELECT
			count(*) FILTER (WHERE target_id IS NULL AND blocked_reason IS NULL
				AND committed_at IS NULL)::int,
			count(*) FILTER (WHERE target_id IS NOT NULL AND blocked_reason IS NULL
				AND committed_at IS NULL)::int,
			count(*) FILTER (WHERE blocked_reason IS NOT NULL)::int,
			count(*) FILTER (WHERE data->>'placement.fee_invoiced' = 'true')::int
		FROM import_records WHERE import_job_id = {:id}::uuid`).
		Bind(params).WithContext(ctx).
		Row(&sum.ToCreate, &sum.ToUpdate, &sum.NotImported, &sum.AlreadyInvoiced); err != nil {
		return err
	}
	if err := h.db.X.NewQuery(`SELECT blocked_reason AS reason, count(*)::int AS count
		FROM import_records WHERE import_job_id = {:id}::uuid AND blocked_reason IS NOT NULL
		GROUP BY blocked_reason ORDER BY count(*) DESC, blocked_reason`).
		Bind(params).WithContext(ctx).All(&sum.Blocked); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, conflictListOut{List: out, Summary: sum})
}

// conflictDecisionIn is one entry of PUT /imports/:id/conflicts.
type conflictDecisionIn struct {
	ConflictID  uuid.UUID `json:"conflict_id" validate:"required"`
	Decision    *string   `json:"decision"`
	ChosenValue *string   `json:"chosen_value"`
}

type putConflictsIn struct {
	Decisions []conflictDecisionIn `json:"decisions" validate:"required,min=1,dive"`
}

// reviewConflict is one import_conflicts row as the bulk PUT loads it.
//
// The map-shaped fields in this file (Options, the record/match data and
// expected snapshots, the match attributes) are schema-flexible by design:
// their keys come from the LLM-driven plan targets, the file's extra headers
// and the match attribute set, and are stored as jsonb. A struct would have
// to chase the plan; the map is the design.
type reviewConflict struct {
	ID            uuid.UUID                  `db:"id"`
	Kind          string                     `db:"kind"`
	Entity        string                     `db:"entity"`
	RecordSeq     *int64                     `db:"record_seq"`
	ImportMatchID *uuid.UUID                 `db:"import_match_id"`
	Field         string                     `db:"field"`
	Options       db.JSONB[[]map[string]any] `db:"options"`
}

// recordConflictFields lists the conflict fields owned by a record (the
// placement/subscription plan targets plus the account_manager reference,
// whose options are match ids). Read-only lookup table, populated at init:
// safe for concurrent reads from every handler.
var recordConflictFields = map[string]bool{
	"placement.start_date": true, "placement.end_date": true,
	"placement.ral": true, "placement.fee_percentage": true,
	"subscription.amount": true, "subscription.renewal_day": true,
	"subscription.cancelled_at": true, "account_manager": true,
}

// matchAttrKeys maps a match-owned conflict field to its
// import_matches.attributes key (diff's matchFields).
var matchAttrKeys = map[string]string{
	"client.fee_percentage":  "fee_percentage",
	"client.courtesy_emails": "courtesy_emails",
	"client.requires_po":     "requires_po",
	"candidate.birth_date":   "birth_date",
	"candidate.nationality":  "nationality",
	"candidate.main_role":    "main_role",
	"account_manager.email":  "email",
	// Names (the user picks the spelling). A candidate's name is the
	// first_name/last_name pair, its value the canonical JSON text of
	// {"first_name", "last_name"} — "name" is only its slot in this table.
	"client.name":          "name",
	"candidate.name":       "name",
	"account_manager.name": "name",
}

// putConflicts answers PUT /imports/:id/conflicts. Only in awaiting_commit,
// every decision and pick in one transaction under the import's row lock:
//
//   - a db_vs_file conflict takes decision = take_file | keep_db (with
//     decided_at); anything else is a 422;
//   - a within_file conflict takes chosen_value, which must be one of its
//     options. The pick is written to its owner: the record's data field, the
//     match's attribute key, or — for the account_manager reference — the
//     record's account_manager_match_id (following a merge one level up) and
//     account_manager_id (NULL for a create, C1 fills it);
//   - every picked owner's db_vs_file conflict for that field is recomputed
//     against the expected snapshot (not the live row) and upserted or
//     deleted;
//   - pipeline.Check re-runs for the affected records, setting or clearing
//     blocked_reason.
func (h importHandlers) putConflicts(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	var in putConflictsIn
	if err := validate.Bind(c, &in); err != nil {
		return err
	}
	if err := validate.Struct(&in); err != nil {
		return err
	}
	ctx := c.Request().Context()

	takeFile, keepDB := 0, 0
	err = h.db.WithTx(ctx, func(tx *db.Tx) error {
		// Lock-first: the row lock serializes against the commit and
		// against another PUT; the loser sees the moved-on status.
		var current string
		if err := tx.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid FOR UPDATE`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&current); err != nil {
			return err
		}
		if current != string(pipeline.StatusAwaitingCommit) {
			return wrongState(pipeline.Status(current))
		}

		ids := make([]uuid.UUID, 0, len(in.Decisions))
		for _, d := range in.Decisions {
			ids = append(ids, d.ConflictID)
		}
		var rows []reviewConflict
		if err := tx.X.NewQuery(`SELECT id, kind::text AS kind, entity::text AS entity,
				record_seq, import_match_id, field, options
			FROM import_conflicts
			WHERE import_job_id = {:job}::uuid AND id = ANY({:ids}::uuid[])`).
			Bind(dbx.Params{"job": id, "ids": ids}).WithContext(ctx).All(&rows); err != nil {
			return err
		}
		byID := make(map[uuid.UUID]reviewConflict, len(rows))
		for _, r := range rows {
			byID[r.ID] = r
		}

		// recPicks: per record, the fields picked (their db_vs_file conflicts
		// are recomputed); recheck: the records whose check re-runs (picks
		// and record-owned db_vs_file decisions); matchPicks: per match, the
		// fields picked.
		recPicks := map[int64]map[string]bool{}
		recheck := map[int64]bool{}
		matchPicks := map[uuid.UUID]map[string]bool{}

		for _, d := range in.Decisions {
			cf, ok := byID[d.ConflictID]
			if !ok {
				return apperr.NotFound("conflict not found")
			}
			switch cf.Kind {
			case "db_vs_file":
				if d.ChosenValue != nil {
					return fieldErr("decisions.chosen_value", "excluded",
						"a db_vs_file conflict takes decision, not chosen_value")
				}
				if d.Decision == nil || (*d.Decision != "take_file" && *d.Decision != "keep_db") {
					return fieldErr("decisions.decision", "oneof",
						"decision must be one of: take_file, keep_db")
				}
				if _, err := tx.X.NewQuery(`UPDATE import_conflicts
						SET decision = {:d}::conflict_decision, decided_at = now()
					WHERE id = {:id}::uuid`).
					Bind(dbx.Params{"d": *d.Decision, "id": cf.ID}).
					WithContext(ctx).Execute(); err != nil {
					return err
				}
				if *d.Decision == "take_file" {
					takeFile++
				} else {
					keepDB++
				}
				if cf.RecordSeq != nil {
					recheck[*cf.RecordSeq] = true
				}

			case "within_file":
				if d.Decision != nil {
					return fieldErr("decisions.decision", "excluded",
						"a within_file conflict takes chosen_value, not a decision")
				}
				if d.ChosenValue == nil || *d.ChosenValue == "" {
					return fieldErr("decisions.chosen_value", "required",
						"a within_file conflict requires chosen_value")
				}
				chosen, ok := optionValue(cf.Options.V, cf.Field, *d.ChosenValue)
				if !ok {
					return fieldErr("decisions.chosen_value", "oneof",
						"chosen_value must be one of the conflict's options")
				}
				d.ChosenValue = &chosen
				switch {
				case cf.RecordSeq != nil:
					if !recordConflictFields[cf.Field] {
						return fieldErr("decisions.chosen_value", "field",
							"unknown record conflict field "+cf.Field)
					}
					if err := applyRecordPick(ctx, tx, id, *cf.RecordSeq, cf.Field, *d.ChosenValue); err != nil {
						return err
					}
					if _, err := tx.X.NewQuery(`UPDATE import_conflicts
							SET chosen_value = {:v}
						WHERE id = {:id}::uuid`).
						Bind(dbx.Params{"v": *d.ChosenValue, "id": cf.ID}).
						WithContext(ctx).Execute(); err != nil {
						return err
					}
					if recPicks[*cf.RecordSeq] == nil {
						recPicks[*cf.RecordSeq] = map[string]bool{}
					}
					recPicks[*cf.RecordSeq][cf.Field] = true
					recheck[*cf.RecordSeq] = true

				case cf.ImportMatchID != nil:
					if err := applyMatchPick(ctx, tx, *cf.ImportMatchID, cf.Field, *d.ChosenValue); err != nil {
						return err
					}
					if _, err := tx.X.NewQuery(`UPDATE import_conflicts
							SET chosen_value = {:v}
						WHERE id = {:id}::uuid`).
						Bind(dbx.Params{"v": *d.ChosenValue, "id": cf.ID}).
						WithContext(ctx).Execute(); err != nil {
						return err
					}
					if matchPicks[*cf.ImportMatchID] == nil {
						matchPicks[*cf.ImportMatchID] = map[string]bool{}
					}
					matchPicks[*cf.ImportMatchID][cf.Field] = true

				default:
					return errors.New("handlers: conflict without an owner")
				}

			default:
				return fieldErr("decisions.conflict_id", "kind", "unknown conflict kind "+cf.Kind)
			}
		}

		// Recompute each picked owner's db_vs_file conflict for the picked
		// field against the expected snapshot.
		for seq, fields := range recPicks {
			var rec pickRecord
			if err := tx.X.NewQuery(`SELECT r.seq, r.kind::text AS kind, r.target_id, r.data, r.expected,
					r.account_manager_match_id, am.decision::text AS amdec, am.matched_id AS amid
				FROM import_records r
				LEFT JOIN import_matches am ON am.id = r.account_manager_match_id
				WHERE r.import_job_id = {:job}::uuid AND r.seq = {:seq}`).
				Bind(dbx.Params{"job": id, "seq": seq}).WithContext(ctx).One(&rec); err != nil {
				return err
			}
			for field := range fields {
				if field == "account_manager" {
					if err := recomputeRecordAM(ctx, tx, id, rec); err != nil {
						return err
					}
					continue
				}
				file := strVal(rec.Data.V, field)
				dbValue := strVal(rec.Expected.V, field)
				if file != "" && dbValue != "" && !sameValue(file, dbValue) {
					if err := upsertRecordConflict(ctx, tx, id, rec.Seq, rec.Kind, field, dbValue, file); err != nil {
						return err
					}
					continue
				}
				if err := deleteRecordConflict(ctx, tx, id, rec.Seq, field); err != nil {
					return err
				}
			}
		}
		for matchID, fields := range matchPicks {
			var pm pickMatch
			if err := tx.X.NewQuery(`SELECT id, entity::text AS entity, matched_id, attributes, expected
				FROM import_matches WHERE id = {:id}::uuid`).
				Bind(dbx.Params{"id": matchID}).WithContext(ctx).One(&pm); err != nil {
				return err
			}
			for field := range fields {
				if err := recomputeMatchConflict(ctx, tx, id, pm, field); err != nil {
					return err
				}
			}
		}

		// Re-run the post-commit check for the affected records.
		seqs := make([]int64, 0, len(recheck))
		for seq := range recheck {
			seqs = append(seqs, seq)
		}
		return recheckRecords(ctx, tx, id, seqs)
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

	h.captureConflictsDecided(ctx, id, takeFile, keepDB)
	return c.JSON(http.StatusOK, map[string]any{"updated": len(in.Decisions)})
}

// fieldErr builds the 422 the bulk PUT returns for a rule violation.
func fieldErr(field, rule, msg string) error {
	return apperr.Validation([]validate.FieldError{{Field: field, Rule: rule, Message: msg}})
}

// optionValue finds value among a conflict's options and returns the
// option's own text. A candidate name is JSON: any key order or spacing
// names the same option, and the option's text is what gets stored.
func optionValue(options []map[string]any, field, value string) (string, bool) {
	for _, o := range options {
		v, ok := o["value"].(string)
		if !ok {
			continue
		}
		if v == value || (field == "candidate.name" && sameJSON(v, value)) {
			return v, true
		}
	}
	return "", false
}

// applyRecordPick writes a within_file pick to its record owner: the chosen
// value into data — except the account_manager reference, whose options are
// match ids (shown by their source_display): the pick re-points
// account_manager_match_id to the chosen match (following a merge one level
// up, like the diff does) and account_manager_id to that match's matched_id
// (NULL for a create, C1 fills it). data never carries the reference.
func applyRecordPick(ctx context.Context, tx *db.Tx, job uuid.UUID, seq int64, field, value string) error {
	if field != "account_manager" {
		if _, err := tx.X.NewQuery(`UPDATE import_records
				SET data = jsonb_set(data, ARRAY[{:field}], to_jsonb({:value}::text))
			WHERE import_job_id = {:job}::uuid AND seq = {:seq}`).
			Bind(dbx.Params{"field": field, "value": value, "job": job, "seq": seq}).
			WithContext(ctx).Execute(); err != nil {
			return err
		}
		return nil
	}
	var dec string
	var matched, mergedInto *uuid.UUID
	err := tx.X.NewQuery(`SELECT decision::text, matched_id, merged_into
		FROM import_matches WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": value}).WithContext(ctx).Row(&dec, &matched, &mergedInto)
	if errors.Is(err, sql.ErrNoRows) {
		return fieldErr("decisions.chosen_value", "oneof",
			"chosen_value must be a match of this import")
	}
	if err != nil {
		return err
	}
	target := value
	if dec == "merge" {
		if mergedInto == nil {
			return fmt.Errorf("handlers: applyRecordPick: merge %s without merged_into", value)
		}
		target = mergedInto.String()
	}
	_, err = tx.X.NewQuery(`UPDATE import_records
			SET account_manager_match_id = {:target}::uuid,
				account_manager_id = (SELECT matched_id FROM import_matches WHERE id = {:target}::uuid)
		WHERE import_job_id = {:job}::uuid AND seq = {:seq}`).
		Bind(dbx.Params{"target": target, "job": job, "seq": seq}).
		WithContext(ctx).Execute()
	return err
}

// applyMatchPick writes a within_file pick to its match owner: the chosen
// value into the attribute the conflict's field maps to (courtesy_emails
// carries a JSON array). The attribute set is read, updated and written back
// whole, so the two value shapes never meet in one SQL CASE.
func applyMatchPick(ctx context.Context, tx *db.Tx, matchID uuid.UUID, field, value string) error {
	key, ok := matchAttrKeys[field]
	if !ok {
		return fieldErr("decisions.chosen_value", "field",
			"unknown match conflict field "+field)
	}
	var stored db.JSONB[map[string]any]
	if err := tx.X.NewQuery(`SELECT attributes FROM import_matches WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": matchID}).WithContext(ctx).Row(&stored); err != nil {
		return err
	}
	attrs := stored.V
	if attrs == nil {
		attrs = map[string]any{}
	}
	if field == "candidate.name" {
		var n struct {
			First string `json:"first_name"`
			Last  string `json:"last_name"`
		}
		if err := json.Unmarshal([]byte(value), &n); err != nil || n.First == "" || n.Last == "" {
			return fieldErr("decisions.chosen_value", "json",
				"chosen_value must be {\"first_name\", \"last_name\"} for candidate.name")
		}
		attrs["first_name"], attrs["last_name"] = n.First, n.Last
	} else if key == "courtesy_emails" {
		var v any
		if err := json.Unmarshal([]byte(value), &v); err != nil || v == nil {
			return fieldErr("decisions.chosen_value", "json",
				"chosen_value must be a JSON array for courtesy_emails")
		}
		attrs[key] = v
	} else {
		attrs[key] = value
	}
	if _, err := tx.X.NewQuery(`UPDATE import_matches
			SET attributes = {:attrs}::jsonb
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"attrs": db.JSONB[map[string]any]{V: attrs}, "id": matchID}).
		WithContext(ctx).Execute(); err != nil {
		return err
	}
	return nil
}

// pickRecord is one record as the recompute loads it.
type pickRecord struct {
	Seq       int64                    `db:"seq"`
	Kind      string                   `db:"kind"`
	TargetID  *uuid.UUID               `db:"target_id"`
	Data      db.JSONB[map[string]any] `db:"data"`
	Expected  db.JSONB[map[string]any] `db:"expected"`
	AMMatchID *uuid.UUID               `db:"account_manager_match_id"`
	AMDec     *string                  `db:"amdec"`
	AMMatched *uuid.UUID               `db:"amid"`
}

// pickMatch is one match as the recompute loads it.
type pickMatch struct {
	ID         uuid.UUID                `db:"id"`
	Entity     string                   `db:"entity"`
	MatchedID  *uuid.UUID               `db:"matched_id"`
	Attributes db.JSONB[map[string]any] `db:"attributes"`
	Expected   db.JSONB[map[string]any] `db:"expected"`
}

// recomputeRecordAM recomputes a record's db_vs_file conflict on the
// account_manager reference against the expected snapshot: the conflict pits
// the database's account manager (the snapshot) against the record's chosen
// match — a create match always conflicts (C1 creates a new entity),
// otherwise the matched ids compare, exactly like the diff's step 5.
func recomputeRecordAM(ctx context.Context, tx *db.Tx, job uuid.UUID, rec pickRecord) error {
	exp := strVal(rec.Expected.V, "account_manager")
	conflicts := rec.AMMatchID != nil && exp != "" &&
		((rec.AMDec != nil && *rec.AMDec == "create") ||
			rec.AMMatched == nil || rec.AMMatched.String() != exp)
	if conflicts {
		return upsertRecordConflict(ctx, tx, job, rec.Seq, rec.Kind, "account_manager", exp, rec.AMMatchID.String())
	}
	return deleteRecordConflict(ctx, tx, job, rec.Seq, "account_manager")
}

// upsertRecordConflict writes the recomputed db_vs_file conflict of a record
// field, respecting the partial unique index on (import_job_id, kind,
// record_seq, field). An unchanged conflict (same values) keeps the user's
// decision, like the diff's carry-over; a refreshed one (different values)
// goes back to the take_file pre-selection. On insert the source rows are the
// record's own (all its rows hold or fed this field); an update keeps the
// stored ones.
func upsertRecordConflict(ctx context.Context, tx *db.Tx, job uuid.UUID, seq int64, kind, field, dbValue, fileValue string) error {
	_, err := tx.X.NewQuery(`INSERT INTO import_conflicts
			(import_job_id, kind, entity, entity_id, record_seq, field, db_value, file_value,
			 source_rows, decision)
		SELECT {:job}::uuid, 'db_vs_file'::conflict_kind, {:kind}::conflict_entity, r.target_id, {:seq},
			{:field}, {:dbv}, {:filev}, r.source_rows, 'take_file'::conflict_decision
		FROM import_records r
		WHERE r.import_job_id = {:job}::uuid AND r.seq = {:seq}
		ON CONFLICT (import_job_id, kind, record_seq, field) WHERE record_seq IS NOT NULL DO UPDATE SET
			db_value = EXCLUDED.db_value,
			file_value = EXCLUDED.file_value,
			entity_id = EXCLUDED.entity_id,
			decision = CASE
				WHEN import_conflicts.db_value IS NOT DISTINCT FROM EXCLUDED.db_value
				 AND import_conflicts.file_value IS NOT DISTINCT FROM EXCLUDED.file_value
				THEN import_conflicts.decision ELSE 'take_file'::conflict_decision END,
			decided_at = CASE
				WHEN import_conflicts.db_value IS NOT DISTINCT FROM EXCLUDED.db_value
				 AND import_conflicts.file_value IS NOT DISTINCT FROM EXCLUDED.file_value
				THEN import_conflicts.decided_at ELSE NULL END`).
		Bind(dbx.Params{"job": job, "kind": kind, "seq": seq, "field": field,
			"dbv": dbValue, "filev": fileValue}).
		WithContext(ctx).Execute()
	if err != nil {
		return fmt.Errorf("handlers: recompute record db_vs_file: %w", err)
	}
	return nil
}

// deleteRecordConflict removes a record's db_vs_file conflict for one field:
// the recomputed after-value no longer disagrees with the expected snapshot.
func deleteRecordConflict(ctx context.Context, tx *db.Tx, job uuid.UUID, seq int64, field string) error {
	_, err := tx.X.NewQuery(`DELETE FROM import_conflicts
		WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file'
		  AND record_seq = {:seq} AND field = {:field}`).
		Bind(dbx.Params{"job": job, "seq": seq, "field": field}).
		WithContext(ctx).Execute()
	if err != nil {
		return fmt.Errorf("handlers: delete record db_vs_file: %w", err)
	}
	return nil
}

// recomputeMatchConflict recomputes a match's db_vs_file conflict for one
// field against the match's expected snapshot, upserting or deleting it. On
// insert the source rows stay empty (the match's participants span several
// records and are not rebuilt here); an update keeps the stored ones.
func recomputeMatchConflict(ctx context.Context, tx *db.Tx, job uuid.UUID, pm pickMatch, field string) error {
	key, ok := matchAttrKeys[field]
	if !ok {
		return fmt.Errorf("handlers: recomputeMatchConflict: unknown field %s", field)
	}
	// A linked client's fee_percentage is never changed by an import (the
	// per-row percentage goes onto the placement, like the diff's step 5
	// exclusion): the recompute never creates one, and the delete below
	// cleans up any stray row.
	if field == "client.fee_percentage" {
		return deleteMatchConflict(ctx, tx, pm.ID, field)
	}
	exp := strVal(pm.Expected.V, field)
	file := strVal(pm.Attributes.V, key)
	same := sameValue(exp, file)
	switch field {
	case "client.courtesy_emails":
		// Both sides are JSON arrays (the snapshot stores the raw jsonb);
		// compare them structurally.
		exp = jsonValText(pm.Expected.V, field)
		file = jsonValText(pm.Attributes.V, key)
		same = sameJSON(exp, file)
	case "client.name", "account_manager.name":
		same = exp == file // spellings compare as exact text
	case "candidate.name":
		// The file side in the diff's own shape (Postgres' jsonb text), so
		// db_value/file_value read like the options.
		file = ""
		if strVal(pm.Attributes.V, "first_name") != "" && strVal(pm.Attributes.V, "last_name") != "" {
			if err := tx.X.NewQuery(`SELECT jsonb_build_object('first_name', {:f}::text,
					'last_name', {:l}::text)::text`).
				Bind(dbx.Params{"f": strVal(pm.Attributes.V, "first_name"),
					"l": strVal(pm.Attributes.V, "last_name")}).
				WithContext(ctx).Row(&file); err != nil {
				return fmt.Errorf("handlers: candidate name value: %w", err)
			}
		}
		same = sameJSON(exp, file)
	}
	if exp != "" && file != "" && !same {
		_, err := tx.X.NewQuery(`INSERT INTO import_conflicts
				(import_job_id, kind, entity, entity_id, import_match_id, field, db_value, file_value,
				 source_rows, decision)
			VALUES ({:job}::uuid, 'db_vs_file'::conflict_kind, {:entity}::conflict_entity, {:mid}::uuid,
				{:id}::uuid, {:field}, {:dbv}, {:filev}, '{}'::int[], 'take_file'::conflict_decision)
			ON CONFLICT (import_match_id, kind, field) WHERE import_match_id IS NOT NULL DO UPDATE SET
				db_value = EXCLUDED.db_value,
				file_value = EXCLUDED.file_value,
				entity_id = EXCLUDED.entity_id,
				decision = CASE
					WHEN import_conflicts.db_value IS NOT DISTINCT FROM EXCLUDED.db_value
					 AND import_conflicts.file_value IS NOT DISTINCT FROM EXCLUDED.file_value
					THEN import_conflicts.decision ELSE 'take_file'::conflict_decision END,
				decided_at = CASE
					WHEN import_conflicts.db_value IS NOT DISTINCT FROM EXCLUDED.db_value
					 AND import_conflicts.file_value IS NOT DISTINCT FROM EXCLUDED.file_value
					THEN import_conflicts.decided_at ELSE NULL END`).
			Bind(dbx.Params{"job": job, "entity": pm.Entity, "mid": pm.MatchedID,
				"id": pm.ID, "field": field, "dbv": exp, "filev": file}).
			WithContext(ctx).Execute()
		if err != nil {
			return fmt.Errorf("handlers: recompute match db_vs_file: %w", err)
		}
		return nil
	}
	return deleteMatchConflict(ctx, tx, pm.ID, field)
}

// deleteMatchConflict removes a match's db_vs_file conflict for one field:
// the recomputed after-value no longer disagrees with the expected snapshot.
func deleteMatchConflict(ctx context.Context, tx *db.Tx, matchID uuid.UUID, field string) error {
	if _, err := tx.X.NewQuery(`DELETE FROM import_conflicts
			WHERE import_match_id = {:id}::uuid AND kind = 'db_vs_file' AND field = {:field}`).
		Bind(dbx.Params{"id": matchID, "field": field}).
		WithContext(ctx).Execute(); err != nil {
		return fmt.Errorf("handlers: delete match db_vs_file: %w", err)
	}
	return nil
}

// recheckRecord is one record as the re-check loads it.
type recheckRecord struct {
	Seq              int64                    `db:"seq"`
	Kind             string                   `db:"kind"`
	Data             db.JSONB[map[string]any] `db:"data"`
	Expected         db.JSONB[map[string]any] `db:"expected"`
	ClientMatchID    *uuid.UUID               `db:"client_match_id"`
	ClientDecision   *string                  `db:"cdec"`
	ClientMatched    *uuid.UUID               `db:"cid"`
	CandidateMatchID *uuid.UUID               `db:"candidate_match_id"`
	CandidateDec     *string                  `db:"kdec"`
	CandidateMatched *uuid.UUID               `db:"kid"`
	AMMatchID        *uuid.UUID               `db:"account_manager_match_id"`
	AMDec            *string                  `db:"amdec"`
	AMMatched        *uuid.UUID               `db:"amid"`
}

// recheckConflict is one db_vs_file conflict of the re-check.
type recheckConflict struct {
	RecordSeq int64   `db:"record_seq"`
	Field     string  `db:"field"`
	Decision  *string `db:"decision"`
	DbValue   *string `db:"db_value"`
}

// recheckRecords re-runs the post-commit check (the design's step 6) for the
// affected records: the values after the commit go through pipeline.Check and a
// record that would break a rule gets its blocked_reason, the rest get it
// cleared.
func recheckRecords(ctx context.Context, tx *db.Tx, job uuid.UUID, seqs []int64) error {
	if len(seqs) == 0 {
		return nil
	}
	var recs []recheckRecord
	if err := tx.X.NewQuery(`SELECT r.seq, r.kind::text AS kind, r.data, r.expected,
			r.client_match_id, r.candidate_match_id, r.account_manager_match_id,
			cm.decision::text AS cdec, cm.matched_id AS cid,
			km.decision::text AS kdec, km.matched_id AS kid,
			am.decision::text AS amdec, am.matched_id AS amid
		FROM import_records r
		LEFT JOIN import_matches cm ON cm.id = r.client_match_id
		LEFT JOIN import_matches km ON km.id = r.candidate_match_id
		LEFT JOIN import_matches am ON am.id = r.account_manager_match_id
		WHERE r.import_job_id = {:job}::uuid AND r.seq = ANY({:seqs}::bigint[])`).
		Bind(dbx.Params{"job": job, "seqs": seqs}).WithContext(ctx).All(&recs); err != nil {
		return fmt.Errorf("handlers: load recheck records: %w", err)
	}
	var conflicts []recheckConflict
	if err := tx.X.NewQuery(`SELECT record_seq, field, decision::text AS decision, db_value
		FROM import_conflicts
		WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file'
		  AND record_seq = ANY({:seqs}::bigint[])`).
		Bind(dbx.Params{"job": job, "seqs": seqs}).WithContext(ctx).All(&conflicts); err != nil {
		return fmt.Errorf("handlers: load recheck conflicts: %w", err)
	}
	bySeq := map[int64][]recheckConflict{}
	for _, c := range conflicts {
		bySeq[c.RecordSeq] = append(bySeq[c.RecordSeq], c)
	}

	blockedSeqs := []int64{}
	blockedReasons := []string{}
	clearSeqs := []int64{}
	for _, r := range recs {
		reason := pipeline.Check(recordAfter(r, bySeq[r.Seq]), r.Kind)
		if reason != "" {
			blockedSeqs = append(blockedSeqs, r.Seq)
			blockedReasons = append(blockedReasons, reason)
		} else {
			clearSeqs = append(clearSeqs, r.Seq)
		}
	}
	if len(blockedSeqs) > 0 {
		if _, err := tx.SQL.ExecContext(ctx, `UPDATE import_records r
			SET blocked_reason = v.reason
			FROM (SELECT unnest($1::bigint[]) AS seq, unnest($2::text[]) AS reason) v
			WHERE r.import_job_id = $3 AND r.seq = v.seq`,
			blockedSeqs, blockedReasons, job); err != nil {
			return fmt.Errorf("handlers: write blocked reasons: %w", err)
		}
	}
	if len(clearSeqs) > 0 {
		if _, err := tx.SQL.ExecContext(ctx, `UPDATE import_records
			SET blocked_reason = NULL
			WHERE import_job_id = $1 AND seq = ANY($2::bigint[])`,
			job, clearSeqs); err != nil {
			return fmt.Errorf("handlers: clear blocked reasons: %w", err)
		}
	}
	return nil
}

// recordAfter assembles one record's values after the commit for the
// re-check: the file values from the merged data, the database values from
// the record's expected snapshot where the file is empty (the snapshot is
// what the commit compares against, NULLs included), and each db_vs_file
// conflict's decision applied on top — keep_db takes the database value.
// References carry the resolved id, or "create" when a create match will fill
// them in; keep_db on the account_manager reference pins account_manager_id
// to the database's account manager (diff.afterValues, the reference here,
// leaves that case out — the T12 re-check handles it).
func recordAfter(r recheckRecord, conflicts []recheckConflict) map[string]string {
	data := r.Data.V
	exp := r.Expected.V
	byField := map[string]recheckConflict{}
	for _, c := range conflicts {
		byField[c.Field] = c
	}

	after := map[string]string{}
	setRef := func(dec *string, matched *uuid.UUID, key string) {
		switch {
		case dec != nil && *dec == "create":
			after[key] = "create"
		case matched != nil:
			after[key] = matched.String()
		}
	}
	setRef(r.ClientDecision, r.ClientMatched, "client_id")
	setRef(r.CandidateDec, r.CandidateMatched, "candidate_id")
	setRef(r.AMDec, r.AMMatched, "account_manager_id")
	// keep_db on the account_manager reference: the commit leaves the
	// database's account manager in place.
	if c, ok := byField["account_manager"]; ok &&
		c.Decision != nil && *c.Decision == "keep_db" && c.DbValue != nil {
		after["account_manager_id"] = *c.DbValue
		after["account_manager_id"+dbMarker] = "1"
	}

	fields := []string{}
	if r.Kind == "placement" {
		after["placement.signed_at"] = firstNonEmptyStr(
			strVal(data, "placement.signed_at"), strVal(exp, "placement.signed_at"))
		fields = []string{"placement.start_date", "placement.end_date",
			"placement.ral", "placement.fee_percentage"}
	} else {
		fields = []string{"subscription.amount", "subscription.renewal_day",
			"subscription.cancelled_at"}
	}
	for _, field := range fields {
		if c, ok := byField[field]; ok && c.Decision != nil && *c.Decision == "keep_db" {
			// The user keeps the database value.
			after[field] = derefStr(c.DbValue)
			after[field+dbMarker] = "1"
			continue
		}
		switch file := strVal(data, field); {
		case file != "":
			after[field] = file
		default:
			// The file is empty: the database value stays (a fill).
			if dbv := strVal(exp, field); dbv != "" {
				after[field] = dbv
				after[field+dbMarker] = "1"
			}
		}
	}
	return after
}

// dbMarker marks an after-map value that came from the database (the same
// convention pipeline.Check reads).
const dbMarker = "@db"

// strVal reads one key of a decoded jsonb object as a string ("" when absent
// or not a string, NULLs included).
func strVal(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

// jsonValText renders one key of a decoded jsonb object as compact JSON text
// ("" when absent or null) — for values like courtesy_emails' arrays.
func jsonValText(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// derefStr is a *string or "".
func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// firstNonEmptyStr returns a unless it is empty, then b.
func firstNonEmptyStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// sameValue compares two canonical values: decimals numerically (a database
// "30000.00" equals a file "30000", like the diff's step 5), everything else
// as exact text (dates are ISO, booleans "true"/"false").
func sameValue(a, b string) bool {
	da, ea := decimal.NewFromString(a)
	dbv, eb := decimal.NewFromString(b)
	if ea == nil && eb == nil {
		return da.Equal(dbv)
	}
	return a == b
}

// canonicalEqual compares two JSON-decoded values by their canonical JSON
// encoding: encoding/json sorts map keys recursively, so two values marshal
// to the same bytes exactly when they are structurally equal (key order and
// spacing ignored). nil and empty maps are NOT equal here ("null" vs "{}") —
// a caller that treats them as equal must normalize before comparing. Values
// json.Marshal rejects (channels, funcs — impossible in decoded JSON) compare
// unequal.
func canonicalEqual(a, b any) bool {
	ab, err := json.Marshal(a)
	if err != nil {
		return false
	}
	bb, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return bytes.Equal(ab, bb)
}

// sameJSON compares two JSON texts structurally (key order and spacing
// ignored).
func sameJSON(a, b string) bool {
	if a == b {
		return true
	}
	var va, vb any
	if json.Unmarshal([]byte(a), &va) != nil || json.Unmarshal([]byte(b), &vb) != nil {
		return false
	}
	return canonicalEqual(va, vb)
}

// captureConflictsDecided reports the decisions the user applied in one PUT
// (best effort).
func (h importHandlers) captureConflictsDecided(ctx context.Context, job uuid.UUID, takeFile, keepDB int) {
	if h.tel == nil || takeFile+keepDB == 0 {
		return
	}
	var distinct, session *string
	if err := h.db.X.NewQuery(`SELECT posthog_distinct_id, posthog_session_id
		FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": job}).WithContext(ctx).Row(&distinct, &session); err != nil {
		return
	}
	telCtx := ctx
	if distinct != nil && *distinct != "" {
		sessionID := ""
		if session != nil {
			sessionID = *session
		}
		telCtx = telemetry.WithImport(ctx, *distinct, sessionID)
	}
	h.tel.Capture(telCtx, "import_conflicts_decided", map[string]any{
		"import_job_id": job.String(),
		"take_file":     takeFile,
		"keep_db":       keepDB,
	})
}

// reopenMatches answers POST /imports/:id/reopen-matches: only from
// awaiting_commit, and only while the commit has written nothing at all — no
// committed record, no applied match, no create match whose entity C1 already
// created. It deletes the records (their conflicts cascade with them), the
// match-owned conflicts, the matches' snapshots and flags, and moves the
// import back to awaiting_matches with a matches_ready notification, all in
// one transaction.
func (h importHandlers) reopenMatches(c *echo.Context) error {
	id, err := parseID(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()

	err = h.db.WithTx(ctx, func(tx *db.Tx) error {
		var current, fileName string
		if err := tx.X.NewQuery(`SELECT status::text, file_name
				FROM import_jobs WHERE id = {:id}::uuid FOR UPDATE`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&current, &fileName); err != nil {
			return err
		}
		if current != string(pipeline.StatusAwaitingCommit) {
			return wrongState(pipeline.Status(current))
		}
		var committed, applied, created int
		if err := tx.X.NewQuery(`SELECT
				(SELECT count(*) FROM import_records
					WHERE import_job_id = {:job}::uuid AND committed_at IS NOT NULL)::int,
				(SELECT count(*) FROM import_matches
					WHERE import_job_id = {:job}::uuid AND applied_at IS NOT NULL)::int,
				(SELECT count(*) FROM import_matches
					WHERE import_job_id = {:job}::uuid
					  AND decision = 'create' AND matched_id IS NOT NULL)::int`).
			Bind(dbx.Params{"job": id}).WithContext(ctx).
			Row(&committed, &applied, &created); err != nil {
			return err
		}
		var wrote []string
		if committed > 0 {
			wrote = append(wrote, "a record is already committed")
		}
		if applied > 0 {
			wrote = append(wrote, "a match's attributes were already applied")
		}
		if created > 0 {
			wrote = append(wrote, "an entity was already created by the commit")
		}
		if len(wrote) > 0 {
			return &apperr.Error{
				Status:  http.StatusConflict,
				Code:    "commit_started",
				Message: "the commit already wrote something: reopening is refused",
				Details: wrote,
			}
		}
		// The match-owned conflicts first: the records' own ones cascade
		// with the records (the composite foreign key).
		if _, err := tx.X.NewQuery(`DELETE FROM import_conflicts
				WHERE import_job_id = {:job}::uuid AND record_seq IS NULL`).
			Bind(dbx.Params{"job": id}).WithContext(ctx).Execute(); err != nil {
			return err
		}
		if _, err := tx.X.NewQuery(`DELETE FROM import_records WHERE import_job_id = {:job}::uuid`).
			Bind(dbx.Params{"job": id}).WithContext(ctx).Execute(); err != nil {
			return err
		}
		if _, err := tx.X.NewQuery(`UPDATE import_matches
				SET expected = NULL, applied_at = NULL, stale = false
			WHERE import_job_id = {:job}::uuid`).
			Bind(dbx.Params{"job": id}).WithContext(ctx).Execute(); err != nil {
			return err
		}
		if err := pipeline.Transition(ctx, tx, id,
			[]pipeline.Status{pipeline.StatusAwaitingCommit}, pipeline.StatusAwaitingMatches); err != nil {
			return err
		}
		jobID := id
		_, err := events.Notify(ctx, tx, events.Notification{
			Kind:        "matches_ready",
			ImportJobID: &jobID,
			Title:       "Matches reopened: " + fileName,
			Payload:     map[string]any{},
		})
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
	return c.JSON(http.StatusAccepted, map[string]any{"id": id, "status": string(pipeline.StatusAwaitingMatches)})
}

// commit answers POST /imports/:id/commit: only in awaiting_commit. It moves
// the import to commit_queued by CAS (which clears the error), enqueues
// CommitArgs in the same transaction and captures import_conflicts_decided
// with the final decision counts.
func (h importHandlers) commit(c *echo.Context) error {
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
	if j.Status != string(pipeline.StatusAwaitingCommit) {
		return wrongState(pipeline.Status(j.Status))
	}

	err = h.db.WithTx(ctx, func(tx *db.Tx) error {
		var current string
		if err := tx.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid FOR UPDATE`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&current); err != nil {
			return err
		}
		if current != string(pipeline.StatusAwaitingCommit) {
			return wrongState(pipeline.Status(current))
		}
		if err := pipeline.Transition(ctx, tx, id,
			[]pipeline.Status{pipeline.StatusAwaitingCommit}, pipeline.StatusCommitQueued); err != nil {
			return err
		}
		return h.commitJob(ctx, tx, id)
	})
	var wrong pipeline.ErrWrongState
	switch {
	case errors.As(err, &wrong):
		return wrongState(wrong.Current)
	case errors.Is(err, sql.ErrNoRows):
		return apperr.NotFound("import not found")
	case errors.Is(err, pipeline.ErrStageJobDuplicate):
		return stageConflict("commit")
	case err != nil:
		return err
	}

	if h.tel != nil {
		var takeFile, keepDB int
		if err := h.db.X.NewQuery(`SELECT
				count(*) FILTER (WHERE decision = 'take_file')::int,
				count(*) FILTER (WHERE decision = 'keep_db')::int
			FROM import_conflicts
			WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file'`).
			Bind(dbx.Params{"job": id}).WithContext(ctx).Row(&takeFile, &keepDB); err == nil {
			telCtx := ctx
			if j.DistinctID != "" {
				telCtx = telemetry.WithImport(ctx, j.DistinctID, j.SessionID)
			}
			h.tel.Capture(telCtx, "import_conflicts_decided", map[string]any{
				"import_job_id": id.String(),
				"take_file":     takeFile,
				"keep_db":       keepDB,
			})
		}
	}
	return c.JSON(http.StatusAccepted, map[string]any{"id": id, "status": string(pipeline.StatusCommitQueued)})
}
