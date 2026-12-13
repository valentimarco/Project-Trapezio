// The resolve stage (design doc, Stage 4): match the staged rows against the
// business tables. Set-based over distinct keys, never over rows — 1M rows
// with 300 distinct client names mean 300 decisions, not 1M.
//
// Keys are the NAME-ONLY normalizations of migration 00001 (norm_company,
// norm_person, norm_am), computed on the fly over the ready staged rows
// (valid or needs_review — error and skipped rows contribute nothing). Birth
// dates and emails are attributes checked after the name match, never part of
// the key. One transaction inserts one import_matches row per distinct key
// (source_display the most frequent spelling, variants every spelling,
// row_count the rows), computes the suggestions with one statement per entity
// (CROSS JOIN LATERAL top-5 by similarity under
// pg_trgm.similarity_threshold = 0.3, served by the GIN trigram indexes of
// migration 00002; in-file similar keys join through the temp distinct-keys
// table), pre-selects the decision — exact name gives link (candidates only
// when the birth dates are equal or both missing; a matching account-manager
// email wins whatever the name), no suggestions gives create, everything else
// stays pending —, prefills a create client's attributes.fee_percentage, and
// moves the import to awaiting_matches with the matches_ready notification in
// the same transaction. Duplicates and conflicts are diff's business (T11).
//
// Suggestions shape (review UI): [{"id": <entity id>, "name": <name>,
// "score": <similarity>}] for database suggestions, plus in-file ones as
// {"id": null, "name": <other key's spelling>, "score": <similarity>,
// "in_file_match_id": <the other import_matches id>} — the merge target a
// review decision resolves by match id. At most 5 entries per match, best
// score first.
package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/db"
	"gyver/internal/events"
	"gyver/internal/telemetry"
)

// StageResolve is the FailTerminal stage name of the resolve job.
const StageResolve = "resolve"

// simThreshold is the pg_trgm.similarity_threshold every suggestion query of
// this transaction runs under: the design's 0.3.
const simThreshold = "0.3"

// ResolveDeps is what the stage needs. Complete completes the resolve job itself
// (river.JobCompleteTx) and CancelJobs cancels the import's outstanding River
// jobs on a terminal failure; both are functions so RunResolve stays testable
// without a River client.
type ResolveDeps struct {
	DB       *db.DB
	Pipeline Config
	Tel      *telemetry.Client

	// CancelJobs cancels the import's outstanding River jobs in the same
	// transaction as a terminal failure (importer.CancelImportJobs).
	CancelJobs CancelJobs
	// Complete completes the resolve job (river.JobCompleteTx).
	Complete func(ctx context.Context, tx *db.Tx) error
	// IsFinalAttempt is true when the job is on its last attempt: a failure
	// then ends the stage through FailTerminal instead of retrying
	// (River retries every earlier failure).
	IsFinalAttempt bool
}

// RunResolve drives one import through the resolve stage. It returns nil once the
// import is awaiting_matches or the stage failed terminally; a returned error
// means the bookkeeping itself failed (River retries it).
func RunResolve(ctx context.Context, deps ResolveDeps, importJobID uuid.UUID) error {
	// The import must still be resolving. A retried attempt after the final
	// transaction committed (import already awaiting_matches), a cancel, or a
	// gone import land here: nothing to do, nothing to touch.
	status, err := resolveStatusOf(ctx, deps.DB, importJobID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // the import is gone
	}
	if err != nil {
		return err
	}
	if status != string(StatusResolving) {
		return nil
	}

	start := time.Now()
	counts, err := resolveTx(ctx, deps, importJobID)
	var wrong ErrWrongState
	if errors.As(err, &wrong) {
		// The import left resolving while the transaction ran (cancelled):
		// nothing was written.
		return nil
	}
	if err != nil {
		return deps.fail(ctx, importJobID, err)
	}

	resolveCapture(ctx, deps, importJobID, counts, start)
	return nil
}

