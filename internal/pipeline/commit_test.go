// Tests of the commit stage (design doc, Stage 5): one committer at a time
// (C0), the resumed send-back (C1), record batches with the stale check, the
// constraint fallback and the already-invoiced fees (C2), and the finish
// (C3). The fixtures follow the diff tests: hand-staged rows through resolve
// and diff, then the commit.
package pipeline_test

import (
	"context"
	"errors"
	"fmt"
	"gyver/internal/pipeline"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
)

// ---------- shared helpers (same shape as the diff tests) ----------

func commitinsertImport(t *testing.T, d *db.DB, status string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_jobs
		(id, upload_id, storage_key, file_name, file_ext, file_size, status)
		VALUES ({:id}::uuid, {:up}, {:key}, {:name}, 'xlsx', 10, {:status}::import_status)`).
		Bind(dbx.Params{"id": id, "up": uuid.NewString(),
			"key": "imports/" + id.String() + "/source.xlsx", "name": "worst.xlsx",
			"status": status}).
		WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

func commitinsertSheet(t *testing.T, d *db.DB, jobID uuid.UUID, index int) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_sheets
		(id, import_job_id, sheet_index, sheet_name, role, plan, plan_source)
		VALUES ({:id}::uuid, {:job}::uuid, {:idx}, 'Data', 'records', '{}', 'llm')`).
		Bind(dbx.Params{"id": id, "job": jobID, "idx": index}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

func commitinsertChunk(t *testing.T, d *db.DB, jobID, sheetID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_chunks
		(id, import_job_id, import_sheet_id, chunk_index, first_row, last_row, storage_key)
		VALUES ({:id}::uuid, {:job}::uuid, {:sheet}::uuid, 0, 1, 1, 'k')`).
		Bind(dbx.Params{"id": id, "job": jobID, "sheet": sheetID}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

func commitstageRow(t *testing.T, d *db.DB, jobID, sheetID, chunkID uuid.UUID, rowNumber int, data map[string]any) {
	t.Helper()
	if _, err := d.X.NewQuery(`INSERT INTO staged_rows
		(import_sheet_id, row_number, import_job_id, chunk_id, row_hash, status, data,
		 placement_ready, subscription_ready)
		VALUES ({:sheet}::uuid, {:rn}, {:job}::uuid, {:chunk}::uuid, ''::bytea, 'valid', {:data}::jsonb,
		 {:pr}, {:sr})`).
		Bind(dbx.Params{"sheet": sheetID, "rn": rowNumber, "job": jobID,
			"chunk": chunkID, "data": db.JSONB[map[string]any]{V: data},
			"pr": data["placement.signed_at"] != nil, "sr": data["subscription.started_at"] != nil}).
		WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
}

func commitinsertClient(t *testing.T, d *db.DB, name, fee string, billingCfg map[string]any) uuid.UUID {
	t.Helper()
	if billingCfg == nil {
		billingCfg = map[string]any{}
	}
	var id uuid.UUID
	if err := d.X.NewQuery(`INSERT INTO clients (name, fee_percentage, billing_config)
		VALUES ({:name}, {:fee}::numeric, {:bc}::jsonb) RETURNING id`).
		Bind(dbx.Params{"name": name, "fee": fee,
			"bc": db.JSONB[map[string]any]{V: billingCfg}}).WithContext(bg).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func commitinsertCandidate(t *testing.T, d *db.DB, first, last string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := d.X.NewQuery(`INSERT INTO candidates (first_name, last_name)
		VALUES ({:first}, {:last}) RETURNING id`).
		Bind(dbx.Params{"first": first, "last": last}).WithContext(bg).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func commitinsertAccountManager(t *testing.T, d *db.DB, name string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := d.X.NewQuery(`INSERT INTO account_managers (name) VALUES ({:name}) RETURNING id`).
		Bind(dbx.Params{"name": name}).WithContext(bg).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func commitinsertPlacement(t *testing.T, d *db.DB, clientID, candID, amID uuid.UUID, cols map[string]any) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := d.X.NewQuery(`INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, end_date, ral, fee_percentage)
		VALUES ({:c}::uuid, {:k}::uuid, {:a}::uuid, {:signed}::date, {:start}::date, {:end}::date,
		 {:ral}::numeric, {:fee}::numeric) RETURNING id`).
		Bind(dbx.Params{
			"c": clientID, "k": candID, "a": amID,
			"signed": cols["signed"], "start": cols["start"], "end": cols["end"],
			"ral": cols["ral"], "fee": cols["fee"],
		}).WithContext(bg).Row(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func commitinsertSubscription(t *testing.T, d *db.DB, clientID uuid.UUID, amount string, renewalDay int, started, cancelled any) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := d.X.NewQuery(`INSERT INTO subscriptions (client_id, amount, renewal_day, started_at, cancelled_at)
		VALUES ({:c}::uuid, {:amount}::numeric, {:day}::smallint, {:started}::date, {:cancelled}::date)
		RETURNING id`).
		Bind(dbx.Params{"c": clientID, "amount": amount, "day": renewalDay,
			"started": started, "cancelled": cancelled}).WithContext(bg).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func commitstatusOf(t *testing.T, d *db.DB, id uuid.UUID) string {
	t.Helper()
	var s string
	if err := d.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).Row(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func commitsetStatus(t *testing.T, d *db.DB, id uuid.UUID, status string) {
	t.Helper()
	if _, err := d.X.NewQuery(`UPDATE import_jobs SET status = {:s}::import_status WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"s": status, "id": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
}

