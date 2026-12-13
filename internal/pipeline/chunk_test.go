// Tests of the process-chunk stage: plan application, validation and
// readiness flags, idempotent retries, the last-chunk resolve handoff and the
// cancelled-import guard.
package pipeline_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/jobs"
	"gyver/internal/pipeline"
	"gyver/internal/pipeline/plan"
	"gyver/internal/storage"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

var bg = context.Background()

// stagedRow is one staged_rows row as read back by the tests.
type stagedRow struct {
	RowNumber         int                        `db:"row_number"`
	Status            string                     `db:"status"`
	Data              db.JSONB[map[string]any]   `db:"data"`
	Extra             db.JSONB[map[string]any]   `db:"extra"`
	Issues            db.JSONB[[]map[string]any] `db:"issues"`
	PlacementReady    bool                       `db:"placement_ready"`
	SubscriptionReady bool                       `db:"subscription_ready"`
	RowHash           []byte                     `db:"row_hash"`
}

func stagedRows(t *testing.T, d *db.DB, chunkID uuid.UUID) []stagedRow {
	t.Helper()
	var rows []stagedRow
	if err := d.X.NewQuery(`SELECT row_number, status::text AS status, data, extra, issues,
		placement_ready, subscription_ready, row_hash
		FROM staged_rows WHERE chunk_id = {:c}::uuid ORDER BY row_number`).
		Bind(dbx.Params{"c": chunkID}).WithContext(bg).All(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func hasIssue(r stagedRow, code string) bool {
	for _, i := range r.Issues.V {
		if i["code"] == code {
			return true
		}
	}
	return false
}

// testPlan is a placement+subscription sheet plan used by most tests.
func testPlan() plan.Sheet {
	return plan.Sheet{
		Name:      "Data",
		Role:      plan.RoleRecords,
		HeaderRow: 1,
		Columns: []plan.Column{
			{Index: 0, Header: "Cliente", Target: plan.ClientName, Parser: plan.ParserText},
			{Index: 1, Header: "Nominativo", Target: plan.CandidateFullName, Parser: plan.ParserFullName},
			{Index: 2, Header: "Referente", Target: plan.AccountManagerName, Parser: plan.ParserText},
			{Index: 3, Header: "Firma", Target: plan.PlacementSignedAt, Parser: plan.ParserDate},
			{Index: 4, Header: "Inizio", Target: plan.PlacementStartDate, Parser: plan.ParserDate},
			{Index: 5, Header: "Fine", Target: plan.PlacementEndDate, Parser: plan.ParserDate},
			{Index: 6, Header: "RAL", Target: plan.PlacementRAL, Parser: plan.ParserMoney, ParserOptions: map[string]any{"locale": "it"}},
			{Index: 7, Header: "Percentuale", Target: plan.PlacementFeePercent, Parser: plan.ParserPercent, ParserOptions: map[string]any{"scale": "whole"}},
			{Index: 8, Header: "Quota", Target: plan.SubscriptionAmount, Parser: plan.ParserMoney, ParserOptions: map[string]any{"locale": "it"}},
			{Index: 9, Header: "Billing day", Target: plan.SubscriptionRenewDay, Parser: plan.ParserInt},
			{Index: 10, Header: "Sottoscritto il", Target: plan.SubscriptionStartedAt, Parser: plan.ParserDate},
		},
		Defaults: map[plan.Target]string{},
	}
}

func chunkinsertImport(t *testing.T, d *db.DB, status string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_jobs
		(id, upload_id, storage_key, file_name, file_ext, file_size, status)
		VALUES ({:id}::uuid, {:up}, {:key}, 't.xlsx', 'xlsx', 10, {:status}::import_status)`).
		Bind(dbx.Params{"id": id, "up": uuid.NewString(),
			"key": "imports/" + id.String() + "/source.xlsx", "status": status}).
		WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

func setTotalChunks(t *testing.T, d *db.DB, id uuid.UUID, n int) {
	t.Helper()
	if _, err := d.X.NewQuery(`UPDATE import_jobs SET total_chunks = {:n} WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"n": n, "id": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
}

func chunkinsertSheet(t *testing.T, d *db.DB, jobID uuid.UUID, index int, p plan.Sheet) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_sheets
		(id, import_job_id, sheet_index, sheet_name, role, header_row, plan, plan_source)
		VALUES ({:id}::uuid, {:job}::uuid, {:idx}, {:name}, {:role}::sheet_role, {:header}, {:plan}::jsonb, 'llm')`).
		Bind(dbx.Params{
			"id": id, "job": jobID, "idx": index, "name": p.Name, "role": string(p.Role),
			"header": p.HeaderRow, "plan": db.JSONB[plan.Sheet]{V: p},
		}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

func chunkinsertChunk(t *testing.T, d *db.DB, jobID, sheetID uuid.UUID, index int, key string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_chunks
		(id, import_job_id, import_sheet_id, chunk_index, first_row, last_row, storage_key)
		VALUES ({:id}::uuid, {:job}::uuid, {:sheet}::uuid, {:idx}, 1, 1, {:key})`).
		Bind(dbx.Params{"id": id, "job": jobID, "sheet": sheetID, "idx": index, "key": key}).
		WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

// rowRecord is one data row of a chunk file: spreadsheet row number plus the
// raw values by column index.
type rowRecord struct {
	rowNumber int
	values    map[int]string
}

func row(n int, values ...string) rowRecord {
	m := map[int]string{}
	for i, v := range values {
		m[i] = v
	}
	return rowRecord{rowNumber: n, values: m}
}

// writeChunkFile writes a chunk file in the split stage's format: a gzipped
// CSV whose header is __row followed by the plan's kept column indexes.
func writeChunkFile(t *testing.T, store storage.Storage, key string, p plan.Sheet, rows []rowRecord) {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	cw := csv.NewWriter(gw)

	header := []string{"__row"}
	for _, c := range p.Columns {
		header = append(header, "c"+strconv.Itoa(c.Index))
	}
	if err := cw.Write(header); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		rec := []string{strconv.Itoa(r.rowNumber)}
		for i := range p.Columns {
			rec = append(rec, r.values[i])
		}
		if err := cw.Write(rec); err != nil {
			t.Fatal(err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(bg, key, &buf); err != nil {
		t.Fatal(err)
	}
}

// chunkdeps is a recording pipeline.ChunkDeps for direct pipeline.RunChunk calls.
type chunkdeps struct {
	pipeline.ChunkDeps
	resolveCalls []uuid.UUID
	completions  int
}

func chunknewDeps(d *db.DB, store storage.Storage, cfg config.Config) *chunkdeps {
	out := &chunkdeps{}
	out.ChunkDeps = pipeline.ChunkDeps{
		DB:    d,
		Store: store,
		Cfg:   cfg,
		EnqueueResolve: func(ctx context.Context, tx *db.Tx, id uuid.UUID) error {
			out.resolveCalls = append(out.resolveCalls, id)
			return nil
		},
		Complete: func(ctx context.Context, tx *db.Tx) error {
			out.completions++
			return nil
		},
	}
	return out
}

type chunkcounters struct {
	Processed  int64 `db:"processed_rows"`
	Valid      int64 `db:"valid_rows"`
	Review     int64 `db:"needs_review_rows"`
	Errors     int64 `db:"error_rows"`
	DoneChunks int   `db:"done_chunks"`
	Total      *int  `db:"total_chunks"`
}

func chunkreadCounters(t *testing.T, d *db.DB, id uuid.UUID) chunkcounters {
	t.Helper()
	var c chunkcounters
	if err := d.X.NewQuery(`SELECT processed_rows, valid_rows, needs_review_rows, error_rows,
		done_chunks, total_chunks FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).One(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

func chunkStatus(t *testing.T, d *db.DB, id uuid.UUID) (string, int) {
	t.Helper()
	var r struct {
		Status   string `db:"status"`
		Attempts int    `db:"attempts"`
	}
	if err := d.X.NewQuery(`SELECT status::text AS status, attempts FROM import_chunks WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).One(&r); err != nil {
		t.Fatal(err)
	}
	return r.Status, r.Attempts
}

func chunkstatusOf(t *testing.T, d *db.DB, id uuid.UUID) string {
	t.Helper()
	var s string
	if err := d.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).Row(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// setupChunk prepares an import in the given status with one sheet at index 2
// and one chunk holding rows.
func setupChunk(t *testing.T, d *db.DB, store storage.Storage, status string, p plan.Sheet, rows []rowRecord, defaults map[plan.Target]string) (uuid.UUID, uuid.UUID, uuid.UUID, *chunkdeps) {
	t.Helper()
	jobID := chunkinsertImport(t, d, status)
	if defaults != nil {
		p.Defaults = defaults
	}
	sheetID := chunkinsertSheet(t, d, jobID, 2, p)
	key := fmt.Sprintf("imports/%s/chunks/2/0.csv.gz", jobID)
	writeChunkFile(t, store, key, p, rows)
	chunkID := chunkinsertChunk(t, d, jobID, sheetID, 0, key)
	setTotalChunks(t, d, jobID, 1)
	return jobID, sheetID, chunkID, chunknewDeps(d, store, config.Config{DataDir: t.TempDir()})
}

func runChunk(chunkdeps pipeline.ChunkDeps, jobID uuid.UUID, sheetIndex, chunkIndex, attempt int) error {
	return pipeline.RunChunk(bg, chunkdeps, pipeline.ProcessChunkArgs{
		ImportJobID: jobID, SheetIndex: sheetIndex, ChunkIndex: chunkIndex,
	}, attempt)
}

// TestChunk_AccountManagerFullName: an account_manager.name column with the
// full_name parser must land as one string on account_manager.name —
// storeValue used to route every FullName to the candidate's first/last,
// dropping the AM and polluting the candidate's name (found live on the
// first real-model run).
func TestChunk_AccountManagerFullName(t *testing.T) {
	d := dbtest.New(t)
	store := storage.NewLocal(t.TempDir())
	p := testPlan()
	// "Referente" is the AM column; switch it to the full_name parser like
	// the real plans (Commerciale, Gestore, Sales, Account manager, …).
	for i := range p.Columns {
		if p.Columns[i].Target == plan.AccountManagerName {
			p.Columns[i].Parser = plan.ParserFullName
		}
	}
	rows := []rowRecord{
		row(2, "ACME spa", "Rossi Mario", "Bianchi Luca", "2026-03-01", "2026-05-01", "2026-12-31", "35000,50", "15", "1200,50", "15", "2026-01-01"),
	}
	jobID, _, chunkID, chunkdeps := setupChunk(t, d, store, "processing", p, rows, nil)

	if err := runChunk(chunkdeps.ChunkDeps, jobID, 2, 0, 1); err != nil {
		t.Fatalf("pipeline.RunChunk: %v", err)
	}
	staged := stagedRows(t, d, chunkID)
	if len(staged) != 1 {
		t.Fatalf("staged rows = %d, want 1", len(staged))
	}
	got := staged[0].Data.V
	if got["account_manager.name"] != "Bianchi Luca" {
		t.Errorf("account_manager.name = %v, want the full name as one string", got["account_manager.name"])
	}
	if got["candidate.first_name"] != "Rossi" || got["candidate.last_name"] != "Mario" {
		t.Errorf("candidate name polluted by the AM column: %v", got)
	}
}

// TestChunk_IdempotentRetry: running the same chunk twice stages its rows once
// and adds the chunkcounters once; the second run exits before writing.
func TestChunk_IdempotentRetry(t *testing.T) {
	d := dbtest.New(t)
	store := storage.NewLocal(t.TempDir())
	p := testPlan()
	rows := []rowRecord{
		row(2, "ACME spa", "Rossi Mario", "Bianchi Luca", "2026-03-01", "2026-05-01", "2026-12-31", "35000,50", "15", "1200,50", "15", "2026-01-01"),
		row(3, "Beta srl", "Verdi Anna", "Bianchi Luca", "2026-03-01", "2026-05-01", "2026-12-31", "40000", "10", "800", "20", "2026-02-01"),
	}
	jobID, _, chunkID, chunkdeps := setupChunk(t, d, store, "processing", p, rows, nil)

	if err := runChunk(chunkdeps.ChunkDeps, jobID, 2, 0, 1); err != nil {
		t.Fatalf("first pipeline.RunChunk: %v", err)
	}
	first := stagedRows(t, d, chunkID)
	if len(first) != 2 {
		t.Fatalf("staged rows = %d, want 2", len(first))
	}
	if first[0].Status != "valid" || first[1].Status != "valid" {
		t.Fatalf("row statuses = %q / %q, want valid / valid", first[0].Status, first[1].Status)
	}
	// The full_name column is split into the two candidate targets.
	if first[0].Data.V["candidate.first_name"] != "Rossi" ||
		first[0].Data.V["candidate.last_name"] != "Mario" {
		t.Fatalf("full_name not split: %v", first[0].Data.V)
	}
	// Money and dates are canonical strings.
	// Money is a plain decimal string via decimal.String() (shopspring trims
	// trailing zeros: "35000.50" canonicalizes to "35000.5").
	if first[0].Data.V["placement.ral"] != "35000.5" {
		t.Fatalf("ral = %v, want the decimal string 35000.5", first[0].Data.V["placement.ral"])
	}
	if first[0].Data.V["placement.start_date"] != "2026-05-01" {
		t.Fatalf("start_date = %v, want the ISO date", first[0].Data.V["placement.start_date"])
	}
	if len(first[0].RowHash) != 32 {
		t.Fatalf("row_hash = %x, want 32 bytes", first[0].RowHash)
	}
	c1 := chunkreadCounters(t, d, jobID)
	if c1.Processed != 2 || c1.Valid != 2 || c1.DoneChunks != 1 {
		t.Fatalf("chunkcounters after first run = %+v", c1)
	}
	st, attempts := chunkStatus(t, d, chunkID)
	if st != "done" || attempts != 1 {
		t.Fatalf("chunk status = %s attempts = %d, want done/1", st, attempts)
	}

	// Second run: exit nil, write nothing, chunkcounters unchanged.
	if err := runChunk(chunkdeps.ChunkDeps, jobID, 2, 0, 2); err != nil {
		t.Fatalf("second pipeline.RunChunk: %v", err)
	}
	if got := len(stagedRows(t, d, chunkID)); got != 2 {
		t.Fatalf("staged rows after retry = %d, want 2", got)
	}
	c2 := chunkreadCounters(t, d, jobID)
	if c2.Processed != c1.Processed || c2.Valid != c1.Valid || c2.Review != c1.Review ||
		c2.Errors != c1.Errors || c2.DoneChunks != c1.DoneChunks {
		t.Fatalf("chunkcounters changed on retry: %+v vs %+v", c2, c1)
	}
	if st, attempts := chunkStatus(t, d, chunkID); st != "done" || attempts != 1 {
		t.Fatalf("chunk status/attempts after retry = %s/%d, want done/1", st, attempts)
	}
}

// TestChunk_ReadinessFlags: an end-before-start row is not placement_ready and
// carries the issue; a renewal day of 31 is not subscription_ready.
func TestChunk_ReadinessFlags(t *testing.T) {
	d := dbtest.New(t)
	store := storage.NewLocal(t.TempDir())
	p := testPlan()
	rows := []rowRecord{
		// End before start: placement not ready, subscription fine.
		row(2, "ACME spa", "Rossi Mario", "Bianchi Luca", "2026-03-01", "2026-05-01", "2026-04-01", "35000,50", "15", "1200,50", "15", "2026-01-01"),
		// Renewal day 31: subscription not ready, placement fine.
		row(3, "Beta srl", "Verdi Anna", "Bianchi Luca", "2026-03-01", "2026-05-01", "2026-12-31", "40000", "10", "800", "31", "2026-01-01"),
	}
	jobID, _, chunkID, chunkdeps := setupChunk(t, d, store, "processing", p, rows, nil)

	if err := runChunk(chunkdeps.ChunkDeps, jobID, 2, 0, 1); err != nil {
		t.Fatalf("pipeline.RunChunk: %v", err)
	}
	rs := stagedRows(t, d, chunkID)
	if len(rs) != 2 {
		t.Fatalf("staged rows = %d, want 2", len(rs))
	}

	if rs[0].PlacementReady {
		t.Fatal("row 1 (end before start) is placement_ready, want false")
	}
	if !hasIssue(rs[0], "end_before_start") {
		t.Fatalf("row 1 issues %v miss end_before_start", rs[0].Issues.V)
	}
	if !rs[0].SubscriptionReady {
		t.Fatal("row 1 subscription_ready = false, want true")
	}
	if rs[0].Status != "needs_review" {
		t.Fatalf("row 1 status = %q, want needs_review", rs[0].Status)
	}

	if rs[1].SubscriptionReady {
		t.Fatal("row 2 (renewal day 31) is subscription_ready, want false")
	}
	if !hasIssue(rs[1], "renewal_day_out_of_range") {
		t.Fatalf("row 2 issues %v miss renewal_day_out_of_range", rs[1].Issues.V)
	}
	if !rs[1].PlacementReady {
		t.Fatal("row 2 placement_ready = false, want true")
	}
	if rs[1].Status != "needs_review" {
		t.Fatalf("row 2 status = %q, want needs_review", rs[1].Status)
	}

	c := chunkreadCounters(t, d, jobID)
	if c.Review != 2 || c.Valid != 0 || c.Processed != 2 {
		t.Fatalf("chunkcounters = %+v, want 2 needs_review", c)
	}
}

// TestChunk_SheetDefaultsFillMissing: a sheet default supplies a missing value
// and counts toward readiness.
func TestChunk_SheetDefaultsFillMissing(t *testing.T) {
	d := dbtest.New(t)
	store := storage.NewLocal(t.TempDir())
	p := testPlan()
	// No fee percentage column value in the row; the sheet default fills it.
	rows := []rowRecord{
		row(2, "ACME spa", "Rossi Mario", "Bianchi Luca", "2026-03-01", "2026-05-01", "2026-12-31", "35000,50", "", "", "", ""),
	}
	defaults := map[plan.Target]string{plan.PlacementFeePercent: "15"}
	jobID, _, chunkID, chunkdeps := setupChunk(t, d, store, "processing", p, rows, defaults)

	if err := runChunk(chunkdeps.ChunkDeps, jobID, 2, 0, 1); err != nil {
		t.Fatalf("pipeline.RunChunk: %v", err)
	}
	rs := stagedRows(t, d, chunkID)
	if len(rs) != 1 {
		t.Fatalf("staged rows = %d, want 1", len(rs))
	}
	if rs[0].Data.V["placement.fee_percentage"] != "15" {
		t.Fatalf("default fee percentage not applied: %v", rs[0].Data.V)
	}
	if !rs[0].PlacementReady {
		t.Fatalf("row is not placement_ready with the default applied: %v", rs[0].Issues.V)
	}
}

// TestChunk_CancelledImportStops: with the import cancelled the chunk writes
// nothing and returns nil.
func TestChunk_CancelledImportStops(t *testing.T) {
	d := dbtest.New(t)
	store := storage.NewLocal(t.TempDir())
	p := testPlan()
	rows := []rowRecord{row(2, "ACME spa", "Rossi Mario")}
	jobID, _, chunkID, chunkdeps := setupChunk(t, d, store, "cancelled", p, rows, nil)

	if err := runChunk(chunkdeps.ChunkDeps, jobID, 2, 0, 1); err != nil {
		t.Fatalf("pipeline.RunChunk on cancelled import: %v", err)
	}
	if got := stagedRows(t, d, chunkID); len(got) != 0 {
		t.Fatalf("staged rows written on cancelled import: %d", len(got))
	}
	if st, _ := chunkStatus(t, d, chunkID); st != "pending" {
		t.Fatalf("chunk status = %q, want pending", st)
	}
	c := chunkreadCounters(t, d, jobID)
	if c.Processed != 0 || c.DoneChunks != 0 {
		t.Fatalf("chunkcounters changed on cancelled import: %+v", c)
	}
	if chunkdeps.completions != 0 {
		t.Fatal("completion was requested for a cancelled import")
	}
}

// TestFailTerminal_OnlyOnFinalAttempt: a chunk that errors on an attempt that
// is NOT the job's last one returns the raw error (River retries it) and the
// import keeps processing; on the final attempt the terminal rule applies
// (import failed with the error, nothing retried) — mirroring the commit
// stage's pattern. The failure here is a chunk file gone from the store.
func TestFailTerminal_OnlyOnFinalAttempt(t *testing.T) {
	d := dbtest.New(t)
	store := storage.NewLocal(t.TempDir())
	p := testPlan()
	rows := []rowRecord{row(2, "ACME spa", "Rossi Mario")}
	jobID, _, chunkID, chunkdeps := setupChunk(t, d, store, "processing", p, rows, nil)
	if err := store.Delete(bg, fmt.Sprintf("imports/%s/chunks/2/0.csv.gz", jobID)); err != nil {
		t.Fatal(err)
	}

	// Attempt 1 of 5: the error goes back to River; the import is untouched.
	err := runChunk(chunkdeps.ChunkDeps, jobID, 2, 0, 1)
	if err == nil {
		t.Fatal("first attempt with a missing chunk file must return the error")
	}
	if got := chunkstatusOf(t, d, jobID); got != "processing" {
		t.Fatalf("status = %q after a non-final failure, want processing (import not failed)", got)
	}
	if st, _ := chunkStatus(t, d, chunkID); st != "pending" {
		t.Fatalf("chunk status = %q, want pending", st)
	}

	// Final attempt: the import fails and the error is stored.
	chunkdeps.IsFinalAttempt = true
	if err := runChunk(chunkdeps.ChunkDeps, jobID, 2, 0, 5); err != nil {
		t.Fatalf("final attempt: %v", err)
	}
	if got := chunkstatusOf(t, d, jobID); got != "failed" {
		t.Fatalf("status = %q, want failed after the final attempt", got)
	}
	var e string
	if err := d.X.NewQuery(`SELECT COALESCE(error, '') FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": jobID}).WithContext(bg).Row(&e); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e, "chunk failed") {
		t.Fatalf("error = %q, want a chunk stage failure", e)
	}
	var notifs int
	if err := d.X.NewQuery(`SELECT count(*) FROM notifications
		WHERE import_job_id = {:id}::uuid AND kind = 'failed'`).
		Bind(dbx.Params{"id": jobID}).WithContext(bg).Row(&notifs); err != nil {
		t.Fatal(err)
	}
	if notifs != 1 {
		t.Fatalf("failed notifications = %d, want 1", notifs)
	}
}

// TestChunk_LastChunkEnqueuesResolveOnce: four chunks running concurrently
// through real River workers produce exactly one ResolveArgs job and leave
// the import in resolving.
func TestChunk_LastChunkEnqueuesResolveOnce(t *testing.T) {
	d := dbtest.New(t)
	store := storage.NewLocal(t.TempDir())
	p := testPlan()

	jobID := chunkinsertImport(t, d, "processing")
	sheetID := chunkinsertSheet(t, d, jobID, 0, p)
	setTotalChunks(t, d, jobID, 4)
	for i := 0; i < 4; i++ {
		key := fmt.Sprintf("imports/%s/chunks/0/%d.csv.gz", jobID, i)
		writeChunkFile(t, store, key, p, []rowRecord{
			row(i+2, fmt.Sprintf("Cliente %d", i), "Rossi Mario", "Bianchi Luca", "2026-03-01", "2026-05-01", "2026-12-31", "35000,50", "15", "1200,50", "15", "2026-01-01"),
		})
		chunkinsertChunk(t, d, jobID, sheetID, i, key)
	}

	importerDeps := &pipeline.Deps{DB: d, Store: store, Cfg: config.Config{DataDir: t.TempDir()}}
	ws := river.NewWorkers()
	pipeline.Register(ws, importerDeps)
	rc, err := jobs.New(d, jobs.Config{Workers: ws, ChunkWorkers: 4, Work: true})
	if err != nil {
		t.Fatal(err)
	}
	importerDeps.River = rc

	ctx, cancel := context.WithTimeout(bg, 20*time.Second)
	defer cancel()
	if err := jobs.Start(ctx, rc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rc.Stop(context.Background()) })

	for i := 0; i < 4; i++ {
		if _, err := rc.Insert(ctx, pipeline.ProcessChunkArgs{
			ImportJobID: jobID, SheetIndex: 0, ChunkIndex: i,
		}, nil); err != nil {
			t.Fatal(err)
		}
	}

	// Wait until every chunk job has completed.
	deadline := time.Now().Add(15 * time.Second)
	for {
		var pending int
		if err := d.X.NewQuery(`SELECT count(*) FROM river_job
			WHERE kind = 'process_chunk' AND args->>'import_job_id' = {:id} AND state != {:done}`).
			Bind(dbx.Params{"id": jobID.String(), "done": rivertype.JobStateCompleted}).
			WithContext(ctx).Row(&pending); err != nil {
			t.Fatal(err)
		}
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("chunk jobs did not complete in time")
		}
		time.Sleep(50 * time.Millisecond)
	}

	var resolves int
	if err := d.X.NewQuery(`SELECT count(*) FROM river_job WHERE kind = 'resolve' AND args->>'import_job_id' = {:id}`).
		Bind(dbx.Params{"id": jobID.String()}).WithContext(ctx).Row(&resolves); err != nil {
		t.Fatal(err)
	}
	if resolves != 1 {
		t.Fatalf("ResolveArgs jobs enqueued = %d, want 1", resolves)
	}
	// The real invariant of the last chunk: exactly one resolve job enqueued
	// and the import past processing. The resolve worker runs concurrently
	// with this assertion, so it may already have moved the import on to
	// awaiting_matches — both states are the expected outcome; anything else
	// is a regression.
	if got := chunkstatusOf(t, d, jobID); got != "resolving" && got != "awaiting_matches" {
		t.Fatalf("status = %q, want resolving or awaiting_matches", got)
	}
	if c := chunkreadCounters(t, d, jobID); c.DoneChunks != 4 || c.Processed != 4 {
		t.Fatalf("chunkcounters = %+v, want 4 done chunks / 4 rows", c)
	}
}