// resolveTx does the whole stage in one transaction: the inserts, the
// suggestions and pre-selection, the transition and the notification. It
// returns the per-(entity, decision) counts of what it wrote.
// resolveTx moves the import from resolving to awaiting_matches and returns
// the match counts by entity and decision. The counts map is open-keyed by
// design (entity and decision names come back from the database as enum
// text) and job-scoped to this one goroutine: it feeds one notification and
// one telemetry event, then dies.
func resolveTx(ctx context.Context, deps ResolveDeps, importJobID uuid.UUID) (map[string]map[string]int, error) {
	var counts map[string]map[string]int
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		// The trigram threshold is per transaction: every % of this tx
		// (database suggestions and in-file ones alike) runs at 0.3.
		if _, err := tx.SQL.ExecContext(ctx,
			`SET LOCAL pg_trgm.similarity_threshold = `+simThreshold); err != nil {
			return fmt.Errorf("resolve: set similarity threshold: %w", err)
		}
		// Resume is recompute: a prior attempt of this stage rolled back
		// atomically, so this finds nothing in normal operation — the delete
		// only turns a manual rerun in 'resolving' into a clean recompute.
		if _, err := tx.SQL.ExecContext(ctx,
			`DELETE FROM import_matches WHERE import_job_id = $1`, importJobID); err != nil {
			return fmt.Errorf("resolve: clear matches of %s: %w", importJobID, err)
		}

		for _, stmt := range []string{insertClientsSQL, insertCandidatesSQL, insertAccountManagersSQL} {
			if _, err := tx.X.NewQuery(stmt).
				Bind(dbx.Params{"job": importJobID}).WithContext(ctx).Execute(); err != nil {
				return fmt.Errorf("resolve: insert match keys: %w", err)
			}
		}

		// The distinct keys of this import in a temp table with a trigram
		// index: the in-file suggestions join through it without rescanning
		// the matches per key. Dropped at commit.
		if _, err := tx.SQL.ExecContext(ctx, createKeysTableSQL, importJobID); err != nil {
			return fmt.Errorf("resolve: temp keys table: %w", err)
		}
		if _, err := tx.SQL.ExecContext(ctx,
			`CREATE INDEX resolve_keys_trgm_idx ON resolve_keys USING gin (source_key gin_trgm_ops)`); err != nil {
			return fmt.Errorf("resolve: temp keys index: %w", err)
		}
		if _, err := tx.SQL.ExecContext(ctx, `ANALYZE resolve_keys`); err != nil {
			return fmt.Errorf("resolve: analyze temp keys: %w", err)
		}

		// The per-key modal values the pre-selection needs (fees, names, birth
		// date, email), keyed by (entity, key) with a unique index so every
		// match row reaches its values through an index probe — never a
		// re-scan. Built by one statement per entity over the ready rows.
		if _, err := tx.SQL.ExecContext(ctx, createModalsTableSQL); err != nil {
			return fmt.Errorf("resolve: temp modals table: %w", err)
		}
		for _, stmt := range []string{modalClientsSQL, modalCandidatesSQL, modalAccountManagersSQL} {
			if _, err := tx.X.NewQuery(stmt).
				Bind(dbx.Params{"job": importJobID}).WithContext(ctx).Execute(); err != nil {
				return fmt.Errorf("resolve: temp modals: %w", err)
			}
		}
		if _, err := tx.SQL.ExecContext(ctx,
			`CREATE UNIQUE INDEX resolve_modals_key_idx ON resolve_modals (entity, key)`); err != nil {
			return fmt.Errorf("resolve: temp modals index: %w", err)
		}
		if _, err := tx.SQL.ExecContext(ctx, `ANALYZE resolve_modals`); err != nil {
			return fmt.Errorf("resolve: analyze temp modals: %w", err)
		}

		for _, stmt := range []string{updateClientsSQL, updateCandidatesSQL, updateAccountManagersSQL} {
			if _, err := tx.X.NewQuery(stmt).
				Bind(dbx.Params{"job": importJobID}).WithContext(ctx).Execute(); err != nil {
				return fmt.Errorf("resolve: preselect matches: %w", err)
			}
		}

		type bucket struct {
			Entity   string `db:"entity"`
			Decision string `db:"decision"`
			N        int    `db:"n"`
		}
		var buckets []bucket
		if err := tx.X.NewQuery(`SELECT entity::text AS entity, decision::text AS decision,
			count(*)::int AS n
			FROM import_matches WHERE import_job_id = {:job}::uuid GROUP BY 1, 2`).
			Bind(dbx.Params{"job": importJobID}).WithContext(ctx).All(&buckets); err != nil {
			return fmt.Errorf("resolve: count matches: %w", err)
		}
		counts = map[string]map[string]int{}
		for _, b := range buckets {
			if counts[b.Entity] == nil {
				counts[b.Entity] = map[string]int{}
			}
			counts[b.Entity][b.Decision] += b.N
		}

		if err := Transition(ctx, tx, importJobID,
			[]Status{StatusResolving}, StatusAwaitingMatches); err != nil {
			return fmt.Errorf("resolve: enter awaiting_matches: %w", err)
		}
		if _, err := events.Notify(ctx, tx, events.Notification{
			Kind:        "matches_ready",
			ImportJobID: &importJobID,
			Title:       "Matches ready for review",
			Payload: map[string]any{
				"clients":          totalOf(counts, "client"),
				"candidates":       totalOf(counts, "candidate"),
				"account_managers": totalOf(counts, "account_manager"),
			},
		}); err != nil {
			return fmt.Errorf("resolve: matches_ready notification: %w", err)
		}

		if deps.Complete != nil {
			if err := deps.Complete(ctx, tx); err != nil {
				return fmt.Errorf("resolve: complete resolve job: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return counts, nil
}

// totalOf sums a match entity's decisions.
func totalOf(counts map[string]map[string]int, entity string) int {
	n := 0
	for _, c := range counts[entity] {
		n += c
	}
	return n
}

func resolveStatusOf(ctx context.Context, d *db.DB, id uuid.UUID) (string, error) {
	var status string
	err := d.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("resolve: load import %s: %w", id, err)
	}
	return status, err
}

// fail applies the terminal rule (failed + notification + cancel outstanding
// jobs) on the job's FINAL attempt and reports nil so River does not retry a
// finished failure; on an earlier attempt the raw error goes back to River for
// the retry. A cancelled context never terminal-fails the import: the
// bookkeeping runs on a detached context so a shutdown-time error still writes
// its state.
func (deps ResolveDeps) fail(ctx context.Context, importJobID uuid.UUID, cause error) error {
	if !deps.IsFinalAttempt {
		return cause
	}
	if errors.Is(cause, context.Canceled) {
		ctx = context.WithoutCancel(ctx)
	}
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		return FailTerminal(ctx, tx, importJobID, StageResolve, cause, deps.CancelJobs, deps.failCapture())
	})
	if err != nil {
		return fmt.Errorf("resolve: terminal failure for %s: %w", importJobID, err)
	}
	return nil
}