// runResolve/diff drive the upstream stages over the hand-staged rows.
func commitrunResolve(t *testing.T, d *db.DB, id uuid.UUID) {
	t.Helper()
	deps := pipeline.ResolveDeps{DB: d, Complete: func(ctx context.Context, tx *db.Tx) error { return nil }}
	if err := pipeline.RunResolve(bg, deps, id); err != nil {
		t.Fatalf("pipeline.RunResolve: %v", err)
	}
}

func commitrunDiff(t *testing.T, d *db.DB, id uuid.UUID, scope string) {
	t.Helper()
	deps := pipeline.DiffDeps{DB: d, Complete: func(ctx context.Context, tx *db.Tx) error { return nil }}
	if err := pipeline.RunDiff(bg, deps, pipeline.DiffArgs{ImportJobID: id, Scope: scope}); err != nil {
		t.Fatalf("pipeline.RunDiff: %v", err)
	}
}

// setupImport stages the rows and runs resolve → diff, leaving the import in
// awaiting_commit with every match decided (creates: the test database starts
// empty).
func setupImport(t *testing.T, d *db.DB, rows []map[string]any) uuid.UUID {
	t.Helper()
	id := commitinsertImport(t, d, "resolving")
	sheet := commitinsertSheet(t, d, id, 0)
	chunk := commitinsertChunk(t, d, id, sheet)
	for i, row := range rows {
		commitstageRow(t, d, id, sheet, chunk, i+1, row)
	}
	commitrunResolve(t, d, id)
	if got := commitstatusOf(t, d, id); got != "awaiting_matches" {
		t.Fatalf("status after resolve = %q, want awaiting_matches", got)
	}
	if _, err := d.X.NewQuery(`UPDATE import_matches SET decision = 'create', decided_at = now()
		WHERE import_job_id = {:job}::uuid AND decision = 'pending'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.X.NewQuery(`UPDATE import_matches
		SET attributes = attributes || '{"main_role":"Engineer"}'::jsonb
		WHERE import_job_id = {:job}::uuid AND entity = 'candidate' AND decision = 'create'
		  AND NOT (attributes ? 'main_role')`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	commitsetStatus(t, d, id, "diffing")
	commitrunDiff(t, d, id, "all")
	if got := commitstatusOf(t, d, id); got != "awaiting_commit" {
		t.Fatalf("status after diff = %q, want awaiting_commit", got)
	}
	return id
}

// countingTrigger records billing triggers.
type countingTrigger struct{ calls int }

func (c *countingTrigger) Trigger(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error {
	c.calls++
	return nil
}

// diffRecorder records the enqueued re-diff scopes.
type diffRecorder struct{ scopes []string }

func (r *diffRecorder) enqueue(ctx context.Context, tx *db.Tx, importJobID uuid.UUID, scope string) error {
	r.scopes = append(r.scopes, scope)
	return nil
}

func commitDeps(d *db.DB, hook func(string) error, final bool) (pipeline.CommitDeps, *diffRecorder, *countingTrigger) {
	return commitDepsBatch(d, 1000, hook, final)
}

func commitDepsBatch(d *db.DB, batchSize int, hook func(string) error, final bool) (pipeline.CommitDeps, *diffRecorder, *countingTrigger) {
	rec := &diffRecorder{}
	trig := &countingTrigger{}
	deps := pipeline.CommitDeps{
		DB:        d,
		BatchSize: batchSize,
		Billing:   trig,
		EnqueueDiff: func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID, scope string) error {
			return rec.enqueue(ctx, tx, importJobID, scope)
		},
		IsFinalAttempt: final,
		Hook:           hook,
	}
	return deps, rec, trig
}

func count(t *testing.T, d *db.DB, query string, params dbx.Params) int {
	t.Helper()
	var n int
	if err := d.X.NewQuery(query).Bind(params).WithContext(bg).Row(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func commitrecords(t *testing.T, d *db.DB, jobID uuid.UUID) []struct {
	Seq           int64                    `db:"seq"`
	CommittedAt   *interface{}             `db:"committed_at"`
	TargetID      *uuid.UUID               `db:"target_id"`
	Stale         bool                     `db:"stale"`
	BlockedReason *string                  `db:"blocked_reason"`
	Data          db.JSONB[map[string]any] `db:"data"`
} {
	t.Helper()
	var out []struct {
		Seq           int64                    `db:"seq"`
		CommittedAt   *interface{}             `db:"committed_at"`
		TargetID      *uuid.UUID               `db:"target_id"`
		Stale         bool                     `db:"stale"`
		BlockedReason *string                  `db:"blocked_reason"`
		Data          db.JSONB[map[string]any] `db:"data"`
	}
	if err := d.X.NewQuery(`SELECT seq, committed_at, target_id, stale, blocked_reason, data
		FROM import_records WHERE import_job_id = {:job}::uuid ORDER BY seq`).
		Bind(dbx.Params{"job": jobID}).WithContext(bg).All(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func committedCount(t *testing.T, d *db.DB, jobID uuid.UUID) int {
	t.Helper()
	return count(t, d, `SELECT count(*) FROM import_records
		WHERE import_job_id = {:job}::uuid AND committed_at IS NOT NULL`,
		dbx.Params{"job": jobID})
}

// ---------- tests ----------

// C0: two imports want to commit; only one may be 'committing'. The loser
// snoozes and stays commit_queued, and both reach completed in the end.
func TestCommit_SingleCommitter(t *testing.T) {
	d := dbtest.New(t)
	a := setupImport(t, d, []map[string]any{{
		"client.name": "Alpha", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
		"placement.fee_percentage": "15",
	}})
	b := setupImport(t, d, []map[string]any{{
		"client.name": "Beta", "candidate.first_name": "Luca", "candidate.last_name": "Bianchi",
		"account_manager.name": "Verdi", "placement.signed_at": "2026-04-02",
		"placement.fee_percentage": "15",
	}})

	// A is mid-commit (simulated): B's job must snooze, not fail. B was
	// queued by POST /commit (A's claim happened before it could run).
	commitsetStatus(t, d, a, "committing")
	commitsetStatus(t, d, b, "commit_queued")
	depsB, _, _ := commitDeps(d, nil, false)
	err := pipeline.RunCommit(bg, depsB, pipeline.CommitArgs{ImportJobID: b})
	var snooze *river.JobSnoozeError
	if !errors.As(err, &snooze) {
		t.Fatalf("pipeline.RunCommit for B = %v, want a JobSnooze", err)
	}
	if got := commitstatusOf(t, d, b); got != "commit_queued" {
		t.Fatalf("B status after snooze = %q, want commit_queued", got)
	}

	// A finishes; then B goes through.
	depsA, _, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, depsA, pipeline.CommitArgs{ImportJobID: a}); err != nil {
		t.Fatalf("pipeline.RunCommit for A: %v", err)
	}
	if got := commitstatusOf(t, d, a); got != "completed" {
		t.Fatalf("A status = %q, want completed", got)
	}
	if err := pipeline.RunCommit(bg, depsB, pipeline.CommitArgs{ImportJobID: b}); err != nil {
		t.Fatalf("pipeline.RunCommit for B: %v", err)
	}
	if got := commitstatusOf(t, d, b); got != "completed" {
		t.Fatalf("B status = %q, want completed", got)
	}
}

// A crash between C2 batches leaves committed records committed; the retry
// commits the rest exactly once.
func TestCommit_ResumeAfterCrash(t *testing.T) {
	d := dbtest.New(t)
	var rows []map[string]any
	for i := 1; i <= 16; i++ {
		rows = append(rows, map[string]any{
			"client.name":              fmt.Sprintf("Client %02d", i),
			"client.fee_percentage":    "15",
			"subscription.started_at":  "2026-01-01",
			"subscription.amount":      "100",
			"subscription.renewal_day": "10",
		})
	}
	id := setupImport(t, d, rows)
	commitsetStatus(t, d, id, "commit_queued")

	attempt := 1
	deps, rec, trig := commitDepsBatch(d, 4, func(phase string) error {
		if phase == "c2_batch_2" && attempt == 1 {
			return errors.New("injected crash after batch 1")
		}
		return nil
	}, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err == nil {
		t.Fatal("first attempt should fail with the injected error")
	}
	if got := commitstatusOf(t, d, id); got != "committing" {
		t.Fatalf("status after crash = %q, want committing (the retry resumes)", got)
	}
	if got := committedCount(t, d, id); got != 4 {
		t.Fatalf("committed after batch 1 = %d, want 4", got)
	}

	attempt = 2
	deps, rec, trig = commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got := commitstatusOf(t, d, id); got != "completed" {
		t.Fatalf("status = %q, want completed", got)
	}
	if got := committedCount(t, d, id); got != 16 {
		t.Fatalf("committed = %d, want 16", got)
	}
	if got := count(t, d, `SELECT count(*) FROM subscriptions`, dbx.Params{}); got != 16 {
		t.Fatalf("subscriptions = %d, want 16 (exactly once)", got)
	}
	if trig.calls != 1 {
		t.Fatalf("billing triggers = %d, want 1", trig.calls)
	}
	if len(rec.scopes) != 0 {
		t.Fatalf("re-diff scopes = %v, want none", rec.scopes)
	}
}

// A target changed between diff and commit marks the record stale; the others
// commit; the import goes diffing (stale re-diff), then back to
// awaiting_commit, and the next commit finishes it.
func TestCommit_StaleRecordSkipped(t *testing.T) {
	d := dbtest.New(t)
	client := commitinsertClient(t, d, "Acme", "15", nil)
	cand := commitinsertCandidate(t, d, "Mario", "Rossi")
	am := commitinsertAccountManager(t, d, "Rossi")
	p1 := commitinsertPlacement(t, d, client, cand, am, map[string]any{
		"signed": "2026-04-01", "start": "2026-05-01", "end": nil, "ral": "1000", "fee": "15",
	})
	_ = p1

	rows := []map[string]any{
		{
			"client.name": "Acme", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
			"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
			"placement.start_date": "2026-05-01", "placement.ral": "1200", "placement.fee_percentage": "15",
		},
		{
			"client.name": "Globo", "candidate.first_name": "Luca", "candidate.last_name": "Bianchi",
			"account_manager.name": "Rossi", "placement.signed_at": "2026-04-02",
			"placement.start_date": "2026-05-02", "placement.ral": "2000", "placement.fee_percentage": "15",
		},
	}
	id := setupImport(t, d, rows)
	commitsetStatus(t, d, id, "commit_queued")

	// Another writer changes the target after the diff.
	if _, err := d.X.NewQuery(`UPDATE placements SET ral = 1100 WHERE id = {:p}::uuid`).
		Bind(dbx.Params{"p": p1}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}

	deps, rec, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if got := commitstatusOf(t, d, id); got != "diffing" {
		t.Fatalf("status = %q, want diffing", got)
	}
	if len(rec.scopes) != 1 || rec.scopes[0] != "stale" {
		t.Fatalf("re-diff scopes = %v, want [stale]", rec.scopes)
	}
	rs := commitrecords(t, d, id)
	if !rs[0].Stale || rs[0].CommittedAt != nil {
		t.Fatalf("changed record: stale=%v committed=%v, want stale and uncommitted", rs[0].Stale, rs[0].CommittedAt != nil)
	}
	if rs[1].CommittedAt == nil {
		t.Fatal("unchanged record should have committed")
	}

	// The stale re-diff rebuilds the record against the current values.
	commitrunDiff(t, d, id, "stale")
	if got := commitstatusOf(t, d, id); got != "awaiting_commit" {
		t.Fatalf("status after stale re-diff = %q, want awaiting_commit", got)
	}
	rs = commitrecords(t, d, id)
	if rs[0].Stale {
		t.Fatal("stale flag should be cleared by the re-diff")
	}
	commitsetStatus(t, d, id, "commit_queued")
	deps, rec, _ = commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("second pipeline.RunCommit: %v", err)
	}
	if got := commitstatusOf(t, d, id); got != "completed" {
		t.Fatalf("status = %q, want completed", got)
	}
	if got := committedCount(t, d, id); got != 2 {
		t.Fatalf("committed = %d, want 2", got)
	}
	if len(rec.scopes) != 0 {
		t.Fatalf("re-diff scopes on second run = %v, want none", rec.scopes)
	}
}

// A NULL someone filled on the target after the diff makes the record stale,
// and the file value is not written.
func TestCommit_StaleFillCaught(t *testing.T) {
	d := dbtest.New(t)
	client := commitinsertClient(t, d, "Acme", "15", nil)
	cand := commitinsertCandidate(t, d, "Mario", "Rossi")
	am := commitinsertAccountManager(t, d, "Rossi")
	p := commitinsertPlacement(t, d, client, cand, am, map[string]any{
		"signed": "2026-04-01", "start": "2026-05-01", "end": nil, "ral": nil, "fee": "15",
	})

	id := setupImport(t, d, []map[string]any{{
		"client.name": "Acme", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
		"placement.start_date": "2026-05-01", "placement.ral": "35000.5", "placement.fee_percentage": "15",
	}})
	commitsetStatus(t, d, id, "commit_queued")

	// Someone filled the NULL RAL after the diff.
	if _, err := d.X.NewQuery(`UPDATE placements SET ral = 30000 WHERE id = {:p}::uuid`).
		Bind(dbx.Params{"p": p}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}

	deps, rec, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if len(rec.scopes) != 1 || rec.scopes[0] != "stale" {
		t.Fatalf("re-diff scopes = %v, want [stale]", rec.scopes)
	}
	var ral, end any
	if err := d.X.NewQuery(`SELECT ral, end_date FROM placements WHERE id = {:p}::uuid`).
		Bind(dbx.Params{"p": p}).WithContext(bg).Row(&ral, &end); err != nil {
		t.Fatal(err)
	}
	if ral == nil || fmt.Sprintf("%v", ral) != "30000.00" {
		t.Fatalf("ral = %v, want 30000.00 (the file value must not overwrite the fill)", ral)
	}
	rs := commitrecords(t, d, id)
	if !rs[0].Stale {
		t.Fatal("record should be stale")
	}
}

// A record that breaks a CHECK (injected after the diff) gets blocked_reason;
// the rest of its batch still commits.
func TestCommit_ConstraintFallback(t *testing.T) {
	d := dbtest.New(t)
	rows := []map[string]any{
		{
			"client.name": "Alpha", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
			"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
			"placement.start_date": "2026-05-01", "placement.end_date": "2026-12-31",
			"placement.ral": "1000", "placement.fee_percentage": "15",
		},
		{
			"client.name": "Beta", "candidate.first_name": "Luca", "candidate.last_name": "Bianchi",
			"account_manager.name": "Rossi", "placement.signed_at": "2026-04-02",
			"placement.start_date": "2026-05-02", "placement.end_date": "2026-12-31",
			"placement.ral": "2000", "placement.fee_percentage": "15",
		},
		{
			"client.name": "Gamma", "candidate.first_name": "Sara", "candidate.last_name": "Conti",
			"account_manager.name": "Rossi", "placement.signed_at": "2026-04-03",
			"placement.start_date": "2026-05-03", "placement.end_date": "2026-12-31",
			"placement.ral": "3000", "placement.fee_percentage": "15",
		},
	}
	id := setupImport(t, d, rows)

	// Inject the violations after the diff, one per class:
	//   - Beta: end before its start (a CHECK, 23514);
	//   - Gamma: a ral the ::numeric cast rejects (22P02
	//     invalid_text_representation).
	if _, err := d.X.NewQuery(`UPDATE import_records
		SET data = jsonb_set(data, '{placement.end_date}', '"2020-01-01"')
		WHERE import_job_id = {:job}::uuid AND data->>'placement.signed_at' = '2026-04-02'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.X.NewQuery(`UPDATE import_records
		SET data = jsonb_set(data, '{placement.ral}', '"not-a-number"')
		WHERE import_job_id = {:job}::uuid AND data->>'placement.signed_at' = '2026-04-03'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	commitsetStatus(t, d, id, "commit_queued")

	deps, _, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if got := commitstatusOf(t, d, id); got != "completed" {
		t.Fatalf("status = %q, want completed (blocked records do not block)", got)
	}
	rs := commitrecords(t, d, id)
	blocked, good := 0, 0
	for _, r := range rs {
		if r.BlockedReason != nil && *r.BlockedReason != "" {
			blocked++
			// Both fallback classes are named by their SQLSTATE: the check
			// violation (23514) and the cast failure (22P02).
			if !strings.Contains(*r.BlockedReason, "23514") &&
				!strings.Contains(*r.BlockedReason, "22P02") {
				t.Fatalf("blocked reason %q carries neither 23514 nor 22P02", *r.BlockedReason)
			}
		} else if r.CommittedAt != nil {
			good++
		}
	}
	if blocked != 2 || good != 1 {
		t.Fatalf("want two blocked and one committed record: %+v", rs)
	}
	if got := count(t, d, `SELECT count(*) FROM placements`, dbx.Params{}); got != 1 {
		t.Fatalf("placements = %d, want 1 (only the good record)", got)
	}
	var reason string
	if err := d.X.NewQuery(`SELECT blocked_reason FROM import_records
		WHERE import_job_id = {:job}::uuid AND blocked_reason IS NOT NULL
		  AND blocked_reason LIKE '%22P02%'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Row(&reason); err != nil {
		t.Fatal(err)
	}
	if reason == "" {
		t.Fatal("the cast failure's blocked_reason must carry the 22P02 code")
	}
}

// A redone batch records the already-invoiced fee exactly once: one invoice,
// one charge, no empty invoice.
func TestCommit_AlreadyInvoicedOnce(t *testing.T) {
	d := dbtest.New(t)
	id := setupImport(t, d, []map[string]any{{
		"client.name": "Acme", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
		"placement.start_date": "2026-05-01", "placement.ral": "30000", "placement.fee_percentage": "15",
		"placement.fee_invoiced": "true", "invoice.number": "2026/42", "invoice.issued_at": "2026-05-01",
	}})
	commitsetStatus(t, d, id, "commit_queued")

	deps, _, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	assertInvoice(t, d, id, 1)

	// Simulate a redone batch: the records are uncommitted again, the
	// placements exist (idempotent upsert), the fee must not be recorded twice.
	commitsetStatus(t, d, id, "commit_queued")
	if _, err := d.SQL.Exec(`UPDATE import_records SET committed_at = NULL WHERE import_job_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec(`UPDATE import_jobs SET committed_records = 0 WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	deps, _, _ = commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("redone pipeline.RunCommit: %v", err)
	}
	assertInvoice(t, d, id, 1)
}

func assertInvoice(t *testing.T, d *db.DB, jobID uuid.UUID, want int) {
	t.Helper()
	got := count(t, d, `SELECT count(*) FROM invoices WHERE import_job_id = {:job}::uuid`,
		dbx.Params{"job": jobID})
	if got != want {
		t.Fatalf("invoices = %d, want %d", got, want)
	}
	if got := count(t, d, `SELECT count(*) FROM invoice_charges ic
		JOIN invoices i ON i.id = ic.invoice_id WHERE i.import_job_id = {:job}::uuid`,
		dbx.Params{"job": jobID}); got != want {
		t.Fatalf("charges = %d, want %d", got, want)
	}
	var notes, status string
	var amount string
	if err := d.X.NewQuery(`SELECT i.notes, i.status::text, ic.amount::text
		FROM invoices i JOIN invoice_charges ic ON ic.invoice_id = i.id
		WHERE i.import_job_id = {:job}::uuid`).
		Bind(dbx.Params{"job": jobID}).WithContext(bg).Row(&notes, &status, &amount); err != nil {
		t.Fatal(err)
	}
	if notes != "2026/42" {
		t.Fatalf("notes = %q, want the file's invoice number", notes)
	}
	if status != "issued" {
		t.Fatalf("status = %q, want issued", status)
	}
	if amount != "4500.00" {
		t.Fatalf("amount = %q, want 4500.00 (ral 30000 × 15%%)", amount)
	}
	if got := count(t, d, `SELECT count(*) FROM invoices i
		WHERE i.import_job_id = {:job}::uuid
		  AND NOT EXISTS (SELECT 1 FROM invoice_charges ic WHERE ic.invoice_id = i.id)`,
		dbx.Params{"job": jobID}); got != 0 {
		t.Fatalf("empty invoices = %d, want 0", got)
	}
}

// A run that fails after creating the clients ends in awaiting_commit;
// another import then creates entities matching matches that run did not
// create (the candidate and the account manager). The resumed run sends the
// import back to awaiting_matches: the created clients stay with their
// matched_id, the uncreated matches go back to pending with the new entities
// as top suggestions.
func TestCommit_ResumedSendBack(t *testing.T) {
	d := dbtest.New(t)
	aRows := []map[string]any{
		{
			"client.name": "Alpha", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
			"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
			"placement.fee_percentage": "15",
		},
		{"client.name": "Beta Srl", "client.fee_percentage": "10"},
	}
	a := setupImport(t, d, aRows)
	commitsetStatus(t, d, a, "commit_queued")

	// RunCommit 1 fails right after the client creates; it is the final attempt, so
	// the import lands back in awaiting_commit with the entities kept.
	deps, _, _ := commitDeps(d, func(phase string) error {
		if phase == "create_client" {
			return errors.New("injected crash after the client creates")
		}
		return nil
	}, true)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: a}); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	if got := commitstatusOf(t, d, a); got != "awaiting_commit" {
		t.Fatalf("status after failed run 1 = %q, want awaiting_commit", got)
	}
	var alphaID uuid.UUID
	if err := d.X.NewQuery(`SELECT c.id FROM clients c JOIN import_matches m ON m.matched_id = c.id
		WHERE m.import_job_id = {:job}::uuid AND m.source_key = 'alpha'`).
		Bind(dbx.Params{"job": a}).WithContext(bg).Row(&alphaID); err != nil {
		t.Fatalf("client Alpha created in run 1: %v", err)
	}

	// Another import creates the candidate and the account manager matching
	// A's still-uncreated matches.
	b := setupImport(t, d, []map[string]any{{
		"client.name": "Delta", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"account_manager.name": "Rossi", "placement.signed_at": "2026-04-05",
		"placement.fee_percentage": "15",
	}})
	commitsetStatus(t, d, b, "commit_queued")
	deps, _, _ = commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: b}); err != nil {
		t.Fatalf("pipeline.RunCommit for B: %v", err)
	}
	if got := commitstatusOf(t, d, b); got != "completed" {
		t.Fatalf("B status = %q, want completed", got)
	}
	var candID uuid.UUID
	if err := d.X.NewQuery(`SELECT id FROM candidates
		WHERE first_name = 'Mario' AND last_name = 'Rossi'`).
		WithContext(bg).Row(&candID); err != nil {
		t.Fatalf("candidate created by import B: %v", err)
	}

	// RunCommit 2 of A: the re-check finds the exact matches → send-back.
	commitsetStatus(t, d, a, "commit_queued")
	deps, _, _ = commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: a}); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if got := commitstatusOf(t, d, a); got != "awaiting_matches" {
		t.Fatalf("status after send-back = %q, want awaiting_matches", got)
	}
	// Client Alpha still exists and keeps its matched_id.
	var kept int
	if err := d.X.NewQuery(`SELECT count(*) FROM import_matches
		WHERE import_job_id = {:job}::uuid AND source_key = 'alpha'
		  AND decision = 'create' AND matched_id = {:cid}::uuid`).
		Bind(dbx.Params{"job": a, "cid": alphaID}).WithContext(bg).Row(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 1 {
		t.Fatalf("Alpha match kept = %d, want 1", kept)
	}
	// The candidate match is pending again, the other import's candidate as
	// top suggestion.
	var sug struct {
		Decision    string          `db:"decision"`
		MatchedID   *uuid.UUID      `db:"matched_id"`
		Suggestions db.JSONB[[]any] `db:"suggestions"`
	}
	if err := d.X.NewQuery(`SELECT decision::text, matched_id, suggestions
		FROM import_matches WHERE import_job_id = {:job}::uuid
		  AND entity = 'candidate' AND source_key = 'mario rossi'`).
		Bind(dbx.Params{"job": a}).WithContext(bg).Row(&sug.Decision, &sug.MatchedID, &sug.Suggestions); err != nil {
		t.Fatal(err)
	}
	if sug.Decision != "pending" || sug.MatchedID != nil {
		t.Fatalf("candidate match = %s/%v, want pending with no matched_id", sug.Decision, sug.MatchedID)
	}
	if len(sug.Suggestions.V) == 0 {
		t.Fatal("candidate match should carry the new candidate as top suggestion")
	}
	if id, ok := sug.Suggestions.V[0].(map[string]any); !ok || id["id"] != candID.String() {
		t.Fatalf("top suggestion = %v, want the new candidate %s", sug.Suggestions.V, candID)
	}
	if got := count(t, d, `SELECT count(*) FROM import_records WHERE import_job_id = {:job}::uuid`,
		dbx.Params{"job": a}); got != 0 {
		t.Fatalf("records after send-back = %d, want 0", got)
	}
	if got := count(t, d, `SELECT count(*) FROM notifications
		WHERE import_job_id = {:job}::uuid AND kind = 'matches_ready'`,
		dbx.Params{"job": a}); got != 2 {
		// One from resolve (the first awaiting_matches), one from the
		// send-back.
		t.Fatalf("matches_ready notifications = %d, want 2", got)
	}
}

