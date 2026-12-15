// C1 of the commit stage (design doc): re-check the create decisions, create
// the entities, re-derive the record ids from the match ids, apply the match
// fills and conflicts. Four steps, each its own short idempotent transaction
// (the re-checks are read-only), each resumable:
//
//  1. both re-checks, only for create matches with matched_id IS NULL — a set
//     matched_id means this import's own earlier C1 created the entity, so a
//     resumed run doesn't mistake its own creates for someone else's. A
//     missing required attribute or an exact normalized match that now exists
//     (another import created it after this one's resolve step) sends the
//     import back to awaiting_matches with those matches reset to pending;
//  2. create inserts in batches of 1,000 matches;
//  3. re-derive the ids of every uncommitted record from its match ids,
//     unconditionally, in batches of 10,000 — the match ids are the single
//     source of truth (a review pick that changed the account manager always
//     wins);
//  4. apply the fills and take_file conflicts in batches of 1,000 matches,
//     only for matches with something to apply and no applied_at, skipping
//     (as stale) any whose linked entity changed since the diff.
package pipeline

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/db"
	"gyver/internal/events"
)

// errSentBack reports C1 sent the import back to awaiting_matches: the job is
// done (no retry).
var errSentBack = errors.New("commit: sent back to awaiting_matches")

// badMatch is one create match the re-checks flagged: reason is what it
// failed, found the entity another import created for its key (nil for a
// missing attribute).
type badMatch struct {
	ID        uuid.UUID `db:"id"`
	Reason    string    `db:"reason"`
	FoundID   *uuid.UUID
	FoundName *string
}

// recheckSQL finds the offending create matches (matched_id IS NULL):
// missing required attributes (clients need a fee percentage, candidates both
// names and a main role; the account manager's name is its source display) or
// an exact normalized match that now exists.
const recheckSQL = `
SELECT m.id, 'the client fee percentage is missing' AS reason,
	NULL::uuid AS found_id, NULL::text AS found_name
FROM import_matches m
WHERE m.import_job_id = {:job}::uuid AND m.entity = 'client'
  AND m.decision = 'create' AND m.matched_id IS NULL
  AND coalesce(m.attributes->>'fee_percentage', '') = ''
UNION ALL
SELECT m.id, 'the candidate first/last name or main role is missing', NULL, NULL
FROM import_matches m
WHERE m.import_job_id = {:job}::uuid AND m.entity = 'candidate'
  AND m.decision = 'create' AND m.matched_id IS NULL
  AND (coalesce(m.attributes->>'first_name', '') = ''
	OR coalesce(m.attributes->>'last_name', '') = ''
	OR coalesce(m.attributes->>'main_role', '') = '')
UNION ALL
SELECT m.id, 'an identical client already exists', c.id, c.name
FROM import_matches m
JOIN clients c ON norm_company(c.name) = m.source_key
WHERE m.import_job_id = {:job}::uuid AND m.entity = 'client'
  AND m.decision = 'create' AND m.matched_id IS NULL
UNION ALL
SELECT m.id, 'an identical candidate already exists', c.id,
	c.first_name || ' ' || c.last_name
FROM import_matches m
JOIN candidates c ON c.name_key = m.source_key
WHERE m.import_job_id = {:job}::uuid AND m.entity = 'candidate'
  AND m.decision = 'create' AND m.matched_id IS NULL
UNION ALL
SELECT m.id, 'an identical account manager already exists', a.id, a.name
FROM import_matches m
JOIN account_managers a ON norm_am(a.name) = m.source_key
WHERE m.import_job_id = {:job}::uuid AND m.entity = 'account_manager'
  AND m.decision = 'create' AND m.matched_id IS NULL`

// sendBackSQL resets the flagged matches to pending, the new entity on top of
// the suggestions (a match flagged for a missing attribute keeps its old
// suggestions).
const sendBackSQL = `UPDATE import_matches m SET
	decision = 'pending', decided_at = NULL, matched_id = NULL,
	suggestions = CASE WHEN v.found_id IS NOT NULL THEN
		jsonb_build_array(jsonb_build_object(
			'id', v.found_id, 'name', v.found_name, 'score', 1)) || COALESCE(m.suggestions, '[]'::jsonb)
		ELSE COALESCE(m.suggestions, '[]'::jsonb) END
	FROM (SELECT unnest({:ids}::uuid[]) AS id, unnest({:fids}::uuid[]) AS found_id,
		unnest({:fnames}::text[]) AS found_name) v
	WHERE m.id = v.id`