// failCapture is the optional import_failed resolveCapture handed to FailTerminal
// (nil without a telemetry client).
func (deps ResolveDeps) failCapture() Capture {
	if deps.Tel == nil {
		return nil
	}
	return func(ctx context.Context, id uuid.UUID, stage string, cause error) {
		deps.Tel.Capture(ctx, "import_failed", map[string]any{
			"import_job_id": id.String(),
			"stage":         stage,
		})
	}
}

// resolveCapture reports the funnel counters after the commit.
func resolveCapture(ctx context.Context, deps ResolveDeps, importJobID uuid.UUID, counts map[string]map[string]int, start time.Time) {
	if deps.Tel == nil {
		return
	}
	links, creates, merges := 0, 0, 0
	for _, byDecision := range counts {
		links += byDecision["link"]
		creates += byDecision["create"]
		merges += byDecision["merge"]
	}
	deps.Tel.Capture(ctx, "import_resolved", map[string]any{
		"import_job_id": importJobID.String(),
		"links":         links,
		"creates":       creates,
		"merges":        merges,
		"duration_ms":   time.Since(start).Milliseconds(),
	})
}

// The shared skeleton of the per-entity INSERT: the ready rows (valid or
// needs_review) spell their keys through the norm_* functions, one
// import_matches row per distinct key with the most frequent spelling as
// source_display (ties: lexicographically smallest), every distinct spelling
// as variants and the contributing rows as row_count.
//
// spell holds the ready rows' (key, spelling) pairs — NULL or empty keys are
// dropped, so a blank name contributes to no match.

