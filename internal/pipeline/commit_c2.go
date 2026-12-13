// C2 of the commit stage (design doc): the records, in batches. Each batch is
// one short transaction:
//
//  1. SET LOCAL lock_timeout = '3s' and statement_timeout = '30s';
//  2. SELECT … FOR UPDATE the existing target rows of the batch, ordered by
//     id (a consistent lock order across writers prevents deadlocks);
//  3. the stale check: a locked row whose in-scope columns changed against
//     the record's expected snapshot — including a NULL someone filled —
//     marks the record stale, and it is skipped, not applied;
//  4. upsert the placements on the natural key (client_id, candidate_id,
//     signed_at): insert new ones, on existing ones fill NULLs and apply each
//     conflict by its decision (take_file overwrites, keep_db leaves);
//     subscriptions likewise on (client_id, started_at), with cancelled_at
//     implying status = 'cancelled' on a fill or take_file;
//  5. the fees already invoiced (invoiced.go);
//  6. set committed_at and target_id, add to committed_records, heartbeat.
//
// last_seq is an in-memory cursor for the current run only — progress is
// committed_at itself, so a restarted job scans from the start and picks up
// whatever is still uncommitted.
//
// One bad record can't stall the commit: a constraint error (23502 NOT NULL,
// 23503 foreign key, 23505 unique, 23514 check) or a cast/conversion error
// (22P02 invalid_text_representation, 22003 numeric_value_out_of_range — the
// plan-driven values are cast inside the upsert) rolls the batch back and
// redoes it one record at a time, in one new transaction with a savepoint
// around each record; a record that still fails gets blocked_reason from the
// error and is skipped. Any other error (lock timeout, …) goes back to River
// with the batch untouched.
package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/db"
	"gyver/internal/events"
)

// constraintCodes are the SQLSTATEs the one-record fallback handles.
var constraintCodes = map[string]bool{
	"23502": true, // not_null_violation
	"23503": true, // foreign_key_violation
	"23505": true, // unique_violation
	"23514": true, // check_violation
	"22P02": true, // invalid_text_representation (a non-numeric value under ::numeric)
	"22003": true, // numeric_value_out_of_range (a value the column's scale rejects)
}

// isConstraintErr reports whether the error is one of the batch's constraint
// errors (the safety net's redo path).
func isConstraintErr(err error) bool {
	return err != nil && constraintCodes[db.PgCode(err)]
}

// The batch temp tables (ON COMMIT DROP): the records, and their take_file
// conflicts (keep_db leaves the database value alone, so only take_file
// decisions ride along).
const createC2RecordsSQL = `CREATE TEMP TABLE c2_records ON COMMIT DROP AS
SELECT r.seq, r.kind::text AS kind, r.client_id, r.candidate_id, r.account_manager_id,
	r.data, r.target_id, r.expected, false AS is_stale
FROM import_records r
WHERE r.import_job_id = $1::uuid AND r.seq = ANY($2::bigint[])`

const dropC2RecordsSQL = `DROP TABLE IF EXISTS c2_records`

const createC2ConfSQL = `CREATE TEMP TABLE c2_conf ON COMMIT DROP AS
SELECT c.record_seq, c.field
FROM import_conflicts c
WHERE c.import_job_id = $1::uuid AND c.kind = 'db_vs_file'
  AND c.decision = 'take_file' AND c.record_seq = ANY($2::bigint[])`

const dropC2ConfSQL = `DROP TABLE IF EXISTS c2_conf`

// Lock the existing target rows of the batch, ordered by id (deadlock-safe).
const lockPlacementsSQL = `SELECT p.id FROM placements p
WHERE p.id IN (SELECT target_id FROM c2_records WHERE target_id IS NOT NULL)
ORDER BY p.id FOR UPDATE`

const lockSubscriptionsSQL = `SELECT p.id FROM subscriptions p
WHERE p.id IN (SELECT target_id FROM c2_records WHERE target_id IS NOT NULL)
ORDER BY p.id FOR UPDATE`