// c1 runs the four steps. It returns the create matches the per-match
// fallback could not create (listed in the report) and errSentBack when the
// import went back to awaiting_matches.
func c1(ctx context.Context, deps CommitDeps, id uuid.UUID) ([]createFailure, error) {
	// Step 1: both re-checks (read-only), before the first insert of this
	// run. Only one import commits at a time, so within a run no other
	// import can create a matching entity in between.
	bad, err := recheck(ctx, deps.DB, id)
	if err != nil {
		return nil, err
	}
	if len(bad) > 0 {
		return nil, deps.sendBack(ctx, id, bad)
	}

	// Step 2: the create inserts.
	failures, err := createEntities(ctx, deps, id)
	if err != nil {
		return failures, err
	}

	// Step 3: re-derive the record ids from the match ids, unconditionally.
	if err := rederive(ctx, deps, id); err != nil {
		return failures, err
	}

	// Step 4: the match fills and conflicts (their stale flags are read by
	// C3).
	return failures, applyMatches(ctx, deps, id)
}

// recheck runs the two re-checks in one read-only query.
func recheck(ctx context.Context, d *db.DB, id uuid.UUID) ([]badMatch, error) {
	var bad []badMatch
	if err := d.X.NewQuery(recheckSQL).Bind(dbx.Params{"job": id}).WithContext(ctx).All(&bad); err != nil {
		return nil, fmt.Errorf("commit: recheck create matches of %s: %w", id, err)
	}
	return bad, nil
}

// sendBack moves the import back to awaiting_matches: the offending matches
// reset to pending (decided_at cleared), the created entities of a resumed
// run kept with their matches' decision/matched_id, and the uncommitted
// records, conflicts and snapshots deleted so the next diff rebuilds them.
// On a first run that is exactly the reopen-matches cleanup; on a resumed run
// the only difference is the created entities and their matches stay.
func (deps CommitDeps) sendBack(ctx context.Context, id uuid.UUID, bad []badMatch) error {
	ids := make([]uuid.UUID, len(bad))
	fids := make([]*uuid.UUID, len(bad))
	fnames := make([]*string, len(bad))
	for i, b := range bad {
		ids[i] = b.ID
		fids[i] = b.FoundID
		fnames[i] = b.FoundName
	}
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		// The match-owned conflicts first: the records' own ones cascade with
		// the records (the composite foreign key).
		if _, err := tx.X.NewQuery(`DELETE FROM import_conflicts
			WHERE import_job_id = {:job}::uuid AND record_seq IS NULL`).
			Bind(dbx.Params{"job": id}).WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("commit: send-back conflicts of %s: %w", id, err)
		}
		// The uncommitted records (and their conflicts with them). On a
		// send-back no record has been committed and no fill applied, because
		// C1 step 4 and C2 only start after all creates.
		if _, err := tx.X.NewQuery(`DELETE FROM import_records
			WHERE import_job_id = {:job}::uuid AND committed_at IS NULL`).
			Bind(dbx.Params{"job": id}).WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("commit: send-back records of %s: %w", id, err)
		}
		// The snapshots and flags.
		if _, err := tx.X.NewQuery(`UPDATE import_matches
			SET expected = NULL, applied_at = NULL, stale = false
			WHERE import_job_id = {:job}::uuid`).
			Bind(dbx.Params{"job": id}).WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("commit: send-back snapshots of %s: %w", id, err)
		}
		// The flagged matches back to pending, the new entity on top.
		if _, err := tx.X.NewQuery(sendBackSQL).
			Bind(dbx.Params{"job": id, "ids": ids, "fids": fids, "fnames": fnames}).
			WithContext(ctx).Execute(); err != nil {
			return fmt.Errorf("commit: send-back matches of %s: %w", id, err)
		}
		// The error is cleared by the transition (any forward state).
		if err := Transition(ctx, tx, id,
			[]Status{StatusCommitQueued, StatusCommitting},
			StatusAwaitingMatches); err != nil {
			return fmt.Errorf("commit: send-back transition of %s: %w", id, err)
		}
		var fileName string
		if err := tx.X.NewQuery(`SELECT file_name FROM import_jobs WHERE id = {:id}::uuid`).
			Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&fileName); err != nil {
			return fmt.Errorf("commit: send-back file name of %s: %w", id, err)
		}
		jobID := id
		if _, err := events.Notify(ctx, tx, events.Notification{
			Kind:        "matches_ready",
			ImportJobID: &jobID,
			Title:       "Matches need review again: " + fileName,
			Payload: map[string]any{
				"matches": len(bad), "reason": bad[0].Reason,
			},
		}); err != nil {
			return fmt.Errorf("commit: send-back notification: %w", err)
		}
		return deps.complete(ctx, tx)
	})
	if err != nil {
		return fmt.Errorf("commit: send-back %s: %w", id, err)
	}
	return errSentBack
}