const insertClientsSQL = `
INSERT INTO import_matches (import_job_id, entity, source_key, source_display, variants, row_count)
WITH spell AS (
	SELECT norm_company(r.data->>'client.name') AS key,
	       r.data->>'client.name' AS spelling
	FROM staged_rows r
	WHERE r.import_job_id = {:job}::uuid
	  AND r.status IN ('valid', 'needs_review')
	  AND coalesce(r.data->>'client.name', '') <> ''
),
counts AS (SELECT key, spelling, count(*)::int AS n FROM spell GROUP BY key, spelling),
modal AS (SELECT DISTINCT ON (key) key, spelling FROM counts ORDER BY key, n DESC, spelling),
keys AS (SELECT key, count(*)::int AS row_count,
	array_agg(DISTINCT spelling ORDER BY spelling) AS variants
	FROM spell GROUP BY key)
SELECT {:job}::uuid, 'client', keys.key, modal.spelling, keys.variants, keys.row_count
FROM keys JOIN modal USING (key)
WHERE keys.key <> ''`

// Candidates only count rows with BOTH names (a row without either contributes
// to no candidate match; it still belongs to its client match); the spelling
// is the file's "First Last".
const insertCandidatesSQL = `
INSERT INTO import_matches (import_job_id, entity, source_key, source_display, variants, row_count)
WITH spell AS (
	SELECT norm_person(r.data->>'candidate.first_name', r.data->>'candidate.last_name') AS key,
	       (r.data->>'candidate.first_name') || ' ' || (r.data->>'candidate.last_name') AS spelling
	FROM staged_rows r
	WHERE r.import_job_id = {:job}::uuid
	  AND r.status IN ('valid', 'needs_review')
	  AND coalesce(r.data->>'candidate.first_name', '') <> ''
	  AND coalesce(r.data->>'candidate.last_name', '') <> ''
),
counts AS (SELECT key, spelling, count(*)::int AS n FROM spell GROUP BY key, spelling),
modal AS (SELECT DISTINCT ON (key) key, spelling FROM counts ORDER BY key, n DESC, spelling),
keys AS (SELECT key, count(*)::int AS row_count,
	array_agg(DISTINCT spelling ORDER BY spelling) AS variants
	FROM spell GROUP BY key)
SELECT {:job}::uuid, 'candidate', keys.key, modal.spelling, keys.variants, keys.row_count
FROM keys JOIN modal USING (key)
WHERE keys.key <> ''`

const insertAccountManagersSQL = `
INSERT INTO import_matches (import_job_id, entity, source_key, source_display, variants, row_count)
WITH spell AS (
	SELECT norm_am(r.data->>'account_manager.name') AS key,
	       r.data->>'account_manager.name' AS spelling
	FROM staged_rows r
	WHERE r.import_job_id = {:job}::uuid
	  AND r.status IN ('valid', 'needs_review')
	  AND coalesce(r.data->>'account_manager.name', '') <> ''
),
counts AS (SELECT key, spelling, count(*)::int AS n FROM spell GROUP BY key, spelling),
modal AS (SELECT DISTINCT ON (key) key, spelling FROM counts ORDER BY key, n DESC, spelling),
keys AS (SELECT key, count(*)::int AS row_count,
	array_agg(DISTINCT spelling ORDER BY spelling) AS variants
	FROM spell GROUP BY key)
SELECT {:job}::uuid, 'account_manager', keys.key, modal.spelling, keys.variants, keys.row_count
FROM keys JOIN modal USING (key)
WHERE keys.key <> ''`