// The stale checks, against the diff's expected snapshots (expressions
// identical to the diff stage's snapshot statements). A record is marked
// stale — and skipped — when:
//   - its diff-time target row changed since the diff (including a NULL
//     someone filled); or
//   - its target row is GONE (import_records.target_id has no foreign key: a
//     placement deleted through the API leaves it dangling — the values check
//     below would join nothing and silently skip); or
//   - the row NOW occupying the record's natural key is NOT its target
//     (another import committed there): applying this record's take_file
//     decisions to it would overwrite values nobody reviewed against that
//     row. C3 hands all of these to the stale re-diff, which rebuilds proper
//     conflicts against whatever is there now.
//
// The targetless variant (target_id IS NULL, no row yet at all) is
// deliberately NOT stale-checked: a targetless record has no db_vs_file
// conflicts (the diff only conflicts where both sides hold a value), so its
// upsert can only INSERT new values or fill NULLs of a row that appeared
// meanwhile — never overwrite a reviewed value. Design-sanctioned, unchanged.
const markStalePlacementsSQL = `UPDATE import_records r SET stale = true
FROM c2_records b
LEFT JOIN placements p0 ON p0.client_id = b.client_id
	AND p0.candidate_id = b.candidate_id
	AND p0.signed_at = (b.data->>'placement.signed_at')::date
WHERE r.import_job_id = $1::uuid AND r.seq = b.seq
	AND b.kind = 'placement' AND b.target_id IS NOT NULL
	AND (
		p0.id IS NULL
		OR p0.id <> b.target_id
		OR (
			b.expected IS NOT NULL
			AND jsonb_build_object(
			'placement.signed_at', p0.signed_at::text,
			'placement.start_date', p0.start_date::text,
			'placement.end_date', p0.end_date::text,
			'placement.ral', p0.ral::text,
			'placement.fee_percentage', p0.fee_percentage::text,
			'account_manager', p0.account_manager_id::text) IS DISTINCT FROM b.expected)
	)`

const markStaleSubscriptionsSQL = `UPDATE import_records r SET stale = true
FROM c2_records b
LEFT JOIN subscriptions p0 ON p0.client_id = b.client_id
	AND p0.started_at = (b.data->>'subscription.started_at')::date
WHERE r.import_job_id = $1::uuid AND r.seq = b.seq
	AND b.kind = 'subscription' AND b.target_id IS NOT NULL
	AND (
		p0.id IS NULL
		OR p0.id <> b.target_id
		OR (
			b.expected IS NOT NULL
			AND jsonb_build_object(
			'subscription.started_at', p0.started_at::text,
			'subscription.amount', p0.amount::text,
			'subscription.renewal_day', p0.renewal_day::text,
			'subscription.cancelled_at', p0.cancelled_at::text) IS DISTINCT FROM b.expected)
	)`

// The temp table rides along: the marked records are skipped below.
const syncBatchStaleSQL = `UPDATE c2_records b SET is_stale = true
FROM import_records r
WHERE r.import_job_id = $1::uuid AND r.seq = b.seq AND r.stale`