// createEntitiesSQL inserts one entity per create match and sets the match's
// matched_id in the same statement (the pairing is deterministic: the entity
// id is generated per batch row). The batch cursor rides on the match id, so
// a resumed run skips the matches this import's earlier C1 already created.
const createClientsSQL = `WITH batch AS (
	SELECT id AS match_id, COALESCE(nullif(attributes->>'name', ''), source_display) AS name,
		attributes->>'fee_percentage' AS fee
	FROM import_matches
	WHERE import_job_id = {:job}::uuid AND entity = 'client'
	  AND decision = 'create' AND matched_id IS NULL
	  AND (CASE WHEN {:redo}::bool THEN id = ANY({:ids}::uuid[]) ELSE id > {:last}::uuid END)
	ORDER BY id LIMIT {:limit}
), pairs AS (
	SELECT match_id, uuidv7() AS entity_id, name, fee FROM batch
), ins AS (
	INSERT INTO clients (id, name, fee_percentage)
	SELECT entity_id, name, fee::numeric FROM pairs
), upd AS (
	UPDATE import_matches m SET matched_id = p.entity_id
	FROM pairs p WHERE m.id = p.match_id
	RETURNING 1)
SELECT count(*)::int AS n,
	COALESCE((SELECT match_id FROM pairs ORDER BY match_id DESC LIMIT 1), {:last}::uuid) AS last
	FROM pairs`

const createCandidatesSQL = `WITH batch AS (
	SELECT id AS match_id,
		attributes->>'first_name' AS first, attributes->>'last_name' AS last,
		attributes->>'birth_date' AS birth, attributes->>'nationality' AS nationality,
		attributes->>'main_role' AS main_role
	FROM import_matches
	WHERE import_job_id = {:job}::uuid AND entity = 'candidate'
	  AND decision = 'create' AND matched_id IS NULL
	  AND (CASE WHEN {:redo}::bool THEN id = ANY({:ids}::uuid[]) ELSE id > {:last}::uuid END)
	ORDER BY id LIMIT {:limit}
), pairs AS (
	SELECT match_id, uuidv7() AS entity_id, first, last, birth, nationality, main_role FROM batch
), ins AS (
	INSERT INTO candidates (id, first_name, last_name, birth_date, nationality, main_role)
	SELECT entity_id, first, last, nullif(birth, '')::date,
		nullif(nationality, ''), nullif(main_role, '')
	FROM pairs
), upd AS (
	UPDATE import_matches m SET matched_id = p.entity_id
	FROM pairs p WHERE m.id = p.match_id
	RETURNING 1)
SELECT count(*)::int AS n,
	COALESCE((SELECT match_id FROM pairs ORDER BY match_id DESC LIMIT 1), {:last}::uuid) AS last
	FROM pairs`