// The temp distinct-keys table the in-file suggestions join through. The
// trigram index is created right after, before the modal statements.
const createKeysTableSQL = `
CREATE TEMP TABLE resolve_keys ON COMMIT DROP AS
SELECT id, entity::text AS entity, source_key, source_display
FROM import_matches WHERE import_job_id = $1`

// The temp modals table: per (entity, key), the modal (most frequent, ties:
// lexicographically smallest) values the pre-selection and prefill read, all
// canonical already (dates ISO, fees two-decimal strings, emails lowercased).
// Rows whose key no match holds are harmless extras. The unique index is
// created right after, before the UPDATE statements.
const createModalsTableSQL = `
CREATE TEMP TABLE resolve_modals (
	entity text NOT NULL,
	key   text NOT NULL,
	cfee  text,
	pfee  text,
	cfirst text,
	clast  text,
	cbirth text,
	aemail text
) ON COMMIT DROP`

// Clients: the modal client.fee_percentage, else the modal
// placement.fee_percentage. The regex guard keeps text-parser values out of
// the numeric cast; a value that never parses cleanly leaves the prefill
// absent (POST /diff then refuses until the user sets it).
const modalClientsSQL = `
INSERT INTO resolve_modals (entity, key, cfee, pfee)
WITH cfee_modal AS MATERIALIZED (
	SELECT DISTINCT ON (key) key, (fee::numeric)::numeric(5,2)::text AS fee
	FROM (
		SELECT norm_company(r.data->>'client.name') AS key,
		       r.data->>'client.fee_percentage' AS fee,
		       count(*)::int AS n
		FROM staged_rows r
		WHERE r.import_job_id = {:job}::uuid
		  AND r.status IN ('valid', 'needs_review')
		  AND coalesce(r.data->>'client.name', '') <> ''
		  AND r.data->>'client.fee_percentage' ~ '^[0-9]{1,3}(\.[0-9]{1,6})?$'
		GROUP BY key, fee
	) q
	ORDER BY key, n DESC, fee
),
pfee_modal AS MATERIALIZED (
	SELECT DISTINCT ON (key) key, (fee::numeric)::numeric(5,2)::text AS fee
	FROM (
		SELECT norm_company(r.data->>'client.name') AS key,
		       r.data->>'placement.fee_percentage' AS fee,
		       count(*)::int AS n
		FROM staged_rows r
		WHERE r.import_job_id = {:job}::uuid
		  AND r.status IN ('valid', 'needs_review')
		  AND coalesce(r.data->>'client.name', '') <> ''
		  AND r.data->>'placement.fee_percentage' ~ '^[0-9]{1,3}(\.[0-9]{1,6})?$'
		GROUP BY key, fee
	) q
	ORDER BY key, n DESC, fee
)
SELECT 'client', key, cfee_modal.fee, pfee_modal.fee
FROM cfee_modal FULL JOIN pfee_modal USING (key)`