// The placement upsert. The proposed row already carries each field's FINAL
// value: the file's on a take_file, the file's where the database is NULL (a
// fill), else the database's (keep_db, or no conflict) — computed against the
// locked current row. ON CONFLICT then applies it verbatim; the insert branch
// (a new placement) is exactly the file's values.
const upsertPlacementsSQL = `INSERT INTO placements
	(client_id, candidate_id, account_manager_id, signed_at, start_date, end_date, ral, fee_percentage)
SELECT b.client_id, b.candidate_id,
	CASE
		WHEN cf_am.record_seq IS NOT NULL THEN b.account_manager_id
		WHEN p0.account_manager_id IS NULL AND b.account_manager_id IS NOT NULL
			THEN b.account_manager_id
		ELSE p0.account_manager_id END,
	(b.data->>'placement.signed_at')::date,
	CASE
		WHEN cf_start.record_seq IS NOT NULL
			THEN (b.data->>'placement.start_date')::date
		WHEN p0.start_date IS NULL AND b.data->>'placement.start_date' IS NOT NULL
			THEN (b.data->>'placement.start_date')::date
		ELSE p0.start_date END,
	CASE
		WHEN cf_end.record_seq IS NOT NULL
			THEN (b.data->>'placement.end_date')::date
		WHEN p0.end_date IS NULL AND b.data->>'placement.end_date' IS NOT NULL
			THEN (b.data->>'placement.end_date')::date
		ELSE p0.end_date END,
	CASE
		WHEN cf_ral.record_seq IS NOT NULL
			THEN (b.data->>'placement.ral')::numeric
		WHEN p0.ral IS NULL AND b.data->>'placement.ral' IS NOT NULL
			THEN (b.data->>'placement.ral')::numeric
		ELSE p0.ral END,
	CASE
		WHEN cf_fee.record_seq IS NOT NULL
			THEN (b.data->>'placement.fee_percentage')::numeric
		WHEN p0.fee_percentage IS NULL AND b.data->>'placement.fee_percentage' IS NOT NULL
			THEN (b.data->>'placement.fee_percentage')::numeric
		ELSE p0.fee_percentage END
FROM c2_records b
LEFT JOIN placements p0 ON p0.client_id = b.client_id
	AND p0.candidate_id = b.candidate_id
	AND p0.signed_at = (b.data->>'placement.signed_at')::date
LEFT JOIN c2_conf cf_start ON cf_start.record_seq = b.seq
	AND cf_start.field = 'placement.start_date'
LEFT JOIN c2_conf cf_end ON cf_end.record_seq = b.seq
	AND cf_end.field = 'placement.end_date'
LEFT JOIN c2_conf cf_ral ON cf_ral.record_seq = b.seq
	AND cf_ral.field = 'placement.ral'
LEFT JOIN c2_conf cf_fee ON cf_fee.record_seq = b.seq
	AND cf_fee.field = 'placement.fee_percentage'
LEFT JOIN c2_conf cf_am ON cf_am.record_seq = b.seq
	AND cf_am.field = 'account_manager'
WHERE b.kind = 'placement' AND NOT b.is_stale
ON CONFLICT (client_id, candidate_id, signed_at) DO UPDATE SET
	start_date = EXCLUDED.start_date,
	end_date = EXCLUDED.end_date,
	ral = EXCLUDED.ral,
	fee_percentage = EXCLUDED.fee_percentage,
	account_manager_id = EXCLUDED.account_manager_id`

// The subscription upsert, on (client_id, started_at). cancelled_at implies
// status = 'cancelled' whenever the commit sets it (a fill or a take_file);
// the update branch's ELSE is 'active' — a take_file decision that clears
// cancelled_at (the file has no date where the database had one) reactivates
// the subscription: an import changes a subscription's status only through a
// reviewed decision on the cancelled date, never silently.
const upsertSubscriptionsSQL = `INSERT INTO subscriptions
	(client_id, started_at, amount, renewal_day, cancelled_at, status)
SELECT f.client_id, f.started_at, f.amount, f.renewal_day, f.cancelled,
	CASE WHEN f.cancelled IS NOT NULL THEN 'cancelled'::subscription_status
		ELSE 'active'::subscription_status END
FROM (
	SELECT b.client_id, (b.data->>'subscription.started_at')::date AS started_at,
		CASE
			WHEN cf_amount.record_seq IS NOT NULL
				THEN (b.data->>'subscription.amount')::numeric
			WHEN p0.amount IS NULL AND b.data->>'subscription.amount' IS NOT NULL
				THEN (b.data->>'subscription.amount')::numeric
			ELSE p0.amount END AS amount,
		CASE
			WHEN cf_day.record_seq IS NOT NULL
				THEN (b.data->>'subscription.renewal_day')::numeric::smallint
			WHEN p0.renewal_day IS NULL AND b.data->>'subscription.renewal_day' IS NOT NULL
				THEN (b.data->>'subscription.renewal_day')::numeric::smallint
			ELSE p0.renewal_day END AS renewal_day,
		CASE
			WHEN cf_cancelled.record_seq IS NOT NULL
				THEN (b.data->>'subscription.cancelled_at')::date
			WHEN p0.cancelled_at IS NULL AND b.data->>'subscription.cancelled_at' IS NOT NULL
				THEN (b.data->>'subscription.cancelled_at')::date
			ELSE p0.cancelled_at END AS cancelled
	FROM c2_records b
	LEFT JOIN subscriptions p0 ON p0.client_id = b.client_id
		AND p0.started_at = (b.data->>'subscription.started_at')::date
	LEFT JOIN c2_conf cf_amount ON cf_amount.record_seq = b.seq
		AND cf_amount.field = 'subscription.amount'
	LEFT JOIN c2_conf cf_day ON cf_day.record_seq = b.seq
		AND cf_day.field = 'subscription.renewal_day'
	LEFT JOIN c2_conf cf_cancelled ON cf_cancelled.record_seq = b.seq
		AND cf_cancelled.field = 'subscription.cancelled_at'
	WHERE b.kind = 'subscription' AND NOT b.is_stale
) f
ON CONFLICT (client_id, started_at) DO UPDATE SET
	amount = EXCLUDED.amount,
	renewal_day = EXCLUDED.renewal_day,
	cancelled_at = EXCLUDED.cancelled_at,
	status = CASE WHEN EXCLUDED.cancelled_at IS NOT NULL
		THEN 'cancelled'::subscription_status ELSE 'active'::subscription_status END`