// cancelled_at on the file sets the subscription's status.
func TestCommit_CancelledAtSetsStatus(t *testing.T) {
	d := dbtest.New(t)
	client := commitinsertClient(t, d, "Acme", "15", nil)
	// An active subscription with no cancelled date: the file's date fills it.
	existing := commitinsertSubscription(t, d, client, "300", 10, "2026-02-01", nil)

	rows := []map[string]any{
		{
			"client.name": "Acme", "subscription.started_at": "2026-02-01",
			"subscription.amount": "300", "subscription.renewal_day": "10",
			"subscription.cancelled_at": "2026-06-01",
		},
		{
			"client.name": "Acme", "subscription.started_at": "2026-07-01",
			"subscription.amount": "200", "subscription.renewal_day": "5",
			"subscription.cancelled_at": "2026-09-01",
		},
	}
	id := setupImport(t, d, rows)
	commitsetStatus(t, d, id, "commit_queued")

	deps, _, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if got := commitstatusOf(t, d, id); got != "completed" {
		t.Fatalf("status = %q, want completed", got)
	}
	var status1, status2 string
	var cancelled1, cancelled2 *string
	if err := d.X.NewQuery(`SELECT status::text, cancelled_at::text FROM subscriptions WHERE id = {:s}::uuid`).
		Bind(dbx.Params{"s": existing}).WithContext(bg).Row(&status1, &cancelled1); err != nil {
		t.Fatal(err)
	}
	if err := d.X.NewQuery(`SELECT status::text, cancelled_at::text FROM subscriptions s
		JOIN import_records r ON r.target_id = s.id
		WHERE r.import_job_id = {:job}::uuid AND r.seq = 2`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Row(&status2, &cancelled2); err != nil {
		t.Fatal(err)
	}
	if status1 != "cancelled" || cancelled1 == nil || *cancelled1 != "2026-06-01" {
		t.Fatalf("filled subscription = %s/%v, want cancelled/2026-06-01", status1, cancelled1)
	}
	if status2 != "cancelled" || cancelled2 == nil || *cancelled2 != "2026-09-01" {
		t.Fatalf("new subscription = %s/%v, want cancelled/2026-09-01", status2, cancelled2)
	}
}

// A record's target_id has no foreign key: a placement deleted through the
// API leaves it dangling. The commit must not proceed on it silently — the
// record is marked stale and handed to the re-diff, and nothing is written.
func TestCommit_DanglingTargetStale(t *testing.T) {
	d := dbtest.New(t)
	client := commitinsertClient(t, d, "Acme", "15", nil)
	cand := commitinsertCandidate(t, d, "Mario", "Rossi")
	am := commitinsertAccountManager(t, d, "Rossi")
	p1 := commitinsertPlacement(t, d, client, cand, am, map[string]any{
		"signed": "2026-04-01", "start": "2026-05-01", "end": nil, "ral": "1000", "fee": "15",
	})

	id := setupImport(t, d, []map[string]any{{
		"client.name": "Acme", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
		"placement.start_date": "2026-05-01", "placement.ral": "1200", "placement.fee_percentage": "15",
	}})
	commitsetStatus(t, d, id, "commit_queued")

	// The target row is deleted through the API before the commit.
	if _, err := d.SQL.Exec(`DELETE FROM placements WHERE id = $1`, p1); err != nil {
		t.Fatal(err)
	}

	deps, rec, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if got := commitstatusOf(t, d, id); got != "diffing" {
		t.Fatalf("status = %q, want diffing", got)
	}
	if len(rec.scopes) != 1 || rec.scopes[0] != "stale" {
		t.Fatalf("re-diff scopes = %v, want [stale]", rec.scopes)
	}
	rs := commitrecords(t, d, id)
	if !rs[0].Stale || rs[0].CommittedAt != nil {
		t.Fatalf("dangling-target record: stale=%v committed=%v, want stale and uncommitted",
			rs[0].Stale, rs[0].CommittedAt != nil)
	}
	if got := count(t, d, `SELECT count(*) FROM placements`, dbx.Params{}); got != 0 {
		t.Fatalf("placements = %d, want 0 (nothing written)", got)
	}
	if got := count(t, d, `SELECT count(*) FROM notifications
		WHERE import_job_id = {:job}::uuid AND kind = 'conflicts_ready'`,
		dbx.Params{"job": id}); got != 1 {
		// The stale handover sends none: the re-diff's own finish is the
		// conflicts_ready the user sees.
		t.Fatalf("conflicts_ready notifications = %d, want 1", got)
	}
}

// The row that now occupies the record's natural key is NOT its diff-time
// target (another import committed there): the record's reviewed take_file
// decisions must not be applied to it. The record goes stale, the new row is
// untouched, C3 hands the record to the re-diff.
func TestCommit_ReplacedTargetStale(t *testing.T) {
	d := dbtest.New(t)
	client := commitinsertClient(t, d, "Acme", "15", nil)
	cand := commitinsertCandidate(t, d, "Mario", "Rossi")
	am := commitinsertAccountManager(t, d, "Rossi")
	p1 := commitinsertPlacement(t, d, client, cand, am, map[string]any{
		"signed": "2026-04-01", "start": "2026-05-01", "end": nil, "ral": "1000", "fee": "15",
	})

	id := setupImport(t, d, []map[string]any{{
		"client.name": "Acme", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
		"placement.start_date": "2026-05-01", "placement.ral": "1200", "placement.fee_percentage": "15",
	}})
	commitsetStatus(t, d, id, "commit_queued")

	// P1 is deleted and P2 takes the same natural key (another import).
	if _, err := d.SQL.Exec(`DELETE FROM placements WHERE id = $1`, p1); err != nil {
		t.Fatal(err)
	}
	p2 := commitinsertPlacement(t, d, client, cand, am, map[string]any{
		"signed": "2026-04-01", "start": "2026-05-01", "end": nil, "ral": "9999", "fee": "20",
	})

	deps, rec, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if got := commitstatusOf(t, d, id); got != "diffing" {
		t.Fatalf("status = %q, want diffing", got)
	}
	if len(rec.scopes) != 1 || rec.scopes[0] != "stale" {
		t.Fatalf("re-diff scopes = %v, want [stale]", rec.scopes)
	}
	rs := commitrecords(t, d, id)
	if !rs[0].Stale || rs[0].CommittedAt != nil {
		t.Fatalf("replaced-target record: stale=%v committed=%v, want stale and uncommitted",
			rs[0].Stale, rs[0].CommittedAt != nil)
	}
	// P2 was NOT updated by this record's take_file decisions.
	var ral, fee string
	if err := d.X.NewQuery(`SELECT ral::text, fee_percentage::text FROM placements WHERE id = {:p}::uuid`).
		Bind(dbx.Params{"p": p2}).WithContext(bg).Row(&ral, &fee); err != nil {
		t.Fatal(err)
	}
	if ral != "9999.00" || fee != "20.00" {
		t.Fatalf("replacement row = ral %s fee %s, want untouched 9999.00/20.00", ral, fee)
	}
}

// A create match whose attributes fail a cast or constraint (a bad fee
// string) no longer wedges the commit: the batch is redone one match at a
// time, the bad match is skipped and reported, the good ones are created, and
// the records referencing the skipped match end blocked.
func TestCommit_CreateBatchFallback(t *testing.T) {
	d := dbtest.New(t)
	rows := []map[string]any{
		{
			"client.name": "Alpha", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
			"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
			"placement.fee_percentage": "15",
		},
		{
			"client.name": "Beta", "candidate.first_name": "Luca", "candidate.last_name": "Bianchi",
			"account_manager.name": "Rossi", "placement.signed_at": "2026-04-02",
			"placement.fee_percentage": "15",
		},
	}
	id := setupImport(t, d, rows)

	// Force a value the parsers would never store: numeric(5,2) overflows.
	if _, err := d.X.NewQuery(`UPDATE import_matches
		SET attributes = jsonb_set(attributes, '{fee_percentage}', '"999.995"')
		WHERE import_job_id = {:job}::uuid AND entity = 'client' AND source_key = 'beta'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	commitsetStatus(t, d, id, "commit_queued")

	deps, _, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if got := commitstatusOf(t, d, id); got != "completed" {
		t.Fatalf("status = %q, want completed", got)
	}
	if got := count(t, d, `SELECT count(*) FROM clients`, dbx.Params{}); got != 1 {
		t.Fatalf("clients = %d, want 1 (only Alpha created)", got)
	}
	var badMatchID uuid.UUID
	if err := d.X.NewQuery(`SELECT id FROM import_matches
		WHERE import_job_id = {:job}::uuid AND entity = 'client' AND source_key = 'beta'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Row(&badMatchID); err != nil {
		t.Fatal(err)
	}
	if got := count(t, d, `SELECT count(*) FROM import_matches
		WHERE id = {:m}::uuid AND decision = 'create' AND matched_id IS NULL`,
		dbx.Params{"m": badMatchID}); got != 1 {
		t.Fatalf("bad match should stay uncreated (matched_id NULL), got %d", got)
	}
	// The report lists the failure.
	var report db.JSONB[map[string]any]
	if err := d.X.NewQuery(`SELECT report FROM import_jobs WHERE id = {:job}::uuid`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Row(&report); err != nil {
		t.Fatal(err)
	}
	failed, ok := report.V["created_failed"].([]any)
	if !ok || len(failed) != 1 {
		t.Fatalf("report.created_failed = %v, want exactly one entry", report.V["created_failed"])
	}
	entry, ok := failed[0].(map[string]any)
	if !ok || entry["match_id"] != badMatchID.String() || entry["entity"] != "client" {
		t.Fatalf("created_failed entry = %v, want the beta match", entry)
	}
	// The record referencing the skipped match is blocked, the other commits.
	rs := commitrecords(t, d, id)
	if rs[0].CommittedAt == nil || rs[0].BlockedReason != nil {
		t.Fatalf("Alpha's record = committed=%v blocked=%q, want committed and unblocked",
			rs[0].CommittedAt != nil, derefReason(rs[0].BlockedReason))
	}
	if rs[1].CommittedAt != nil || rs[1].BlockedReason == nil ||
		!strings.Contains(*rs[1].BlockedReason, "23502") {
		t.Fatalf("Beta's record = committed=%v blocked=%q, want blocked with a 23502-derived reason",
			rs[1].CommittedAt != nil, derefReason(rs[1].BlockedReason))
	}
	if got := committedCount(t, d, id); got != 1 {
		t.Fatalf("committed = %d, want 1", got)
	}
}

func derefReason(r *string) string {
	if r == nil {
		return ""
	}
	return *r
}

// A reviewed take_file decision that clears the cancelled date reactivates
// the subscription: cancelled_at goes NULL and the status follows.
func TestCommit_TakeFileClearsCancelledAt(t *testing.T) {
	d := dbtest.New(t)
	client := commitinsertClient(t, d, "Acme", "15", nil)
	// A cancelled subscription; the file's reviewed decision clears the date.
	existing := commitinsertSubscription(t, d, client, "300", 10, "2026-02-01", "2026-05-01")

	id := setupImport(t, d, []map[string]any{{
		"client.name": "Acme", "subscription.started_at": "2026-02-01",
		"subscription.amount": "300", "subscription.renewal_day": "10",
		"subscription.cancelled_at": "2026-06-01",
	}})
	commitsetStatus(t, d, id, "commit_queued")

	// Simulate the reviewed decision clearing the date: the take_file
	// conflict on cancelled_at stays, but the record's merged value is empty.
	if _, err := d.X.NewQuery(`UPDATE import_records
		SET data = data - 'subscription.cancelled_at'
		WHERE import_job_id = {:job}::uuid`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}

	deps, _, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if got := commitstatusOf(t, d, id); got != "completed" {
		t.Fatalf("status = %q, want completed", got)
	}
	var status string
	var cancelled *string
	if err := d.X.NewQuery(`SELECT status::text, cancelled_at::text FROM subscriptions WHERE id = {:s}::uuid`).
		Bind(dbx.Params{"s": existing}).WithContext(bg).Row(&status, &cancelled); err != nil {
		t.Fatal(err)
	}
	if status != "active" || cancelled != nil {
		t.Fatalf("subscription = %s/%v, want active with no cancelled date", status, cancelled)
	}
}