// Candidates: the modal first name, last name and birth date. Only rows with
// BOTH names count (they are the rows that built the keys); the birth modal
// only weighs non-empty dates, so a match without any birth date reads NULL.
const modalCandidatesSQL = `
INSERT INTO resolve_modals (entity, key, cfirst, clast, cbirth)
WITH first_modal AS MATERIALIZED (
	SELECT DISTINCT ON (key) key, first FROM (
		SELECT norm_person(r.data->>'candidate.first_name', r.data->>'candidate.last_name') AS key,
		       r.data->>'candidate.first_name' AS first,
		       count(*)::int AS n
		FROM staged_rows r
		WHERE r.import_job_id = {:job}::uuid
		  AND r.status IN ('valid', 'needs_review')
		  AND coalesce(r.data->>'candidate.first_name', '') <> ''
		  AND coalesce(r.data->>'candidate.last_name', '') <> ''
		GROUP BY key, first
	) q
	ORDER BY key, n DESC, first
),
last_modal AS MATERIALIZED (
	SELECT DISTINCT ON (key) key, last FROM (
		SELECT norm_person(r.data->>'candidate.first_name', r.data->>'candidate.last_name') AS key,
		       r.data->>'candidate.last_name' AS last,
		       count(*)::int AS n
		FROM staged_rows r
		WHERE r.import_job_id = {:job}::uuid
		  AND r.status IN ('valid', 'needs_review')
		  AND coalesce(r.data->>'candidate.first_name', '') <> ''
		  AND coalesce(r.data->>'candidate.last_name', '') <> ''
		GROUP BY key, last
	) q
	ORDER BY key, n DESC, last
),
birth_modal AS MATERIALIZED (
	SELECT DISTINCT ON (key) key, birth FROM (
		SELECT norm_person(r.data->>'candidate.first_name', r.data->>'candidate.last_name') AS key,
		       r.data->>'candidate.birth_date' AS birth,
		       count(*)::int AS n
		FROM staged_rows r
		WHERE r.import_job_id = {:job}::uuid
		  AND r.status IN ('valid', 'needs_review')
		  AND coalesce(r.data->>'candidate.first_name', '') <> ''
		  AND coalesce(r.data->>'candidate.last_name', '') <> ''
		  AND coalesce(r.data->>'candidate.birth_date', '') <> ''
		GROUP BY key, birth
	) q
	ORDER BY key, n DESC, birth
)
SELECT 'candidate', key, first_modal.first, last_modal.last, birth_modal.birth
FROM first_modal
FULL JOIN last_modal USING (key)
FULL JOIN birth_modal USING (key)`

// Account managers: the modal email, lowercased (the file's value is the
// parsed address, or the first of a parsed list).
const modalAccountManagersSQL = `
INSERT INTO resolve_modals (entity, key, aemail)
WITH email_modal AS MATERIALIZED (
	SELECT DISTINCT ON (key) key, lower(email) AS email FROM (
		SELECT norm_am(r.data->>'account_manager.name') AS key,
		       CASE WHEN jsonb_typeof(r.data->'account_manager.email') = 'array'
		            THEN r.data->'account_manager.email'->>0
		            ELSE r.data->>'account_manager.email' END AS email,
		       count(*)::int AS n
		FROM staged_rows r
		WHERE r.import_job_id = {:job}::uuid
		  AND r.status IN ('valid', 'needs_review')
		  AND coalesce(r.data->>'account_manager.name', '') <> ''
		  AND coalesce(CASE WHEN jsonb_typeof(r.data->'account_manager.email') = 'array'
		                    THEN r.data->'account_manager.email'->>0
		                    ELSE r.data->>'account_manager.email' END, '') <> ''
		GROUP BY key, email
	) q
	ORDER BY key, n DESC, email
)
SELECT 'account_manager', key, email FROM email_modal`

// The shared skeleton of the per-entity UPDATE: suggestions = database
// suggestions (CROSS JOIN LATERAL top-5 by similarity, % at the tx's 0.3
// threshold, served by the entity's GIN trigram index) merged with in-file
// suggestions (top-5 similar keys of the same import, by way of the temp
// resolve_keys GIN index), capped at 5 best-scoring entries; the pre-selection
// per the design; attributes per entity from the temp modals. Every LATERAL is
// LEFT-joined: an empty suggestion set must not drop the match.
//
// sug.list is jsonb or NULL (no suggestions at all).

