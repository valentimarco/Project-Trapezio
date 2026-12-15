// Tests of the diff stage (design doc, Stage 4b): build import_records from
// the ready staged rows (duplicates merged per field, last non-null in
// workbook order), within-file and database-vs-file conflicts, target
// lookups, expected snapshots, the post-commit check (blocked_reason), the
// stale-scope re-diff with carried-over choices, and the handoff to
// awaiting_commit.
package pipeline_test

import (
	"context"
	"encoding/json"
	"fmt"
	"gyver/internal/pipeline"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/pipeline/plan"
	"gyver/internal/pipeline/reader"
	"gyver/internal/storage"
)

// ---------- shared helpers (same shape as the resolve/split tests) ----------

func diffinsertImport(t *testing.T, d *db.DB, status string) uuid.UUID {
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

func diffinsertSheet(t *testing.T, d *db.DB, jobID uuid.UUID, index int) uuid.UUID {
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

func diffinsertChunk(t *testing.T, d *db.DB, jobID, sheetID uuid.UUID) uuid.UUID {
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

// diffstageRow writes one staged_rows row directly: diff reads the parsed data
// the chunk stage left behind, it never sees the source file.
func diffstageRow(t *testing.T, d *db.DB, jobID, sheetID, chunkID uuid.UUID, rowNumber int, data map[string]any) {
	t.Helper()
	if _, err := d.X.NewQuery(`INSERT INTO staged_rows
		(import_sheet_id, row_number, import_job_id, chunk_id, row_hash, status, data,
		 placement_ready, subscription_ready)
		VALUES ({:sheet}::uuid, {:rn}, {:job}::uuid, {:chunk}::uuid, ''::bytea, 'valid', {:data}::jsonb,
		 true, false)`).
		Bind(dbx.Params{"sheet": sheetID, "rn": rowNumber, "job": jobID,
			"chunk": chunkID, "data": db.JSONB[map[string]any]{V: data}}).
		WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
}

func diffinsertClient(t *testing.T, d *db.DB, name, fee string, billing map[string]any) uuid.UUID {
	t.Helper()
	if billing == nil {
		billing = map[string]any{}
	}
	var id uuid.UUID
	if err := d.X.NewQuery(`INSERT INTO clients (name, fee_percentage, billing_config)
		VALUES ({:name}, {:fee}::numeric, {:bc}::jsonb) RETURNING id`).
		Bind(dbx.Params{"name": name, "fee": fee,
			"bc": db.JSONB[map[string]any]{V: billing}}).WithContext(bg).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func diffinsertCandidate(t *testing.T, d *db.DB, first, last, birth *string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := d.X.NewQuery(`INSERT INTO candidates (first_name, last_name, birth_date)
		VALUES ({:first}, {:last}, {:birth}::date) RETURNING id`).
		Bind(dbx.Params{"first": first, "last": last, "birth": birth}).WithContext(bg).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func diffinsertAccountManager(t *testing.T, d *db.DB, name, email string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	var emailAny any
	if email == "" {
		emailAny = nil
	} else {
		emailAny = email
	}
	if err := d.X.NewQuery(`INSERT INTO account_managers (name, email)
		VALUES ({:name}, {:email}) RETURNING id`).
		Bind(dbx.Params{"name": name, "email": emailAny}).WithContext(bg).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func diffinsertPlacement(t *testing.T, d *db.DB, clientID, candID, amID uuid.UUID, cols map[string]any) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := d.X.NewQuery(fmt.Sprintf(`INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, end_date, ral, fee_percentage)
		VALUES ({:c}::uuid, {:k}::uuid, {:a}::uuid, {:signed}::date, {:start}::date, {:end}::date,
		 {:ral}::numeric, {:fee}::numeric) RETURNING id`)).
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

func diffinsertSubscription(t *testing.T, d *db.DB, clientID uuid.UUID, amount string, renewalDay int, started, cancelled any) uuid.UUID {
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

func diffstatusOf(t *testing.T, d *db.DB, id uuid.UUID) string {
	t.Helper()
	var s string
	if err := d.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).Row(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// toDiffing moves the import from awaiting_matches to diffing directly (the
// POST /diff gate is the handler's business, the job only checks its own state).
func toDiffing(t *testing.T, d *db.DB, id uuid.UUID) {
	t.Helper()
	if _, err := d.X.NewQuery(`UPDATE import_jobs SET status = 'diffing' WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
}

// resolveStaged runs the resolve stage over the hand-staged rows and leaves
// the import in awaiting_matches.
func resolveStaged(t *testing.T, d *db.DB, id uuid.UUID) {
	t.Helper()
	deps := pipeline.ResolveDeps{DB: d, Complete: func(ctx context.Context, tx *db.Tx) error { return nil }}
	if err := pipeline.RunResolve(bg, deps, id); err != nil {
		t.Fatalf("pipeline.RunResolve: %v", err)
	}
	if got := diffstatusOf(t, d, id); got != "awaiting_matches" {
		t.Fatalf("status after resolve = %q, want awaiting_matches", got)
	}
}

// decideAllPending plays review step 2: every match left pending by resolve
// (similar names in a 1,700-candidate file always have suggestions) is decided
// as create — the test database has no entities at all.
func decideAllPending(t *testing.T, d *db.DB, id uuid.UUID) {
	t.Helper()
	if _, err := d.X.NewQuery(`UPDATE import_matches
		SET decision = 'create', decided_at = now()
		WHERE import_job_id = {:job}::uuid AND decision = 'pending'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
}

func diffrunDiff(t *testing.T, d *db.DB, id uuid.UUID, scope string) {
	t.Helper()
	deps := pipeline.DiffDeps{DB: d, Complete: func(ctx context.Context, tx *db.Tx) error { return nil }}
	if err := pipeline.RunDiff(bg, deps, pipeline.DiffArgs{ImportJobID: id, Scope: scope}); err != nil {
		t.Fatalf("pipeline.RunDiff: %v", err)
	}
}

// recordRow is one import_records row as read back by the tests.
type recordRow struct {
	Seq                   int64                    `db:"seq"`
	Kind                  string                   `db:"kind"`
	ClientMatchID         *uuid.UUID               `db:"client_match_id"`
	CandidateMatchID      *uuid.UUID               `db:"candidate_match_id"`
	AccountManagerMatchID *uuid.UUID               `db:"account_manager_match_id"`
	ClientID              *uuid.UUID               `db:"client_id"`
	CandidateID           *uuid.UUID               `db:"candidate_id"`
	AccountManagerID      *uuid.UUID               `db:"account_manager_id"`
	Data                  db.JSONB[map[string]any] `db:"data"`
	SourceRows            []int32                  `db:"source_rows"`
	TargetID              *uuid.UUID               `db:"target_id"`
	Expected              db.JSONB[map[string]any] `db:"expected"`
	Stale                 bool                     `db:"stale"`
	BlockedReason         *string                  `db:"blocked_reason"`
}

func diffrecords(t *testing.T, d *db.DB, jobID uuid.UUID) []recordRow {
	t.Helper()
	var out []recordRow
	if err := d.X.NewQuery(`SELECT seq, kind::text AS kind, client_match_id, candidate_match_id,
		account_manager_match_id, client_id, candidate_id, account_manager_id, data, source_rows,
		target_id, expected, stale, blocked_reason
		FROM import_records WHERE import_job_id = {:job}::uuid ORDER BY seq`).
		Bind(dbx.Params{"job": jobID}).WithContext(bg).All(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func recordsOf(t *testing.T, d *db.DB, jobID uuid.UUID, kind, clientKey, candKey, key string) []recordRow {
	t.Helper()
	var out []recordRow
	if err := d.X.NewQuery(`SELECT r.seq, r.kind::text AS kind, r.client_match_id, r.candidate_match_id,
		r.account_manager_match_id, r.client_id, r.candidate_id, r.account_manager_id, r.data, r.source_rows,
		r.target_id, r.expected, r.stale, r.blocked_reason
		FROM import_records r
		JOIN import_matches cm ON cm.id = r.client_match_id
		LEFT JOIN import_matches km ON km.id = r.candidate_match_id
		WHERE r.import_job_id = {:job}::uuid AND r.kind = {:kind}::record_kind
		  AND cm.source_key = {:ck} AND (km.source_key = norm_person({:kk}, '') OR ({:kk} = '' AND km.id IS NULL))
		  AND (CASE WHEN r.kind = 'placement' THEN r.data->>'placement.signed_at'
		            ELSE r.data->>'subscription.started_at' END) = {:key}`).
		Bind(dbx.Params{"job": jobID, "kind": kind, "ck": clientKey, "kk": candKey, "key": key}).
		WithContext(bg).All(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// conflictRow is one import_conflicts row as read back by the tests.
type conflictRow struct {
	Kind        string                     `db:"kind"`
	Entity      string                     `db:"entity"`
	EntityID    *uuid.UUID                 `db:"entity_id"`
	RecordSeq   *int64                     `db:"record_seq"`
	ImportMatch *uuid.UUID                 `db:"import_match_id"`
	Field       string                     `db:"field"`
	DbValue     *string                    `db:"db_value"`
	FileValue   *string                    `db:"file_value"`
	Options     db.JSONB[[]map[string]any] `db:"options"`
	ChosenValue *string                    `db:"chosen_value"`
	SourceRows  []int32                    `db:"source_rows"`
	Decision    *string                    `db:"decision"`
	DecidedAt   *time.Time                 `db:"decided_at"`
}

func conflicts(t *testing.T, d *db.DB, jobID uuid.UUID) []conflictRow {
	t.Helper()
	var out []conflictRow
	if err := d.X.NewQuery(`SELECT kind::text AS kind, entity::text AS entity, entity_id, record_seq,
		import_match_id, field, db_value, file_value, options, chosen_value, source_rows,
		decision::text AS decision, decided_at
		FROM import_conflicts WHERE import_job_id = {:job}::uuid
		ORDER BY record_seq NULLS FIRST, import_match_id, field`).
		Bind(dbx.Params{"job": jobID}).WithContext(bg).All(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func matchOf(t *testing.T, d *db.DB, jobID uuid.UUID, entity, key string) struct {
	ID         uuid.UUID                `db:"id"`
	Decision   string                   `db:"decision"`
	MatchedID  *uuid.UUID               `db:"matched_id"`
	Attributes db.JSONB[map[string]any] `db:"attributes"`
	Expected   db.JSONB[map[string]any] `db:"expected"`
	Stale      bool                     `db:"stale"`
} {
	t.Helper()
	var out struct {
		ID         uuid.UUID                `db:"id"`
		Decision   string                   `db:"decision"`
		MatchedID  *uuid.UUID               `db:"matched_id"`
		Attributes db.JSONB[map[string]any] `db:"attributes"`
		Expected   db.JSONB[map[string]any] `db:"expected"`
		Stale      bool                     `db:"stale"`
	}
	if err := d.X.NewQuery(`SELECT id, decision::text AS decision, matched_id, attributes, expected, stale
		FROM import_matches WHERE import_job_id = {:job}::uuid AND entity = {:entity}::match_entity
		AND source_key = {:key}`).
		Bind(dbx.Params{"job": jobID, "entity": entity, "key": key}).WithContext(bg).One(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func notificationTitles(t *testing.T, d *db.DB, jobID uuid.UUID) []string {
	t.Helper()
	var rows []struct {
		Title string `db:"title"`
	}
	if err := d.X.NewQuery(`SELECT title FROM notifications WHERE import_job_id = {:job}::uuid
		AND kind = 'conflicts_ready' ORDER BY created_at`).
		Bind(dbx.Params{"job": jobID}).WithContext(bg).All(&rows); err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Title
	}
	return out
}

func countSQL(t *testing.T, d *db.DB, q string, params dbx.Params) int {
	t.Helper()
	var n int
	if err := d.X.NewQuery(q).Bind(params).WithContext(bg).Row(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// optionValues pulls the "value" entries out of a conflict's options.
func optionValues(c conflictRow) []string {
	var out []string
	for _, o := range c.Options.V {
		if v, ok := o["value"].(string); ok {
			out = append(out, v)
		}
	}
	return out
}

// ---------- Test 1: duplicates across sheets merge (worst.xlsx fixture) ----------

type difffixtureFile struct {
	File   string             `json:"file"`
	Sheets []difffixtureSheet `json:"sheets"`
}

type difffixtureSheet struct {
	Name      string            `json:"name"`
	Role      string            `json:"role"`
	HeaderRow int               `json:"header_row"`
	Columns   map[string]string `json:"columns"`
}

func diffloadFixture(t *testing.T) difffixtureFile {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../testdata/fixtures", "worst.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f difffixtureFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func diffparserForTarget(t plan.Target) (plan.Parser, map[string]any) {
	switch t {
	case plan.PlacementRAL, plan.PlacementFeeAmount, plan.SubscriptionAmount:
		return plan.ParserMoney, map[string]any{"locale": "it"}
	case plan.ClientFeePercentage, plan.PlacementFeePercent:
		return plan.ParserPercent, map[string]any{"scale": "whole"}
	case plan.SubscriptionRenewDay:
		return plan.ParserInt, nil
	case plan.PlacementFeeInvoiced, plan.ClientRequiresPO:
		return plan.ParserBool, nil
	case plan.AccountManagerEmail, plan.ClientCourtesyEmails:
		return plan.ParserEmailList, nil
	case plan.CandidateFullName:
		return plan.ParserFullName, nil
	case plan.PlacementSignedAt, plan.PlacementStartDate, plan.PlacementEndDate,
		plan.CandidateBirthDate, plan.InvoiceIssuedAt,
		plan.SubscriptionStartedAt, plan.SubscriptionCancelled:
		return plan.ParserDate, nil
	default:
		return plan.ParserText, nil
	}
}

// diffinsertFixtureSheets writes one import_sheets row per fixture sheet, with a
// column plan built from the expected header→target map (same shape the
// split/chunk tests use).
func diffinsertFixtureSheets(t *testing.T, d *db.DB, store storage.Storage, jobID uuid.UUID, key string, f difffixtureFile) {
	t.Helper()
	path, ok := store.Path(key)
	if !ok {
		// A real tus upload's storage_key is the filestore's absolute path,
		// which is not a storage key; read it as a plain path.
		if filepath.IsAbs(key) {
			path = key
		} else {
			t.Fatal("fixture not on a local path")
		}
	}
	headers := map[string][]string{}
	for _, s := range f.Sheets {
		if s.Role == "skip" {
			continue
		}
		wb, err := reader.Open(path, "xlsx")
		if err != nil {
			t.Fatal(err)
		}
		rows, err := wb.Rows(s.Name)
		if err != nil {
			t.Fatal(err)
		}
		var header []string
		i := 0
		for rows.Next() {
			i++
			v, err := rows.Values()
			if err != nil {
				t.Fatal(err)
			}
			if i == s.HeaderRow {
				header = v
				break
			}
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if err := wb.Close(); err != nil {
			t.Fatal(err)
		}
		if header == nil {
			t.Fatalf("sheet %q has no header row %d", s.Name, s.HeaderRow)
		}
		headers[s.Name] = header
	}
	for i, s := range f.Sheets {
		var cols []plan.Column
		if s.Role == "records" {
			for idx, h := range headers[s.Name] {
				target, ok := s.Columns[h]
				if !ok {
					continue
				}
				p, opts := diffparserForTarget(plan.Target(target))
				cols = append(cols, plan.Column{
					Index: idx, Header: h, Target: plan.Target(target), Parser: p, ParserOptions: opts,
				})
			}
			sort.Slice(cols, func(a, b int) bool { return cols[a].Index < cols[b].Index })
		}
		p := plan.Sheet{Name: s.Name, Role: plan.SheetRole(s.Role), HeaderRow: s.HeaderRow, Columns: cols}
		if _, err := d.X.NewQuery(`INSERT INTO import_sheets
			(import_job_id, sheet_index, sheet_name, role, header_row, plan, plan_source, total_rows)
			VALUES ({:job}::uuid, {:idx}, {:name}, {:role}::sheet_role, {:header_row}, {:plan}::jsonb, 'llm', 0)`).
			Bind(dbx.Params{
				"job": jobID, "idx": i, "name": s.Name, "role": s.Role,
				"header_row": headerRowAny(s), "plan": db.JSONB[plan.Sheet]{V: p},
			}).WithContext(bg).Execute(); err != nil {
			t.Fatal(err)
		}
	}
}

func headerRowAny(s difffixtureSheet) any {
	if s.Role == "skip" {
		return nil
	}
	return s.HeaderRow
}

// runFixturePipeline drives split → chunk → resolve on the worst.xlsx fixture,
// leaving the import in awaiting_matches. The source is a real tus upload:
// the file at an absolute path, that path in storage_key.
func runFixturePipeline(t *testing.T, d *db.DB, id uuid.UUID) {
	t.Helper()
	store, root := storage.NewLocal(t.TempDir()), t.TempDir()
	raw, err := os.ReadFile(filepath.Join("../../testdata/fixtures", "worst.xlsx"))
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(t.TempDir(), "tus-"+id.String())
	if err := os.WriteFile(key, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := d.X.NewQuery(`UPDATE import_jobs SET storage_key = {:key} WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"key": key, "id": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	diffinsertFixtureSheets(t, d, store, id, key, diffloadFixture(t))

	splitDeps := pipeline.SplitDeps{
		DB:    d,
		Store: store,
		Cfg:   config.Config{DataDir: root},
		EnqueueChunks: func(ctx context.Context, tx *db.Tx, chunks []pipeline.ProcessChunkArgs) error {
			return nil
		},
		EnqueueResolve: func(ctx context.Context, tx *db.Tx, jobID uuid.UUID) error { return nil },
		Complete:       func(ctx context.Context, tx *db.Tx) error { return nil },
	}
	if err := pipeline.RunSplit(bg, splitDeps, id); err != nil {
		t.Fatalf("pipeline.RunSplit: %v", err)
	}

	var chunks []struct {
		ID         uuid.UUID `db:"id"`
		SheetIndex int       `db:"sheet_index"`
		ChunkIndex int       `db:"chunk_index"`
	}
	if err := d.X.NewQuery(`SELECT c.id, s.sheet_index, c.chunk_index
		FROM import_chunks c JOIN import_sheets s ON s.id = c.import_sheet_id
		WHERE c.import_job_id = {:id}::uuid ORDER BY s.sheet_index, c.chunk_index`).
		Bind(dbx.Params{"id": id}).WithContext(bg).All(&chunks); err != nil {
		t.Fatal(err)
	}
	for _, c := range chunks {
		chunkDeps := pipeline.ChunkDeps{
			DB:    d,
			Store: store,
			Cfg:   config.Config{DataDir: root},
			EnqueueResolve: func(ctx context.Context, tx *db.Tx, jobID uuid.UUID) error {
				return nil
			},
			Complete: func(ctx context.Context, tx *db.Tx) error { return nil },
		}
		if err := pipeline.RunChunk(bg, chunkDeps, pipeline.ProcessChunkArgs{
			ImportJobID: id, SheetIndex: c.SheetIndex, ChunkIndex: c.ChunkIndex, ChunkID: c.ID,
		}, 1); err != nil {
			t.Fatalf("pipeline.RunDiff: %v", err)
		}
	}
	resolveStaged(t, d, id)
}

// TestDiff_DuplicatesAcrossSheetsMerge: worst.xlsx repeats 10 placements on
// two sheets (Closing Q1 rows 7..16 and CV chiusi rows 62..71). They merge
// into 10 records (one per natural key), and the 4 pairs whose start_date
// disagrees give 4 within_file conflicts with the merge rule's value (the
// later sheet's) pre-selected.
func TestDiff_DuplicatesAcrossSheetsMerge(t *testing.T) {
	d := dbtest.New(t)
	id := diffinsertImport(t, d, "splitting")
	runFixturePipeline(t, d, id)
	decideAllPending(t, d, id)
	toDiffing(t, d, id)
	diffrunDiff(t, d, id, "all")

	if got := diffstatusOf(t, d, id); got != "awaiting_commit" {
		t.Fatalf("status after diff = %q, want awaiting_commit", got)
	}

	// The 10 repeated placements merged into one record each.
	type ident struct{ client, cand, signed string }
	idents := []ident{
		{"alpina software", "irene gallo", "2025-10-01"},
		{"colombo ingegneria", "enrico lombardi", "2024-04-01"},
		{"etrusca meccanica", "stefano romano", "2025-10-01"},
		{"giordano energia", "mario ruggiero", "2026-09-01"},
		{"lombardi ingegneria", "anna santoro", "2025-12-01"},
		{"moretti servizi", "elena gallo", "2026-03-01"},
		{"nova energia", "teresa de angelis", "2024-08-01"},
		{"sabauda tecnologie", "chiara di marco", "2026-04-01"},
		{"santoro impianti", "simone d angelo", "2025-05-01"},
		{"vega logistica", "claudia de luca", "2025-05-01"},
	}
	for _, x := range idents {
		rs := recordsOf(t, d, id, "placement", x.client, x.cand, x.signed)
		if len(rs) != 1 {
			t.Fatalf("identity %+v produced %d records, want 1", x, len(rs))
		}
		// Both sheets' rows are the record's source rows: 2 rows, 4 ints.
		if len(rs[0].SourceRows) != 4 {
			t.Fatalf("identity %+v source_rows = %v, want 4 entries (2 rows)", x, rs[0].SourceRows)
		}
		// The merged start_date is the later sheet's value (workbook order).
		want := map[ident]string{
			{"sabauda tecnologie", "chiara di marco", "2026-04-01"}: "2026-06-01",
			{"colombo ingegneria", "enrico lombardi", "2024-04-01"}: "2024-07-01",
			{"vega logistica", "claudia de luca", "2025-05-01"}:     "2025-08-01",
			{"giordano energia", "mario ruggiero", "2026-09-01"}:    "2026-12-01",
		}[x]
		if want != "" {
			if got := rs[0].Data.V["placement.start_date"]; got != want {
				t.Fatalf("identity %+v merged start_date = %v, want %v", x, got, want)
			}
		}
	}

	// Exactly 4 within_file conflicts on start_date, chosen = merge rule value.
	var starts []conflictRow
	for _, c := range conflicts(t, d, id) {
		if c.Kind == "within_file" && c.Field == "placement.start_date" {
			starts = append(starts, c)
		}
	}
	if len(starts) != 4 {
		t.Fatalf("within_file start_date conflicts = %d, want 4 (all: %d)",
			len(starts), countSQL(t, d, `SELECT count(*) FROM import_conflicts WHERE import_job_id = {:j}::uuid`,
				dbx.Params{"j": id}))
	}
	wantChosen := map[string]bool{
		"2026-06-01": true, "2024-07-01": true, "2025-08-01": true, "2026-12-01": true,
	}
	for _, c := range starts {
		if c.ChosenValue == nil || !wantChosen[*c.ChosenValue] {
			t.Fatalf("start_date conflict chosen_value = %v, want one of the later sheet's values", c.ChosenValue)
		}
		opts := optionValues(c)
		if len(opts) != 2 {
			t.Fatalf("start_date conflict options = %v, want 2 values", opts)
		}
	}

	for _, c := range starts {
		found := false
		for _, v := range optionValues(c) {
			if v == *c.ChosenValue {
				found = true
			}
		}
		if !found {
			t.Fatalf("chosen_value %q not among options %v", *c.ChosenValue, optionValues(c))
		}
	}

	// Dense seq per import.
	var minSeq, maxSeq, n, distinct int64
	if err := d.X.NewQuery(`SELECT min(seq), max(seq), count(*), count(DISTINCT seq)
		FROM import_records WHERE import_job_id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).Row(&minSeq, &maxSeq, &n, &distinct); err != nil {
		t.Fatal(err)
	}
	if minSeq != 1 || maxSeq != n || distinct != n {
		t.Fatalf("seqs not dense: min=%d max=%d n=%d distinct=%d", minSeq, maxSeq, n, distinct)
	}
	var total *int64
	if err := d.X.NewQuery(`SELECT total_records FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).Row(&total); err != nil {
		t.Fatal(err)
	}
	if total == nil || *total != n {
		t.Fatalf("total_records = %v, want %d", total, n)
	}

	// Fresh diff notification carries the file name.
	titles := notificationTitles(t, d, id)
	if len(titles) != 1 || titles[0] != "Conflicts ready: worst.xlsx" {
		t.Fatalf("conflicts_ready titles = %v, want [Conflicts ready: worst.xlsx]", titles)
	}
}

// TestDiff_DbVsFile: an existing placement with RAL 30000 and a file value of
// 35000 gives one db_vs_file conflict with take_file; a database NULL with a
// file value gives no conflict, but the expected snapshot holds ral: null.
func TestDiff_DbVsFile(t *testing.T) {
	d := dbtest.New(t)
	id := diffinsertImport(t, d, "resolving")

	clientID := diffinsertClient(t, d, "ACME spa", "25", nil)
	first, last := "Mario", "Rossi"
	marioID := diffinsertCandidate(t, d, &first, &last, nil)
	first2, last2 := "Anna", "Bianchi"
	annaID := diffinsertCandidate(t, d, &first2, &last2, nil)
	amID := diffinsertAccountManager(t, d, "Silvia Guidi", "silvia@gyver.it")

	ral30000 := "30000"
	_ = ral30000
	p1 := diffinsertPlacement(t, d, clientID, marioID, amID, map[string]any{
		"signed": "2026-03-01", "start": "2025-01-01", "end": nil, "ral": "30000", "fee": "20",
	})
	p2 := diffinsertPlacement(t, d, clientID, annaID, amID, map[string]any{
		"signed": "2026-03-01", "start": "2025-01-01", "end": nil, "ral": nil, "fee": "20",
	})
	_ = p2

	sheetID := diffinsertSheet(t, d, id, 0)
	chunkID := diffinsertChunk(t, d, id, sheetID)
	diffstageRow(t, d, id, sheetID, chunkID, 2, map[string]any{
		"client.name": "ACME SpA", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"account_manager.name": "Silvia Guidi", "placement.signed_at": "2026-03-01",
		"placement.ral": "35000", "placement.fee_percentage": "20",
	})
	diffstageRow(t, d, id, sheetID, chunkID, 3, map[string]any{
		"client.name": "ACME SpA", "candidate.first_name": "Anna", "candidate.last_name": "Bianchi",
		"account_manager.name": "Silvia Guidi", "placement.signed_at": "2026-03-01",
		"placement.ral": "35000", "placement.fee_percentage": "20",
	})

	resolveStaged(t, d, id)
	toDiffing(t, d, id)
	diffrunDiff(t, d, id, "all")

	rs := diffrecords(t, d, id)
	if len(rs) != 2 {
		t.Fatalf("diffrecords = %d, want 2", len(rs))
	}
	// The client's spelling ("ACME SpA" vs the stored "ACME spa") is a name
	// conflict of its own (TestDiff_NameSpellings); this test is about the
	// placement fields.
	var cs []conflictRow
	for _, c := range conflicts(t, d, id) {
		if c.Kind == "db_vs_file" && c.Field != "client.name" {
			cs = append(cs, c)
		}
	}
	if len(cs) != 1 {
		t.Fatalf("db_vs_file conflicts = %d, want 1 (%+v)", len(cs), conflicts(t, d, id))
	}
	c := cs[0]
	if c.Field != "placement.ral" || c.Entity != "placement" {
		t.Fatalf("conflict = %s/%s, want placement/placement.ral", c.Entity, c.Field)
	}
	if c.Decision == nil || *c.Decision != "take_file" {
		t.Fatalf("decision = %v, want take_file", c.Decision)
	}
	if c.DbValue == nil || *c.DbValue != "30000.00" {
		t.Fatalf("db_value = %v, want 30000.00", c.DbValue)
	}
	if c.FileValue == nil || *c.FileValue != "35000" {
		t.Fatalf("file_value = %v, want 35000", c.FileValue)
	}
	if c.EntityID == nil || *c.EntityID != p1 {
		t.Fatalf("entity_id = %v, want the existing placement", c.EntityID)
	}

	// Record 1: target found, expected snapshot mirrors the database (NULLs
	// included, decimals as text).
	r1 := rs[0]
	if r1.TargetID == nil || *r1.TargetID != p1 {
		t.Fatalf("record 1 target_id = %v, want %s", r1.TargetID, p1)
	}
	if got := r1.Expected.V["placement.ral"]; got != "30000.00" {
		t.Fatalf("expected ral = %v, want 30000.00", got)
	}
	if got, ok := r1.Expected.V["placement.end_date"]; !ok || got != nil {
		t.Fatalf("expected end_date = %v (present %v), want null", got, ok)
	}
	if got := r1.Expected.V["placement.start_date"]; got != "2025-01-01" {
		t.Fatalf("expected start_date = %v, want 2025-01-01", got)
	}
	if got := r1.Expected.V["account_manager"]; got == nil || got == "" {
		t.Fatalf("expected account_manager = %v, want the id", got)
	}
	// The file value 35000 fills nothing: data keeps the file's value.
	if got := r1.Data.V["placement.ral"]; got != "35000" {
		t.Fatalf("record data ral = %v, want 35000", got)
	}

	// Record 2: the database RAL is NULL — no conflict, expected holds null.
	r2 := rs[1]
	if r2.TargetID == nil || *r2.TargetID != p2 {
		t.Fatalf("record 2 target_id = %v, want %s", r2.TargetID, p2)
	}
	if r2.BlockedReason != nil {
		t.Fatalf("record 2 blocked_reason = %q, want nil", *r2.BlockedReason)
	}
	ralSeen := false
	for k, v := range r2.Expected.V {
		if k == "placement.ral" {
			ralSeen = true
			if v != nil {
				t.Fatalf("expected ral = %v, want null", v)
			}
		}
	}
	if !ralSeen {
		t.Fatal("expected snapshot has no ral key")
	}

	// The linked client's snapshot: fee (never conflicted) and billing keys.
	cm := matchOf(t, d, id, "client", "acme")
	if cm.Expected.V["client.fee_percentage"] != "25.00" {
		t.Fatalf("client expected fee = %v, want 25.00", cm.Expected.V["client.fee_percentage"])
	}
}

// TestDiff_BlockedByMergedResult: database end_date 2026-05-01, the file's end
// empty, and the file's start 2026-06-01 give blocked_reason starting
// end_before_start — the post-commit values (file + database fill) break the
// CHECK the file alone cannot show.
func TestDiff_BlockedByMergedResult(t *testing.T) {
	d := dbtest.New(t)
	id := diffinsertImport(t, d, "resolving")

	clientID := diffinsertClient(t, d, "ACME spa", "25", nil)
	first, last := "Mario", "Rossi"
	marioID := diffinsertCandidate(t, d, &first, &last, nil)
	amID := diffinsertAccountManager(t, d, "Silvia Guidi", "")
	diffinsertPlacement(t, d, clientID, marioID, amID, map[string]any{
		"signed": "2026-03-01", "start": "2025-01-01", "end": "2026-05-01", "ral": "30000", "fee": "20",
	})

	sheetID := diffinsertSheet(t, d, id, 0)
	chunkID := diffinsertChunk(t, d, id, sheetID)
	diffstageRow(t, d, id, sheetID, chunkID, 2, map[string]any{
		"client.name": "ACME SpA", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"account_manager.name": "Silvia Guidi", "placement.signed_at": "2026-03-01",
		"placement.start_date": "2026-06-01", "placement.fee_percentage": "20",
	})

	resolveStaged(t, d, id)
	toDiffing(t, d, id)
	diffrunDiff(t, d, id, "all")

	rs := diffrecords(t, d, id)
	if len(rs) != 1 {
		t.Fatalf("diffrecords = %d, want 1", len(rs))
	}
	r := rs[0]
	if r.BlockedReason == nil {
		t.Fatal("record is not blocked")
	}
	want := "end_before_start: start 2026-06-01 > end 2026-05-01 (database)"
	if !strings.HasPrefix(*r.BlockedReason, "end_before_start") {
		t.Fatalf("blocked_reason = %q, want prefix end_before_start", *r.BlockedReason)
	}
	if *r.BlockedReason != want {
		t.Fatalf("blocked_reason = %q, want %q", *r.BlockedReason, want)
	}
}

// TestDiff_CreateRefCountsResolved: a record whose account manager is a create
// match is not blocked — C1 will fill the id.
func TestDiff_CreateRefCountsResolved(t *testing.T) {
	d := dbtest.New(t)
	id := diffinsertImport(t, d, "resolving")

	clientID := diffinsertClient(t, d, "ACME spa", "25", nil)
	first, last := "Mario", "Rossi"
	marioID := diffinsertCandidate(t, d, &first, &last, nil)
	diffinsertPlacement(t, d, clientID, marioID, diffinsertAccountManager(t, d, "Silvia Guidi", ""), map[string]any{
		"signed": "2026-03-01", "start": "2025-01-01", "end": nil, "ral": "30000", "fee": "20",
	})

	sheetID := diffinsertSheet(t, d, id, 0)
	chunkID := diffinsertChunk(t, d, id, sheetID)
	diffstageRow(t, d, id, sheetID, chunkID, 2, map[string]any{
		"client.name": "ACME SpA", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"account_manager.name": "Zephyr Quillmund", "placement.signed_at": "2026-03-01",
		"placement.ral": "35000", "placement.fee_percentage": "20",
	})

	resolveStaged(t, d, id)
	am := matchOf(t, d, id, "account_manager", "zephyr quillmund")
	if am.Decision != "create" {
		t.Fatalf("AM decision = %q, want create", am.Decision)
	}
	toDiffing(t, d, id)
	diffrunDiff(t, d, id, "all")

	rs := diffrecords(t, d, id)
	if len(rs) != 1 {
		t.Fatalf("diffrecords = %d, want 1", len(rs))
	}
	r := rs[0]
	if r.BlockedReason != nil {
		t.Fatalf("blocked_reason = %q, want nil (create ref counts as resolved)", *r.BlockedReason)
	}
	if r.AccountManagerID != nil {
		t.Fatalf("account_manager_id = %s, want nil until commit", *r.AccountManagerID)
	}
	if r.TargetID != nil {
		t.Fatalf("target_id = %s, want nil (not all matches are link)", *r.TargetID)
	}
}

// TestDiff_StaleScopeCarriesChoices: setting keep_db on a conflict, marking
// its record stale and re-diffing the stale scope (values unchanged) keeps
// keep_db, rebuilds the record on the same seq and clears stale. A within_file
// pick carries over too and is re-applied to the record's data.
func TestDiff_StaleScopeCarriesChoices(t *testing.T) {
	d := dbtest.New(t)
	id := diffinsertImport(t, d, "resolving")

	clientID := diffinsertClient(t, d, "ACME spa", "25", nil)
	first, last := "Mario", "Rossi"
	marioID := diffinsertCandidate(t, d, &first, &last, nil)
	amID := diffinsertAccountManager(t, d, "Silvia Guidi", "")
	diffinsertPlacement(t, d, clientID, marioID, amID, map[string]any{
		"signed": "2026-03-01", "start": "2025-01-01", "end": nil, "ral": "30000", "fee": "20",
	})

	sheetID := diffinsertSheet(t, d, id, 0)
	chunkID := diffinsertChunk(t, d, id, sheetID)
	base := map[string]any{
		"client.name": "ACME SpA", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"account_manager.name": "Silvia Guidi", "placement.signed_at": "2026-03-01",
		"placement.ral": "35000", "placement.fee_percentage": "20",
	}
	rowA := map[string]any{}
	for k, v := range base {
		rowA[k] = v
	}
	rowA["placement.start_date"] = "2026-04-01"
	rowB := map[string]any{}
	for k, v := range base {
		rowB[k] = v
	}
	rowB["placement.start_date"] = "2026-05-01"
	diffstageRow(t, d, id, sheetID, chunkID, 2, rowA)
	diffstageRow(t, d, id, sheetID, chunkID, 3, rowB)

	resolveStaged(t, d, id)
	toDiffing(t, d, id)
	diffrunDiff(t, d, id, "all")

	rs := diffrecords(t, d, id)
	if len(rs) != 1 {
		t.Fatalf("diffrecords = %d, want 1", len(rs))
	}
	seq := rs[0].Seq

	var conflictID uuid.UUID
	if err := d.X.NewQuery(`SELECT id FROM import_conflicts
		WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file' AND field = 'placement.ral'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Row(&conflictID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.X.NewQuery(`UPDATE import_conflicts SET decision = 'keep_db', decided_at = now()
		WHERE id = {:id}::uuid`).Bind(dbx.Params{"id": conflictID}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	// The user picks the earlier start date in review step 3.
	if _, err := d.X.NewQuery(`UPDATE import_conflicts SET chosen_value = '2026-04-01', decided_at = now()
		WHERE import_job_id = {:job}::uuid AND kind = 'within_file'
		  AND field = 'placement.start_date'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.X.NewQuery(`UPDATE import_records SET stale = true WHERE import_job_id = {:job}::uuid`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}

	// The stale re-diff runs while the import is back in diffing (as C3 does).
	if _, err := d.X.NewQuery(`UPDATE import_jobs SET status = 'diffing' WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	diffrunDiff(t, d, id, "stale")

	rs = diffrecords(t, d, id)
	if len(rs) != 1 {
		t.Fatalf("diffrecords after stale re-diff = %d, want 1", len(rs))
	}
	r := rs[0]
	if r.Seq != seq {
		t.Fatalf("seq changed on re-diff: %d, want %d", r.Seq, seq)
	}
	if r.Stale {
		t.Fatal("record still stale after re-diff")
	}
	// The within_file pick carried over AND was re-applied to the record's
	// data (the merge rule alone would have chosen the later row's value).
	if got := r.Data.V["placement.start_date"]; got != "2026-04-01" {
		t.Fatalf("record start_date after re-diff = %v, want the picked 2026-04-01", got)
	}
	var got []conflictRow
	for _, x := range conflicts(t, d, id) {
		if x.Kind == "db_vs_file" && x.Field == "placement.ral" {
			got = append(got, x)
		}
	}
	if len(got) != 1 {
		t.Fatalf("db_vs_file ral conflicts after re-diff = %d, want 1", len(got))
	}
	c := got[0]
	if c.Decision == nil || *c.Decision != "keep_db" {
		t.Fatalf("decision after re-diff = %v, want keep_db (carried over)", c.Decision)
	}
	if c.DecidedAt == nil {
		t.Fatal("decided_at lost on re-diff")
	}
	if c.DbValue == nil || *c.DbValue != "30000.00" || c.FileValue == nil || *c.FileValue != "35000" {
		t.Fatalf("values changed on re-diff: db=%v file=%v", c.DbValue, c.FileValue)
	}
	var picks []conflictRow
	for _, x := range conflicts(t, d, id) {
		if x.Kind == "within_file" && x.Field == "placement.start_date" {
			picks = append(picks, x)
		}
	}
	if len(picks) != 1 || picks[0].ChosenValue == nil || *picks[0].ChosenValue != "2026-04-01" {
		t.Fatalf("within_file start pick after re-diff = %+v, want chosen 2026-04-01", picks)
	}

	titles := notificationTitles(t, d, id)
	wantTitle := "1 records and 0 matches changed while committing, please review"
	if len(titles) != 2 || titles[1] != wantTitle {
		t.Fatalf("titles = %v, want second %q", titles, wantTitle)
	}
}

// TestDiff_Subscriptions: the subscription arms — natural key (client match,
// started_at), amount/renewal_day/cancelled_at in scope, target lookup, the
// expected snapshot with NULLs, and the renewal-day rule on the merged result.
func TestDiff_Subscriptions(t *testing.T) {
	d := dbtest.New(t)
	id := diffinsertImport(t, d, "resolving")

	clientID := diffinsertClient(t, d, "ACME spa", "25", nil)
	diffinsertSubscription(t, d, clientID, "200", 16, "2026-01-01", nil)
	cancelled := "2026-06-01"
	diffinsertSubscription(t, d, clientID, "300", 10, "2026-02-01", cancelled)

	sheetID := diffinsertSheet(t, d, id, 0)
	chunkID := diffinsertChunk(t, d, id, sheetID)
	diffstageRow(t, d, id, sheetID, chunkID, 2, map[string]any{
		"client.name": "ACME SpA", "subscription.started_at": "2026-01-01",
		"subscription.amount": "250", "subscription.renewal_day": "31",
	})
	diffstageRow(t, d, id, sheetID, chunkID, 3, map[string]any{
		"client.name": "ACME SpA", "subscription.started_at": "2026-02-01",
		"subscription.amount": "300", "subscription.renewal_day": "10",
		"subscription.cancelled_at": "2026-06-01",
	})

	resolveStaged(t, d, id)
	toDiffing(t, d, id)
	diffrunDiff(t, d, id, "all")

	rs := diffrecords(t, d, id)
	if len(rs) != 2 {
		t.Fatalf("diffrecords = %d, want 2", len(rs))
	}
	byKey := map[string]recordRow{}
	for _, r := range rs {
		if r.Kind != "subscription" {
			t.Fatalf("record seq=%d kind = %q, want subscription", r.Seq, r.Kind)
		}
		byKey[r.Data.V["subscription.started_at"].(string)] = r
	}

	// Record 1: existing subscription, amount differs (db_vs_file) and the
	// merged renewal day 31 breaks the rule → blocked.
	r1 := byKey["2026-01-01"]
	if r1.TargetID == nil {
		t.Fatal("record 1 has no target")
	}
	if r1.BlockedReason == nil || !strings.HasPrefix(*r1.BlockedReason, "renewal_day_out_of_range") {
		t.Fatalf("record 1 blocked_reason = %v, want renewal_day_out_of_range", r1.BlockedReason)
	}
	var amountConf int
	for _, c := range conflicts(t, d, id) {
		if c.Kind == "db_vs_file" && c.Field == "subscription.amount" && c.RecordSeq != nil && *c.RecordSeq == r1.Seq {
			amountConf++
			if *c.DbValue != "200.00" || *c.FileValue != "250" || *c.Decision != "take_file" {
				t.Fatalf("amount conflict = %+v", c)
			}
		}
	}
	if amountConf != 1 {
		t.Fatalf("amount db_vs_file conflicts = %d, want 1", amountConf)
	}
	if got, ok := r1.Expected.V["subscription.renewal_day"]; !ok || got != "16" {
		t.Fatalf("expected renewal_day = %v (present %v), want 16", got, ok)
	}
	if got := r1.Expected.V["subscription.cancelled_at"]; got != nil {
		t.Fatalf("expected cancelled_at = %v, want null", got)
	}

	// Record 2: the file agrees with the database on every field (including
	// the cancelled date) → no conflicts, not blocked.
	r2 := byKey["2026-02-01"]
	if r2.TargetID == nil {
		t.Fatal("record 2 has no target")
	}
	if r2.BlockedReason != nil {
		t.Fatalf("record 2 blocked_reason = %q, want nil", *r2.BlockedReason)
	}
	for _, c := range conflicts(t, d, id) {
		if c.RecordSeq != nil && *c.RecordSeq == r2.Seq {
			t.Fatalf("record 2 got an unexpected conflict: %+v", c)
		}
	}
	if got := r2.Expected.V["subscription.cancelled_at"]; got != "2026-06-01" {
		t.Fatalf("expected cancelled_at = %v, want 2026-06-01", got)
	}
}

// TestCheck: the exported post-commit check used by the diff job and the
// step-3 handlers.
func TestCheck(t *testing.T) {
	create := "create"
	cases := []struct {
		name    string
		after   map[string]string
		kind    string
		blocked string
	}{
		{
			name: "fine placement",
			after: map[string]string{
				"client_id": create, "candidate_id": create, "account_manager_id": create,
				"placement.signed_at": "2026-03-01", "placement.fee_percentage": "15",
				"placement.start_date": "2026-04-01", "placement.end_date": "2027-04-01",
			},
			kind: "placement",
		},
		{
			name: "create references count as resolved",
			after: map[string]string{
				"client_id": create, "candidate_id": create, "account_manager_id": create,
				"placement.signed_at": "2026-03-01", "placement.fee_percentage": "15",
			},
			kind: "placement",
		},
		{
			name: "missing fee",
			after: map[string]string{
				"client_id": create, "candidate_id": create, "account_manager_id": create,
				"placement.signed_at": "2026-03-01",
			},
			kind:    "placement",
			blocked: "fee_percentage_missing",
		},
		{
			name: "missing account manager",
			after: map[string]string{
				"client_id": create, "candidate_id": create,
				"placement.signed_at": "2026-03-01", "placement.fee_percentage": "15",
			},
			kind:    "placement",
			blocked: "account_manager_missing",
		},
		{
			name: "end before start, end from database",
			after: map[string]string{
				"client_id": create, "candidate_id": create, "account_manager_id": create,
				"placement.signed_at": "2026-03-01", "placement.fee_percentage": "15",
				"placement.start_date": "2026-06-01", "placement.end_date": "2026-05-01",
				"placement.end_date@db": "1",
			},
			kind:    "placement",
			blocked: "end_before_start: start 2026-06-01 > end 2026-05-01 (database)",
		},
		{
			name: "fine subscription",
			after: map[string]string{
				"client_id": create, "subscription.amount": "250", "subscription.renewal_day": "16",
			},
			kind: "subscription",
		},
		{
			name: "renewal day out of range",
			after: map[string]string{
				"client_id": create, "subscription.amount": "250", "subscription.renewal_day": "31",
			},
			kind:    "subscription",
			blocked: "renewal_day_out_of_range",
		},
		{
			name: "subscription missing amount",
			after: map[string]string{
				"client_id": create, "subscription.renewal_day": "16",
			},
			kind:    "subscription",
			blocked: "amount_missing",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := pipeline.Check(tc.after, tc.kind)
			if tc.blocked == "" {
				if got != "" {
					t.Fatalf("Check = %q, want no block", got)
				}
				return
			}
			if !strings.HasPrefix(got, tc.blocked) {
				t.Fatalf("Check = %q, want prefix %q", got, tc.blocked)
			}
		})
	}
}

var _ = fmt.Sprintf // keep fmt used if helpers change

// ---------- match-owned conflicts ----------

// conflictOn returns the one conflict of kind on field owned by the match, or
// nil.
func conflictOn(cs []conflictRow, kind, field string, matchID uuid.UUID) *conflictRow {
	for i := range cs {
		c := cs[i]
		if c.Kind == kind && c.Field == field && c.ImportMatch != nil && *c.ImportMatch == matchID {
			return &cs[i]
		}
	}
	return nil
}

// TestDiff_MatchWithinFilePreselected: a match-owned within_file conflict
// pre-selects the merge rule's value (last non-null in workbook order), like
// a record-owned one — not NULL.
func TestDiff_MatchWithinFilePreselected(t *testing.T) {
	d := dbtest.New(t)
	id := diffinsertImport(t, d, "resolving")
	sheetID := diffinsertSheet(t, d, id, 0)
	chunkID := diffinsertChunk(t, d, id, sheetID)
	for i, role := range []string{"Dev", "Ops"} {
		diffstageRow(t, d, id, sheetID, chunkID, i+2, map[string]any{
			"client.name": "Acme", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
			"account_manager.name": "Silvia Guidi", "placement.signed_at": fmt.Sprintf("2026-0%d-01", i+3),
			"placement.fee_percentage": "20", "candidate.main_role": role,
		})
	}
	resolveStaged(t, d, id)
	decideAllPending(t, d, id)
	toDiffing(t, d, id)
	diffrunDiff(t, d, id, "all")

	km := matchOf(t, d, id, "candidate", "mario rossi")
	c := conflictOn(conflicts(t, d, id), "within_file", "candidate.main_role", km.ID)
	if c == nil {
		t.Fatal("no within_file candidate.main_role conflict")
	}
	if c.ChosenValue == nil || *c.ChosenValue != "Ops" {
		t.Fatalf("chosen_value = %v, want Ops (the last row's)", c.ChosenValue)
	}
}

// candName is the candidate.name conflict value: the canonical JSON text of
// the first/last split.
func candName(t *testing.T, d *db.DB, first, last string) string {
	t.Helper()
	var s string
	if err := d.X.NewQuery(`SELECT jsonb_build_object('first_name', {:f}::text, 'last_name', {:l}::text)::text`).
		Bind(dbx.Params{"f": first, "l": last}).WithContext(bg).Row(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestDiff_NameSpellings: an entity written several ways in the file gets a
// within_file conflict on its name (options = every spelling, pre-selected =
// the most frequent), a linked entity whose chosen spelling differs from the
// stored name gets a db_vs_file conflict (take_file pre-selected), and the
// chosen spelling is what the match's attributes carry. The swapped candidate
// split is one choice (first and last together).
func TestDiff_NameSpellings(t *testing.T) {
	d := dbtest.New(t)
	id := diffinsertImport(t, d, "resolving")

	moretti := diffinsertClient(t, d, "Moretti Energia S.n.c.", "20", nil)
	first, last := "Andrea", "Fabbri"
	fabbri := diffinsertCandidate(t, d, &first, &last, nil)
	diffinsertAccountManager(t, d, "Silvia Guidi", "silvia@gyver.it")

	sheetID := diffinsertSheet(t, d, id, 0)
	chunkID := diffinsertChunk(t, d, id, sheetID)
	row := func(n int, client, cf, cl, am, signed, role string) {
		diffstageRow(t, d, id, sheetID, chunkID, n, map[string]any{
			"client.name": client, "candidate.first_name": cf, "candidate.last_name": cl,
			"account_manager.name": am, "placement.signed_at": signed,
			"placement.fee_percentage": "20", "candidate.main_role": role,
		})
	}
	row(2, "moretti energia", "Fabbri", "Andrea", "Silvia Guidi", "2026-03-01", "Dev")
	row(3, "MORETTI ENERGIA snc", "Andrea", "Fabbri", "silvia guidi", "2026-04-01", "Ops")
	row(4, "moretti energia", "Andrea", "Fabbri", "Silvia Guidi", "2026-05-01", "")
	row(5, "NOVA srl", "Andrea", "Fabbri", "Silvia Guidi", "2026-06-01", "")
	row(6, "Nova S.r.l.", "Andrea", "Fabbri", "Silvia Guidi", "2026-07-01", "")
	row(7, "NOVA srl", "Andrea", "Fabbri", "Silvia Guidi", "2026-08-01", "")

	resolveStaged(t, d, id)
	decideAllPending(t, d, id)
	toDiffing(t, d, id)
	diffrunDiff(t, d, id, "all")

	cs := conflicts(t, d, id)
	cm := matchOf(t, d, id, "client", "moretti energia")
	if cm.Decision != "link" || cm.MatchedID == nil || *cm.MatchedID != moretti {
		t.Fatalf("moretti match = %s %v, want link to %s", cm.Decision, cm.MatchedID, moretti)
	}
	km := matchOf(t, d, id, "candidate", "andrea fabbri")
	if km.Decision != "link" || km.MatchedID == nil || *km.MatchedID != fabbri {
		t.Fatalf("fabbri match = %s %v, want link to %s", km.Decision, km.MatchedID, fabbri)
	}
	am := matchOf(t, d, id, "account_manager", "silvia guidi")
	nova := matchOf(t, d, id, "client", "nova")

	// within_file: every spelling an option, the most frequent pre-selected.
	type want struct {
		match   uuid.UUID
		field   string
		options []string
		chosen  string
	}
	for _, w := range []want{
		{cm.ID, "client.name", []string{"MORETTI ENERGIA snc", "moretti energia"}, "moretti energia"},
		{nova.ID, "client.name", []string{"NOVA srl", "Nova S.r.l."}, "NOVA srl"},
		{am.ID, "account_manager.name", []string{"Silvia Guidi", "silvia guidi"}, "Silvia Guidi"},
		{km.ID, "candidate.name", []string{candName(t, d, "Andrea", "Fabbri"), candName(t, d, "Fabbri", "Andrea")},
			candName(t, d, "Andrea", "Fabbri")},
		// Not a name: the merge rule (last non-null in workbook order).
		{km.ID, "candidate.main_role", []string{"Dev", "Ops"}, "Ops"},
	} {
		c := conflictOn(cs, "within_file", w.field, w.match)
		if c == nil {
			t.Errorf("no within_file %s conflict on match %s (%+v)", w.field, w.match, cs)
			continue
		}
		got := optionValues(*c)
		sort.Strings(got)
		sort.Strings(w.options)
		if strings.Join(got, "|") != strings.Join(w.options, "|") {
			t.Errorf("%s options = %v, want %v", w.field, got, w.options)
		}
		if c.ChosenValue == nil || *c.ChosenValue != w.chosen {
			t.Errorf("%s chosen_value = %v, want %q", w.field, c.ChosenValue, w.chosen)
		}
	}

	// The chosen spelling is what the attributes carry.
	if got := matchOf(t, d, id, "client", "moretti energia").Attributes.V["name"]; got != "moretti energia" {
		t.Errorf("moretti attributes.name = %v, want the chosen spelling", got)
	}
	if got := nova.Attributes.V["name"]; got != "NOVA srl" {
		t.Errorf("nova attributes.name = %v, want NOVA srl", got)
	}
	ka := km.Attributes.V
	if ka["first_name"] != "Andrea" || ka["last_name"] != "Fabbri" {
		t.Errorf("fabbri attributes = %v, want first Andrea last Fabbri", ka)
	}

	// db_vs_file: only the linked client's spelling differs from the database.
	c := conflictOn(cs, "db_vs_file", "client.name", cm.ID)
	if c == nil {
		t.Fatalf("no db_vs_file client.name conflict (%+v)", cs)
	}
	if c.DbValue == nil || *c.DbValue != "Moretti Energia S.n.c." || c.FileValue == nil || *c.FileValue != "moretti energia" {
		t.Errorf("client.name db/file = %v/%v", c.DbValue, c.FileValue)
	}
	if c.Decision == nil || *c.Decision != "take_file" {
		t.Errorf("client.name decision = %v, want take_file", c.Decision)
	}
	for _, f := range []struct {
		field string
		match uuid.UUID
	}{{"candidate.name", km.ID}, {"account_manager.name", am.ID}, {"client.name", nova.ID}} {
		if c := conflictOn(cs, "db_vs_file", f.field, f.match); c != nil {
			t.Errorf("unexpected db_vs_file %s conflict: %+v", f.field, *c)
		}
	}

	// The snapshot carries the stored names (the commit's stale check).
	if got := cm.Expected.V["client.name"]; got != "Moretti Energia S.n.c." {
		t.Errorf("client expected name = %v", got)
	}
	if got := km.Expected.V["candidate.name"]; got != candName(t, d, "Andrea", "Fabbri") {
		t.Errorf("candidate expected name = %v", got)
	}
}