// An account manager's email is nullable and unique when present: if two
// create matches of this import carry the same modal email, neither keeps it
// (nobody can tell which one it belongs to).
const createAccountManagersSQL = `WITH batch AS (
	SELECT id AS match_id, COALESCE(nullif(attributes->>'name', ''), source_display) AS name,
		coalesce(attributes->>'email', '') AS email
	FROM import_matches
	WHERE import_job_id = {:job}::uuid AND entity = 'account_manager'
	  AND decision = 'create' AND matched_id IS NULL
	  AND (CASE WHEN {:redo}::bool THEN id = ANY({:ids}::uuid[]) ELSE id > {:last}::uuid END)
	ORDER BY id LIMIT {:limit}
), pairs AS (
	SELECT match_id, uuidv7() AS entity_id, name, email FROM batch
), ins AS (
	INSERT INTO account_managers (id, name, email)
	SELECT entity_id, name,
		CASE WHEN email = '' THEN NULL
			WHEN EXISTS (SELECT 1 FROM import_matches m2
				WHERE m2.import_job_id = {:job}::uuid AND m2.entity = 'account_manager'
				  AND m2.decision = 'create' AND m2.id <> match_id
				  AND lower(coalesce(m2.attributes->>'email', '')) = lower(email))
			THEN NULL
			ELSE lower(email) END
	FROM pairs
), upd AS (
	UPDATE import_matches m SET matched_id = p.entity_id
	FROM pairs p WHERE m.id = p.match_id
	RETURNING 1)
SELECT count(*)::int AS n,
	COALESCE((SELECT match_id FROM pairs ORDER BY match_id DESC LIMIT 1), {:last}::uuid) AS last
	FROM pairs`

// createFailure is one create match the per-match fallback could not create;
// it is listed in the job report (created_failed) and its records end blocked
// in C2 (the re-derive leaves their reference NULL, the upsert fails with a
// constraint error, the one-record fallback blocks them).
type createFailure struct {
	MatchID uuid.UUID `json:"match_id"`
	Entity  string    `json:"entity"`
	Error   string    `json:"error"`
}

// createFallbackCodes are the SQLSTATEs the one-match redo handles: the
// constraint class plus the cast class (a bad attribute string failing
// ::numeric / ::date) and the numeric-range class.
var createFallbackCodes = map[string]bool{
	"23502": true, // not_null_violation
	"23503": true, // foreign_key_violation
	"23505": true, // unique_violation
	"23514": true, // check_violation
	"22P02": true, // invalid_text_representation (cast)
	"22003": true, // numeric_value_out_of_range
}

func isCreateFallbackErr(err error) bool {
	return err != nil && createFallbackCodes[db.PgCode(err)]
}

// createEntities inserts the create matches' entities in batches of 1,000.
// On a constraint- or cast-class error the failed batch is redone one match
// at a time, in one new transaction with a savepoint per match; a match that
// still fails is skipped and reported (the import keeps moving), any other
// error goes back to River with the batch untouched.
func createEntities(ctx context.Context, deps CommitDeps, id uuid.UUID) ([]createFailure, error) {
	var failures []createFailure
	// A slice, not a map: deterministic order (clients first, like resolve).
	// The hook fires after each entity's batches — how a test simulates a
	// run that failed after some create batches.
	for _, e := range []struct {
		entity string
		stmt   string
	}{
		{"client", createClientsSQL},
		{"candidate", createCandidatesSQL},
		{"account_manager", createAccountManagersSQL},
	} {
		last := uuid.Nil
		for {
			ok, err := stillCommitting(ctx, deps.DB, id)
			if err != nil {
				return failures, err
			}
			if !ok {
				return failures, nil // cancelled: the created entities stay (like on cancel)
			}
			var n int
			err = deps.DB.WithTx(ctx, func(tx *db.Tx) error {
				if err := setLocalTimeouts(ctx, tx); err != nil {
					return err
				}
				if err := tx.X.NewQuery(e.stmt).
					Bind(dbx.Params{"job": id, "last": last, "ids": []uuid.UUID{},
						"redo": false, "limit": deps.Pipeline.orDefaults().CreateBatch}).
					WithContext(ctx).Row(&n, &last); err != nil {
					return fmt.Errorf("commit: create %ss of %s: %w", e.entity, id, err)
				}
				return nil
			})
			if isCreateFallbackErr(err) {
				// The batch is rolled back; redo it one match at a time.
				var batchFailures []createFailure
				var processed int
				batchFailures, processed, last, err = redoCreates(ctx, deps, id, e.entity, e.stmt, last)
				failures = append(failures, batchFailures...)
				if err != nil {
					return failures, err
				}
				if processed < deps.Pipeline.orDefaults().CreateBatch {
					break
				}
				continue
			}
			if err != nil {
				return failures, err
			}
			if n < deps.Pipeline.orDefaults().CreateBatch {
				break
			}
		}
		if deps.Hook != nil {
			if err := deps.Hook("create_" + e.entity); err != nil {
				return failures, err
			}
		}
	}
	return failures, nil
}