const updateClientsSQL = `
UPDATE import_matches m SET
	suggestions = COALESCE(sel.list, '[]'::jsonb),
	decision = sel.dec::match_decision,
	matched_id = sel.mid,
	attributes = COALESCE(sel.attrs, '{}'::jsonb)
FROM (
	SELECT k.id, sug.list, exact.id AS mid,
		CASE
			WHEN exact.id IS NOT NULL THEN 'link'
			WHEN COALESCE(sug.list, '[]'::jsonb) = '[]'::jsonb THEN 'create'
			ELSE 'pending'
		END AS dec,
		CASE
			WHEN exact.id IS NULL
			 AND COALESCE(sug.list, '[]'::jsonb) = '[]'::jsonb
			 AND COALESCE(rm.cfee, rm.pfee) IS NOT NULL
			THEN jsonb_build_object('fee_percentage', COALESCE(rm.cfee, rm.pfee))
		END AS attrs
	FROM resolve_keys k
	LEFT JOIN resolve_modals rm ON rm.entity = k.entity AND rm.key = k.source_key
	LEFT JOIN LATERAL (
		SELECT c.id FROM clients c
		WHERE norm_company(c.name) = k.source_key
		LIMIT 1
	) exact ON true
	LEFT JOIN LATERAL (
		SELECT jsonb_agg(
			jsonb_build_object('id', t.eid, 'name', t.name, 'score', t.sc)
			|| CASE WHEN t.other IS NOT NULL
				THEN jsonb_build_object('in_file_match_id', t.other)
				ELSE '{}'::jsonb END
			ORDER BY t.sc DESC, t.name) AS list
		FROM (
			SELECT e.eid, e.name, e.sc, e.other,
				row_number() OVER (ORDER BY e.sc DESC, e.name) AS rn
			FROM (
				SELECT f.cid AS eid, f.name AS name, f.score AS sc, NULL::uuid AS other
				FROM (
					SELECT c.id AS cid, c.name AS name,
						similarity(norm_company(c.name), k.source_key) AS score
					FROM clients c
					WHERE norm_company(c.name) % k.source_key
					ORDER BY score DESC, name ASC
					LIMIT 5
				) f
				UNION ALL
				SELECT NULL::uuid, o.source_display AS name,
					similarity(o.source_key, k.source_key) AS sc, o.id AS other
				FROM resolve_keys o
				WHERE o.entity = k.entity AND o.id <> k.id
				  AND o.source_key % k.source_key
			) e
		) t
		WHERE t.rn <= 5
	) sug ON true
	WHERE k.entity = 'client'
) sel
WHERE m.id = sel.id`

// Candidates: an exact name pre-selects link ONLY when the birth dates are
// equal or both missing (either side alone, or a difference, stays pending
// with the existing candidate on top of the suggestions); a create candidate
// gets the most frequent first and last name spellings as attributes.
const updateCandidatesSQL = `
UPDATE import_matches m SET
	suggestions = COALESCE(sel.list, '[]'::jsonb),
	decision = sel.dec::match_decision,
	matched_id = sel.mid,
	attributes = COALESCE(sel.attrs, '{}'::jsonb)
FROM (
	SELECT k.id, sug.list,
		CASE
			WHEN exact.id IS NOT NULL AND exact.bd IS NOT DISTINCT FROM rm.cbirth THEN 'link'
			WHEN exact.id IS NOT NULL THEN 'pending'
			WHEN COALESCE(sug.list, '[]'::jsonb) = '[]'::jsonb THEN 'create'
			ELSE 'pending'
		END AS dec,
		CASE
			WHEN exact.id IS NOT NULL AND exact.bd IS NOT DISTINCT FROM rm.cbirth THEN exact.id
		END AS mid,
		CASE
			WHEN exact.id IS NULL AND COALESCE(sug.list, '[]'::jsonb) = '[]'::jsonb
			THEN jsonb_build_object('first_name', rm.cfirst, 'last_name', rm.clast)
		END AS attrs
	FROM resolve_keys k
	LEFT JOIN resolve_modals rm ON rm.entity = k.entity AND rm.key = k.source_key
	LEFT JOIN LATERAL (
		SELECT c.id, c.birth_date::text AS bd
		FROM candidates c
		WHERE c.name_key = k.source_key
		LIMIT 1
	) exact ON true
	LEFT JOIN LATERAL (
		SELECT jsonb_agg(
			jsonb_build_object('id', t.eid, 'name', t.name, 'score', t.sc)
			|| CASE WHEN t.other IS NOT NULL
				THEN jsonb_build_object('in_file_match_id', t.other)
				ELSE '{}'::jsonb END
			ORDER BY t.sc DESC, t.name) AS list
		FROM (
			SELECT e.eid, e.name, e.sc, e.other,
				row_number() OVER (ORDER BY e.sc DESC, e.name) AS rn
			FROM (
				SELECT f.cid AS eid, f.name AS name, f.score AS sc, NULL::uuid AS other
				FROM (
					SELECT c.id AS cid,
					       (c.first_name || ' ' || c.last_name) AS name,
						similarity(c.name_key, k.source_key) AS score
					FROM candidates c
					WHERE c.name_key % k.source_key
					ORDER BY score DESC, name ASC
					LIMIT 5
				) f
				UNION ALL
				SELECT NULL::uuid, o.source_display AS name,
					similarity(o.source_key, k.source_key) AS sc, o.id AS other
				FROM resolve_keys o
				WHERE o.entity = k.entity AND o.id <> k.id
				  AND o.source_key % k.source_key
			) e
		) t
		WHERE t.rn <= 5
	) sug ON true
	WHERE k.entity = 'candidate'
) sel
WHERE m.id = sel.id`