// The committed marks: committed_at, target_id (the natural key resolves the
// upserted row), for placements and subscriptions.
const markCommittedPlacementsSQL = `UPDATE import_records r SET
	committed_at = now(), target_id = p.id
FROM c2_records b
JOIN placements p ON p.client_id = b.client_id
	AND p.candidate_id = b.candidate_id
	AND p.signed_at = (b.data->>'placement.signed_at')::date
WHERE r.import_job_id = $1::uuid AND r.seq = b.seq
	AND b.kind = 'placement' AND NOT b.is_stale`

const markCommittedSubscriptionsSQL = `UPDATE import_records r SET
	committed_at = now(), target_id = p.id
FROM c2_records b
JOIN subscriptions p ON p.client_id = b.client_id
	AND p.started_at = (b.data->>'subscription.started_at')::date
WHERE r.import_job_id = $1::uuid AND r.seq = b.seq
	AND b.kind = 'subscription' AND NOT b.is_stale`

const addCommittedCounterSQL = `UPDATE import_jobs SET
	committed_records = committed_records + (
		SELECT count(*) FROM c2_records WHERE is_stale = false)
WHERE id = {:job}::uuid
RETURNING committed_records, COALESCE(total_records, 0)`

// c2 commits the records in batches. It returns how many batch transactions
// ran. last_seq is the in-memory cursor of this run.
func c2(ctx context.Context, deps CommitDeps, id uuid.UUID) (int, error) {
	batchSize := deps.batchSize()
	batches := 0
	last := int64(0)
	lastProgress := time.Time{}
	for i := 1; ; i++ {
		ok, err := stillCommitting(ctx, deps.DB, id)
		if err != nil {
			return batches, err
		}
		if !ok {
			// Cancelled (or otherwise moved on): the already-committed stays.
			return batches, nil
		}
		if deps.Hook != nil {
			if err := deps.Hook(fmt.Sprintf("c2_batch_%d", i)); err != nil {
				return batches, err
			}
		}

		var seqs []int64
		var progress progressCounters
		err = deps.DB.WithTx(ctx, func(tx *db.Tx) error {
			if err := setLocalTimeouts(ctx, tx); err != nil {
				return err
			}
			if err := tx.X.NewQuery(`SELECT COALESCE(array_agg(seq), '{}'::bigint[])
				FROM (SELECT seq FROM import_records
					WHERE import_job_id = {:job}::uuid AND committed_at IS NULL
					  AND NOT stale AND blocked_reason IS NULL AND seq > {:last}
					ORDER BY seq LIMIT {:limit}) s`).
				Bind(dbx.Params{"job": id, "last": last, "limit": batchSize}).
				WithContext(ctx).Row(&seqs); err != nil {
				return fmt.Errorf("commit: select batch of %s: %w", id, err)
			}
			if len(seqs) == 0 {
				return nil
			}
			progress, err = runRecords(ctx, tx, id, seqs)
			return err
		})
		if isConstraintErr(err) && len(seqs) > 0 {
			// The batch rolled back; redo it one record at a time.
			progress, err = redoOneByOne(ctx, deps, id, seqs)
		}
		if err != nil {
			return batches, err
		}
		if len(seqs) == 0 {
			return batches, nil
		}
		last = seqs[len(seqs)-1]
		batches++

		// Heartbeat and progress, after the commit (both take their own
		// pooled connection; see db.Open and events.Progress). The heartbeat
		// is unconditional: a long stretch of all-stale/all-blocked batches
		// must still look alive to the watchdog.
		if err := Heartbeat(ctx, deps.DB, id); err != nil {
			return batches, err
		}
		// Progress is throttled to one notify per Pipeline.EventEvery (the
		// per-job SSE stream replays nothing for it — it is transient),
		// except the first batch, which anchors the counter at once.
		if progress.committed > 0 && (lastProgress.IsZero() || time.Since(lastProgress) >= deps.Pipeline.orDefaults().EventEvery) {
			lastProgress = time.Now()
			if err := events.Progress(ctx, deps.DB, id, events.CommitCounters{
				CommittedRecords: progress.committed,
				TotalRecords:     progress.total,
			}); err != nil {
				// A lost progress notify is transient SSE noise.
				slog.WarnContext(ctx, "commit: progress notify failed", "import_job_id", id, "err", err)
			}
		}
	}
}