// redoCreates redoes one failed create batch one match at a time, in ONE new
// transaction, with a savepoint around each match. A match that still fails
// is skipped (it stays an uncreated create match) and reported; the others
// are created. It returns the failures, how many matches the batch held
// (created + failed — the loop's batch-size check), and the advanced cursor.
func redoCreates(ctx context.Context, deps CommitDeps, id uuid.UUID, entity, stmt string, last uuid.UUID) ([]createFailure, int, uuid.UUID, error) {
	var failures []createFailure
	processed := 0
	newLast := last
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		if err := setLocalTimeouts(ctx, tx); err != nil {
			return err
		}
		// The failed batch's matches, exactly as the batch statement selected
		// them (the failed tx rolled back, so nothing changed).
		var ids []uuid.UUID
		if err := tx.X.NewQuery(`SELECT COALESCE(array_agg(id), '{}'::uuid[])
			FROM (SELECT id FROM import_matches
				WHERE import_job_id = {:job}::uuid AND entity = {:entity}::match_entity
				  AND decision = 'create' AND matched_id IS NULL AND id > {:last}::uuid
				ORDER BY id LIMIT {:limit}) s`).
			Bind(dbx.Params{"job": id, "entity": entity, "last": last, "limit": deps.Pipeline.orDefaults().CreateBatch}).
			WithContext(ctx).Row(&ids); err != nil {
			return fmt.Errorf("commit: redo create batch of %s: %w", id, err)
		}
		for _, mid := range ids {
			processed++
			newLast = mid
			if _, err := tx.SQL.ExecContext(ctx, `SAVEPOINT c2_match`); err != nil {
				return fmt.Errorf("commit: savepoint of %s: %w", id, err)
			}
			var n int
			err := tx.X.NewQuery(stmt).
				Bind(dbx.Params{"job": id, "last": last, "ids": []uuid.UUID{mid},
					"redo": true, "limit": 1}).
				WithContext(ctx).Row(&n, &newLast)
			switch {
			case isCreateFallbackErr(err):
				if _, rb := tx.SQL.ExecContext(ctx, `ROLLBACK TO SAVEPOINT c2_match`); rb != nil {
					return fmt.Errorf("commit: rollback savepoint of %s: %w", id, rb)
				}
				newLast = mid
				failures = append(failures, createFailure{
					MatchID: mid, Entity: entity, Error: constraintReason(err),
				})
			case err != nil:
				return err
			default:
				if _, err := tx.SQL.ExecContext(ctx, `RELEASE SAVEPOINT c2_match`); err != nil {
					return fmt.Errorf("commit: release savepoint of %s: %w", id, err)
				}
			}
		}
		return nil
	})
	if err != nil {
		return failures, processed, newLast, err
	}
	return failures, processed, newLast, nil
}

// rederiveSQL re-derives every uncommitted record's reference ids from its
// match ids: unconditional, so the match ids are the source of truth.
const rederiveSQL = `WITH batch AS (
	SELECT seq FROM import_records
	WHERE import_job_id = {:job}::uuid AND committed_at IS NULL AND seq > {:last}
	ORDER BY seq LIMIT {:limit}
), upd AS (
	UPDATE import_records r SET
		client_id = cm.matched_id,
		candidate_id = km.matched_id,
		account_manager_id = am.matched_id
	FROM batch b
	JOIN import_records rr ON rr.import_job_id = {:job}::uuid AND rr.seq = b.seq
	LEFT JOIN import_matches cm ON cm.id = rr.client_match_id
	LEFT JOIN import_matches km ON km.id = rr.candidate_match_id
	LEFT JOIN import_matches am ON am.id = rr.account_manager_match_id
	WHERE r.import_job_id = {:job}::uuid AND r.seq = b.seq
)
SELECT count(*)::int AS n, COALESCE(max(seq), 0) AS last FROM batch`