// Account managers: the email rule first — the file's modal email matching an
// existing account manager's (stored lowercase, UNIQUE) pre-selects that
// account manager whatever the name says; the exact-name rule applies
// otherwise.
const updateAccountManagersSQL = `
UPDATE import_matches m SET
	suggestions = COALESCE(sel.list, '[]'::jsonb),
	decision = sel.dec::match_decision,
	matched_id = sel.mid,
	attributes = COALESCE(sel.attrs, '{}'::jsonb)
FROM (
	SELECT k.id, sug.list,
		CASE
			WHEN em.id IS NOT NULL THEN 'link'
			WHEN exact.id IS NOT NULL THEN 'link'
			WHEN COALESCE(sug.list, '[]'::jsonb) = '[]'::jsonb THEN 'create'
			ELSE 'pending'
		END AS dec,
		COALESCE(em.id, exact.id) AS mid,
		NULL::jsonb AS attrs
	FROM resolve_keys k
	LEFT JOIN resolve_modals rm ON rm.entity = k.entity AND rm.key = k.source_key
	LEFT JOIN LATERAL (
		SELECT a.id FROM account_managers a
		WHERE norm_am(a.name) = k.source_key
		LIMIT 1
	) exact ON true
	LEFT JOIN LATERAL (
		SELECT a.id FROM account_managers a
		WHERE a.email = rm.aemail
		LIMIT 1
	) em ON true
	LEFT JOIN LATERAL (
		SELECT jsonb_agg(
			jsonb_build_object('id', t.eid, 'name', t.name, 'score', t.sc)
			|| CASE WHEN t.other IS NOT NULL
				THEN jsonb_build_object('in_file_match_id', t.other)
				ELSE '{}'::jsonb END
			ORDER BY t.sc DESC, t.name) AS list
		FROM (
			SELECT e.eid, e.name, e.sc, e.other,
				row_number() OVER (ORDER BY e.sc DESC, e.name) AS rn
			FROM (
				SELECT f.cid AS eid, f.name AS name, f.score AS sc, NULL::uuid AS other
				FROM (
					SELECT a.id AS cid, a.name AS name,
						similarity(norm_am(a.name), k.source_key) AS score
					FROM account_managers a
					WHERE norm_am(a.name) % k.source_key
					ORDER BY score DESC, name ASC
					LIMIT 5
				) f
				UNION ALL
				SELECT NULL::uuid, o.source_display AS name,
					similarity(o.source_key, k.source_key) AS sc, o.id AS other
				FROM resolve_keys o
				WHERE o.entity = k.entity AND o.id <> k.id
				  AND o.source_key % k.source_key
			) e
		) t
		WHERE t.rn <= 5
	) sug ON true
	WHERE k.entity = 'account_manager'
) sel
WHERE m.id = sel.id`