// progressCounters is what one batch reports for the SSE stream: the running
// committed counter and the total.
type progressCounters struct {
	committed, total int64
}

// runRecords runs the batch pipeline for the given records, in the caller's
// transaction (timeouts already set): it creates the batch temp tables and
// runs the shared body.
func runRecords(ctx context.Context, tx *db.Tx, id uuid.UUID, seqs []int64) (progressCounters, error) {
	if _, err := tx.SQL.ExecContext(ctx, dropC2RecordsSQL); err != nil {
		return progressCounters{}, fmt.Errorf("commit: batch records drop of %s: %w", id, err)
	}
	if _, err := tx.SQL.ExecContext(ctx, createC2RecordsSQL, id, seqs); err != nil {
		return progressCounters{}, fmt.Errorf("commit: batch records of %s: %w", id, err)
	}
	if _, err := tx.SQL.ExecContext(ctx, dropC2ConfSQL); err != nil {
		return progressCounters{}, fmt.Errorf("commit: batch conflicts drop of %s: %w", id, err)
	}
	if _, err := tx.SQL.ExecContext(ctx, createC2ConfSQL, id, seqs); err != nil {
		return progressCounters{}, fmt.Errorf("commit: batch conflicts of %s: %w", id, err)
	}
	return runRecordsCore(ctx, tx, id)
}

// runRecordsCore is the batch body without the temp-table creation (the
// caller created them for exactly the records in c2_records).
func runRecordsCore(ctx context.Context, tx *db.Tx, id uuid.UUID) (progressCounters, error) {
	var p progressCounters

	// 2. Lock the existing target rows, ordered by id.
	if _, err := tx.SQL.ExecContext(ctx, lockPlacementsSQL); err != nil {
		return p, fmt.Errorf("commit: lock placements of %s: %w", id, err)
	}
	if _, err := tx.SQL.ExecContext(ctx, lockSubscriptionsSQL); err != nil {
		return p, fmt.Errorf("commit: lock subscriptions of %s: %w", id, err)
	}

	// 3. The stale check.
	if _, err := tx.SQL.ExecContext(ctx, markStalePlacementsSQL, id); err != nil {
		return p, fmt.Errorf("commit: stale check placements of %s: %w", id, err)
	}
	if _, err := tx.SQL.ExecContext(ctx, markStaleSubscriptionsSQL, id); err != nil {
		return p, fmt.Errorf("commit: stale check subscriptions of %s: %w", id, err)
	}
	if _, err := tx.SQL.ExecContext(ctx, syncBatchStaleSQL, id); err != nil {
		return p, fmt.Errorf("commit: stale sync of %s: %w", id, err)
	}

	// 4. The upserts.
	if _, err := tx.SQL.ExecContext(ctx, upsertPlacementsSQL); err != nil {
		return p, fmt.Errorf("commit: upsert placements of %s: %w", id, err)
	}
	if _, err := tx.SQL.ExecContext(ctx, upsertSubscriptionsSQL); err != nil {
		return p, fmt.Errorf("commit: upsert subscriptions of %s: %w", id, err)
	}

	// 5. The fees already invoiced.
	if err := invoiceAlreadyInvoiced(ctx, tx, id); err != nil {
		return p, err
	}

	// 6. committed_at, target_id, the counter (with the progress values).
	if _, err := tx.SQL.ExecContext(ctx, markCommittedPlacementsSQL, id); err != nil {
		return p, fmt.Errorf("commit: mark placements committed of %s: %w", id, err)
	}
	if _, err := tx.SQL.ExecContext(ctx, markCommittedSubscriptionsSQL, id); err != nil {
		return p, fmt.Errorf("commit: mark subscriptions committed of %s: %w", id, err)
	}
	if err := tx.X.NewQuery(addCommittedCounterSQL).
		Bind(dbx.Params{"job": id}).WithContext(ctx).Row(&p.committed, &p.total); err != nil {
		return p, fmt.Errorf("commit: add committed counter of %s: %w", id, err)
	}
	return p, nil
}