// rederive re-derives the ids in batches of 10,000 records.
func rederive(ctx context.Context, deps CommitDeps, id uuid.UUID) error {
	last := int64(0)
	for {
		ok, err := stillCommitting(ctx, deps.DB, id)
		if err != nil {
			return err
		}
		if !ok {
			return nil // cancelled
		}
		var n int
		err = deps.DB.WithTx(ctx, func(tx *db.Tx) error {
			if err := setLocalTimeouts(ctx, tx); err != nil {
				return err
			}
			if err := tx.X.NewQuery(rederiveSQL).
				Bind(dbx.Params{"job": id, "last": last, "limit": rederiveBatch}).
				WithContext(ctx).Row(&n, &last); err != nil {
				return fmt.Errorf("commit: rederive ids of %s: %w", id, err)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if n < rederiveBatch {
			return nil
		}
	}
}

// The match-apply statements (step 4). Each: select the link matches with
// something to apply (a fill or a take_file) and no applied_at, lock their
// entity rows ordered by match id, mark the ones whose entity changed since
// the diff as stale (C3 hands them to the re-diff), apply the rest and set
// applied_at. A linked client's merged fee_percentage is informational only
// and is never applied. A name is never a fill (the entity always has one):
// only a take_file on its name conflict renames the entity.

const applyClientsSelect = `WITH batch AS (
	SELECT m.id AS match_id, m.matched_id, m.attributes, m.expected
	FROM import_matches m
	WHERE m.import_job_id = {:job}::uuid AND m.entity = 'client'
	  AND m.decision = 'link' AND m.matched_id IS NOT NULL
	  AND m.applied_at IS NULL AND m.expected IS NOT NULL AND m.id > {:last}::uuid
	  AND (
		(m.attributes ? 'courtesy_emails'
			AND coalesce(m.expected->>'client.courtesy_emails', '') = '')
		OR (m.attributes ? 'requires_po'
			AND coalesce(m.expected->>'client.requires_po', '') = '')
		OR EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = m.id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file'
			AND c.field IN ('client.courtesy_emails', 'client.requires_po', 'client.name'))
	  )
	ORDER BY m.id LIMIT {:limit}
), locked AS (
	SELECT b.match_id, b.matched_id, b.attributes, b.expected,
		jsonb_build_object(
			'client.fee_percentage', c.fee_percentage::text,
			'client.courtesy_emails', c.billing_config->'courtesy_emails',
			'client.requires_po', c.billing_config->>'requires_po',
			'client.name', c.name) AS snap
	FROM batch b
	JOIN clients c ON c.id = b.matched_id
	FOR UPDATE OF c
), stale AS (
	UPDATE import_matches mm SET stale = true
	FROM locked l
	WHERE mm.id = l.match_id AND l.snap IS DISTINCT FROM l.expected
	RETURNING mm.id
), good AS (
	SELECT l.match_id, l.matched_id, l.attributes,
		EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = l.match_id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file' AND c.field = 'client.courtesy_emails') AS tf_courtesy,
		EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = l.match_id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file' AND c.field = 'client.requires_po') AS tf_po,
		EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = l.match_id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file' AND c.field = 'client.name') AS tf_name
	FROM locked l
	WHERE NOT EXISTS (SELECT 1 FROM stale s WHERE s.id = l.match_id)
), upd AS (
	UPDATE clients c SET
		name = CASE WHEN g.tf_name THEN g.attributes->>'name' ELSE c.name END,
		billing_config = c.billing_config
		|| CASE WHEN (g.attributes ? 'courtesy_emails'
				AND coalesce(c.billing_config->>'courtesy_emails', '') = '')
			OR g.tf_courtesy
			THEN jsonb_build_object('courtesy_emails', g.attributes->'courtesy_emails')
			ELSE '{}'::jsonb END
		|| CASE WHEN (g.attributes ? 'requires_po'
				AND coalesce(c.billing_config->>'requires_po', '') = '')
			OR g.tf_po
			THEN jsonb_build_object('requires_po', (g.attributes->>'requires_po')::bool)
			ELSE '{}'::jsonb END
	FROM good g
	WHERE c.id = g.matched_id
	RETURNING 1
), mark AS (
	UPDATE import_matches mm SET applied_at = now()
	FROM good g WHERE mm.id = g.match_id
	RETURNING 1)
SELECT (SELECT count(*) FROM upd)::int +
	(SELECT count(*) FROM stale)::int AS n,
	COALESCE((SELECT match_id FROM locked ORDER BY match_id DESC LIMIT 1), {:last}::uuid) AS last`

const applyCandidatesSelect = `WITH batch AS (
	SELECT m.id AS match_id, m.matched_id, m.attributes, m.expected
	FROM import_matches m
	WHERE m.import_job_id = {:job}::uuid AND m.entity = 'candidate'
	  AND m.decision = 'link' AND m.matched_id IS NOT NULL
	  AND m.applied_at IS NULL AND m.expected IS NOT NULL AND m.id > {:last}::uuid
	  AND (
		(m.attributes ? 'birth_date' AND m.expected->>'candidate.birth_date' IS NULL)
		OR (m.attributes ? 'nationality' AND m.expected->>'candidate.nationality' IS NULL)
		OR (m.attributes ? 'main_role' AND m.expected->>'candidate.main_role' IS NULL)
		OR EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = m.id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file'
			AND c.field IN ('candidate.birth_date', 'candidate.nationality', 'candidate.main_role',
				'candidate.name'))
	  )
	ORDER BY m.id LIMIT {:limit}
), locked AS (
	SELECT b.match_id, b.matched_id, b.attributes, b.expected,
		jsonb_build_object(
			'candidate.birth_date', c.birth_date::text,
			'candidate.nationality', c.nationality,
			'candidate.main_role', c.main_role,
			'candidate.name', jsonb_build_object('first_name', c.first_name,
				'last_name', c.last_name)::text) AS snap
	FROM batch b
	JOIN candidates c ON c.id = b.matched_id
	FOR UPDATE OF c
), stale AS (
	UPDATE import_matches mm SET stale = true
	FROM locked l
	WHERE mm.id = l.match_id AND l.snap IS DISTINCT FROM l.expected
	RETURNING mm.id
), good AS (
	SELECT l.match_id, l.matched_id, l.attributes,
		EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = l.match_id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file' AND c.field = 'candidate.birth_date') AS tf_birth,
		EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = l.match_id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file' AND c.field = 'candidate.nationality') AS tf_nat,
		EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = l.match_id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file' AND c.field = 'candidate.main_role') AS tf_role,
		EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = l.match_id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file' AND c.field = 'candidate.name') AS tf_name
	FROM locked l
	WHERE NOT EXISTS (SELECT 1 FROM stale s WHERE s.id = l.match_id)
), upd AS (
	UPDATE candidates c SET
		first_name = CASE WHEN g.tf_name THEN g.attributes->>'first_name' ELSE c.first_name END,
		last_name = CASE WHEN g.tf_name THEN g.attributes->>'last_name' ELSE c.last_name END,
		birth_date = CASE WHEN (g.attributes ? 'birth_date' AND c.birth_date IS NULL)
			OR g.tf_birth
			THEN nullif(g.attributes->>'birth_date', '')::date ELSE c.birth_date END,
		nationality = CASE WHEN (g.attributes ? 'nationality' AND c.nationality IS NULL)
			OR g.tf_nat
			THEN nullif(g.attributes->>'nationality', '') ELSE c.nationality END,
		main_role = CASE WHEN (g.attributes ? 'main_role' AND c.main_role IS NULL) OR g.tf_role
			THEN nullif(g.attributes->>'main_role', '') ELSE c.main_role END
	FROM good g
	WHERE c.id = g.matched_id
	RETURNING 1
), mark AS (
	UPDATE import_matches mm SET applied_at = now()
	FROM good g WHERE mm.id = g.match_id
	RETURNING 1)
SELECT (SELECT count(*) FROM upd)::int +
	(SELECT count(*) FROM stale)::int AS n,
	COALESCE((SELECT match_id FROM locked ORDER BY match_id DESC LIMIT 1), {:last}::uuid) AS last`

const applyAccountManagersSelect = `WITH batch AS (
	SELECT m.id AS match_id, m.matched_id, m.attributes, m.expected
	FROM import_matches m
	WHERE m.import_job_id = {:job}::uuid AND m.entity = 'account_manager'
	  AND m.decision = 'link' AND m.matched_id IS NOT NULL
	  AND m.applied_at IS NULL AND m.expected IS NOT NULL AND m.id > {:last}::uuid
	  AND (
		(m.attributes ? 'email' AND m.expected->>'account_manager.email' IS NULL)
		OR EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = m.id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file' AND c.field IN ('account_manager.email', 'account_manager.name'))
	  )
	ORDER BY m.id LIMIT {:limit}
), locked AS (
	SELECT b.match_id, b.matched_id, b.attributes, b.expected,
		jsonb_build_object('account_manager.email', c.email,
			'account_manager.name', c.name) AS snap
	FROM batch b
	JOIN account_managers c ON c.id = b.matched_id
	FOR UPDATE OF c
), stale AS (
	UPDATE import_matches mm SET stale = true
	FROM locked l
	WHERE mm.id = l.match_id AND l.snap IS DISTINCT FROM l.expected
	RETURNING mm.id
), good AS (
	SELECT l.match_id, l.matched_id, l.attributes,
		EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = l.match_id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file' AND c.field = 'account_manager.email') AS tf_email,
		EXISTS (SELECT 1 FROM import_conflicts c
			WHERE c.import_match_id = l.match_id AND c.kind = 'db_vs_file'
			AND c.decision = 'take_file' AND c.field = 'account_manager.name') AS tf_name
	FROM locked l
	WHERE NOT EXISTS (SELECT 1 FROM stale s WHERE s.id = l.match_id)
), upd AS (
	UPDATE account_managers c SET
		name = CASE WHEN g.tf_name THEN g.attributes->>'name' ELSE c.name END,
		email = CASE WHEN (g.attributes ? 'email' AND c.email IS NULL) OR g.tf_email
			THEN lower(g.attributes->>'email') ELSE c.email END
	FROM good g
	WHERE c.id = g.matched_id
	RETURNING 1
), mark AS (
	UPDATE import_matches mm SET applied_at = now()
	FROM good g WHERE mm.id = g.match_id
	RETURNING 1)
SELECT (SELECT count(*) FROM upd)::int +
	(SELECT count(*) FROM stale)::int AS n,
	COALESCE((SELECT match_id FROM locked ORDER BY match_id DESC LIMIT 1), {:last}::uuid) AS last`

// applyMatches applies the fills and conflicts in batches of 1,000 matches,
// per entity (deterministic order). Stale matches are marked on
// import_matches; C3 counts them.
func applyMatches(ctx context.Context, deps CommitDeps, id uuid.UUID) error {
	for _, e := range []struct {
		entity string
		stmt   string
	}{
		{"client", applyClientsSelect},
		{"candidate", applyCandidatesSelect},
		{"account_manager", applyAccountManagersSelect},
	} {
		last := uuid.Nil
		for {
			ok, err := stillCommitting(ctx, deps.DB, id)
			if err != nil {
				return err
			}
			if !ok {
				return nil // cancelled
			}
			var n int
			err = deps.DB.WithTx(ctx, func(tx *db.Tx) error {
				if err := setLocalTimeouts(ctx, tx); err != nil {
					return err
				}
				if err := tx.X.NewQuery(e.stmt).
					Bind(dbx.Params{"job": id, "last": last, "limit": deps.Pipeline.orDefaults().ApplyBatch}).
					WithContext(ctx).Row(&n, &last); err != nil {
					return fmt.Errorf("commit: apply %s matches of %s: %w", e.entity, id, err)
				}
				return nil
			})
			if err != nil {
				return err
			}
			if n < deps.Pipeline.orDefaults().ApplyBatch {
				break
			}
		}
	}
	return nil
}