// redoOneByOne redoes the batch's records one at a time, in ONE new
// transaction, with a savepoint around each record. A record that still fails
// gets blocked_reason from the error and is skipped; the others commit.
func redoOneByOne(ctx context.Context, deps CommitDeps, id uuid.UUID, seqs []int64) (progressCounters, error) {
	var p progressCounters
	// The real total for the SSE counters: a record that fails has no
	// counter RETURNING of its own.
	if err := deps.DB.X.NewQuery(`SELECT COALESCE(total_records, 0) FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&p.total); err != nil {
		return progressCounters{}, fmt.Errorf("commit: read total of %s: %w", id, err)
	}
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		if err := setLocalTimeouts(ctx, tx); err != nil {
			return err
		}
		for _, seq := range seqs {
			// Fresh temp tables for the record — created OUTSIDE the
			// savepoint, so a rollback does not undo them.
			if _, err := tx.SQL.ExecContext(ctx, dropC2RecordsSQL); err != nil {
				return fmt.Errorf("commit: redo records drop of %s: %w", id, err)
			}
			if _, err := tx.SQL.ExecContext(ctx, createC2RecordsSQL, id, []int64{seq}); err != nil {
				return fmt.Errorf("commit: redo records of %s: %w", id, err)
			}
			if _, err := tx.SQL.ExecContext(ctx, dropC2ConfSQL); err != nil {
				return fmt.Errorf("commit: redo conflicts drop of %s: %w", id, err)
			}
			if _, err := tx.SQL.ExecContext(ctx, createC2ConfSQL, id, []int64{seq}); err != nil {
				return fmt.Errorf("commit: redo conflicts of %s: %w", id, err)
			}
			if _, err := tx.SQL.ExecContext(ctx, `SAVEPOINT c2_record`); err != nil {
				return fmt.Errorf("commit: savepoint of %s: %w", id, err)
			}
			rec, err := runRecordsCore(ctx, tx, id)
			switch {
			case isConstraintErr(err):
				if _, rb := tx.SQL.ExecContext(ctx, `ROLLBACK TO SAVEPOINT c2_record`); rb != nil {
					return fmt.Errorf("commit: rollback savepoint of %s: %w", id, rb)
				}
				if _, err := tx.SQL.ExecContext(ctx,
					`UPDATE import_records SET blocked_reason = $3
					WHERE import_job_id = $1::uuid AND seq = $2`, id, seq, constraintReason(err)); err != nil {
					return fmt.Errorf("commit: block record %d of %s: %w", seq, id, err)
				}
				// p.total was read from import_jobs before the loop; a
				// failing record has no counter RETURNING of its own.
			case err != nil:
				return err
			default:
				if _, err := tx.SQL.ExecContext(ctx, `RELEASE SAVEPOINT c2_record`); err != nil {
					return fmt.Errorf("commit: release savepoint of %s: %w", id, err)
				}
				// The counter RETURNING is the running total, not a delta.
				p.committed = rec.committed
			}
		}
		return nil
	})
	if err != nil {
		return progressCounters{}, err
	}
	return p, nil
}

// constraintReason renders the blocked_reason from the error: the code and
// the constraint name, e.g. "constraint_violation: 23514 placements_dates_check".
func constraintReason(err error) string {
	code := db.PgCode(err)
	name := db.PgConstraint(err)
	if name != "" {
		return fmt.Sprintf("constraint_violation: %s %s", code, name)
	}
	return fmt.Sprintf("constraint_violation: %s", code)
}

// notImportedRow is one report entry.
type notImportedRow struct {
	Seq           int64  `db:"seq"`
	Kind          string `db:"kind"`
	BlockedReason string `db:"blocked_reason"`
}

// buildReport (C3) counts what the commit wrote and lists what it did not:
// the counters, the blocked records with their blocked_reason, the rows that
// never became records (needs_review/error/skipped, from the job's counters),
// the created entities by type, and the placements committed with an
// already-invoiced fee whose amount stayed unknown.
//
// The report maps are open-keyed by design: counts and created_entities grow
// with the import's shapes (blocked entries carry seq/kind/reason per row),
// and the blob is rendered generically by the UI. It is built once in the
// commit transaction and never shared between goroutines.
func buildReport(ctx context.Context, tx *db.Tx, id uuid.UUID, createdFailed []createFailure) (map[string]any, int64, error) {
	var total, committed, blocked, notReadyReview, notReadyError, notReadySkipped int64
	err := tx.X.NewQuery(`SELECT
			COALESCE(total_records, 0),
			committed_records,
			(SELECT count(*) FROM import_records WHERE import_job_id = {:job}::uuid
				AND blocked_reason IS NOT NULL),
			needs_review_rows, error_rows, skipped_rows
		FROM import_jobs WHERE id = {:job}::uuid`).
		Bind(dbx.Params{"job": id}).WithContext(ctx).
		Row(&total, &committed, &blocked, &notReadyReview, &notReadyError, &notReadySkipped)
	if err != nil {
		return nil, 0, fmt.Errorf("commit: report counters of %s: %w", id, err)
	}

	var rows []notImportedRow
	if err := tx.X.NewQuery(`SELECT seq, kind::text AS kind, blocked_reason
		FROM import_records
		WHERE import_job_id = {:job}::uuid AND committed_at IS NULL
		  AND blocked_reason IS NOT NULL ORDER BY seq`).
		Bind(dbx.Params{"job": id}).WithContext(ctx).All(&rows); err != nil {
		return nil, 0, fmt.Errorf("commit: report not_imported of %s: %w", id, err)
	}
	notImported := make([]map[string]any, len(rows))
	for i, r := range rows {
		notImported[i] = map[string]any{"seq": r.Seq, "kind": r.Kind, "reason": r.BlockedReason}
	}

	var clientIDs, candidateIDs, amIDs []string
	if err := tx.X.NewQuery(`SELECT
			COALESCE((SELECT array_agg(matched_id::text) FROM import_matches
				WHERE import_job_id = {:job}::uuid AND decision = 'create'
				  AND matched_id IS NOT NULL AND entity = 'client'), '{}'),
			COALESCE((SELECT array_agg(matched_id::text) FROM import_matches
				WHERE import_job_id = {:job}::uuid AND decision = 'create'
				  AND matched_id IS NOT NULL AND entity = 'candidate'), '{}'),
			COALESCE((SELECT array_agg(matched_id::text) FROM import_matches
				WHERE import_job_id = {:job}::uuid AND decision = 'create'
				  AND matched_id IS NOT NULL AND entity = 'account_manager'), '{}')`).
		Bind(dbx.Params{"job": id}).WithContext(ctx).Row(&clientIDs, &candidateIDs, &amIDs); err != nil {
		return nil, 0, fmt.Errorf("commit: report created entities of %s: %w", id, err)
	}

	// Placements committed with fee_invoiced but no charge: the amount was
	// unknown (invoiced_amount_unknown was flagged, still unresolved).
	var unknownSeqs []int64
	if err := tx.X.NewQuery(`SELECT COALESCE(array_agg(r.seq), '{}'::bigint[])
		FROM import_records r JOIN placements p ON p.id = r.target_id
		WHERE r.import_job_id = {:job}::uuid AND r.committed_at IS NOT NULL
		  AND r.data->>'placement.fee_invoiced' = 'true'
		  AND NOT EXISTS (SELECT 1 FROM invoice_charges ic WHERE ic.placement_id = p.id)`).
		Bind(dbx.Params{"job": id}).WithContext(ctx).Row(&unknownSeqs); err != nil {
		return nil, 0, fmt.Errorf("commit: report invoiced unknown of %s: %w", id, err)
	}

	report := map[string]any{
		"counts": map[string]any{
			"total_records":     total,
			"committed_records": committed,
			"blocked_records":   blocked,
			"rows_not_ready": map[string]any{
				"needs_review": notReadyReview,
				"error":        notReadyError,
				"skipped":      notReadySkipped,
			},
		},
		"not_imported": notImported,
		"created_entities": map[string]any{
			"clients":          clientIDs,
			"candidates":       candidateIDs,
			"account_managers": amIDs,
		},
		"invoiced_amount_unknown": unknownSeqs,
	}
	if len(createdFailed) > 0 {
		// Create matches the per-match fallback could not create; their
		// records end blocked with the derived constraint error.
		entries := make([]map[string]any, len(createdFailed))
		for i, f := range createdFailed {
			entries[i] = map[string]any{
				"match_id": f.MatchID, "entity": f.Entity, "error": f.Error,
			}
		}
		report["created_failed"] = entries
	}
	return report, committed, nil
}
