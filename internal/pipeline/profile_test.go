package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/xuri/excelize/v2"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/llm"
	"gyver/internal/pipeline/plan"
	"gyver/internal/pipeline/reader"
)

var bg = context.Background()

const fixturesDir = "../../testdata/fixtures"

// validPlanJSON is a strict-mode response the fake LLM returns for every
// sheet: a minimal records plan. header_row 0 means "use the detected one".
const validPlanJSON = `{"role":"records","header_row":0,"continuation_of":null,"skip_reason":null,
"columns":[{"index":0,"header":"","target":"client.name","parser":"text","parser_options":{"locale":"it"},"confidence":0.9,"rationale":""}]}`

type splitQueue struct{ ids []uuid.UUID }

func newDeps(d *db.DB, fake *llm.Fake) (ProfileDeps, *splitQueue) {
	q := &splitQueue{}
	return ProfileDeps{
		DB:  d,
		LLM: fake,
		Cfg: config.Config{},
		EnqueueSplit: func(ctx context.Context, tx *db.Tx, id uuid.UUID) error {
			q.ids = append(q.ids, id)
			return nil
		},
	}, q
}

func copyFixture(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(fixturesDir, name))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, src, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func insertTestJob(t *testing.T, d *db.DB, path, ext string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.X.NewQuery(`INSERT INTO import_jobs
		(id, upload_id, storage_key, file_name, file_ext, file_size)
		VALUES ({:id}::uuid, {:up}, {:key}, {:name}, {:ext}, {:size})`).
		Bind(dbx.Params{
			"id":   id,
			"up":   uuid.NewString(),
			"key":  path,
			"name": filepath.Base(path),
			"ext":  ext,
			"size": st.Size(),
		}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

func runProfile(t *testing.T, deps ProfileDeps, id uuid.UUID) {
	t.Helper()
	if err := RunProfile(bg, deps, id); err != nil {
		t.Fatalf("RunProfile: %v", err)
	}
}

type jobRow struct {
	ID          uuid.UUID  `db:"id"`
	Status      string     `db:"status"`
	DuplicateOf *uuid.UUID `db:"duplicate_of"`
	TotalRows   int        `db:"total_rows"`
	FileSha256  []byte     `db:"file_sha256"`
	Error       *string    `db:"error"`
}

func readJob(t *testing.T, d *db.DB, id uuid.UUID) jobRow {
	t.Helper()
	var r jobRow
	err := d.X.NewQuery(`SELECT id, status::text AS status, duplicate_of, total_rows, file_sha256, error
		FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).One(&r)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type profileSheetRow struct {
	SheetIndex int                       `db:"sheet_index"`
	SheetName  string                    `db:"sheet_name"`
	Role       string                    `db:"role"`
	HeaderRow  *int                      `db:"header_row"`
	Plan       db.JSONB[plan.Sheet]      `db:"plan"`
	PlanSource string                    `db:"plan_source"`
	Samples    db.JSONB[json.RawMessage] `db:"samples"`
	Stats      db.JSONB[json.RawMessage] `db:"column_stats"`
	TotalRows  int                       `db:"total_rows"`
	MappingID  *uuid.UUID                `db:"mapping_id"`
	Signature  []byte                    `db:"header_signature"`
}

func readSheets(t *testing.T, d *db.DB, id uuid.UUID) []profileSheetRow {
	t.Helper()
	var rows []profileSheetRow
	err := d.X.NewQuery(`SELECT sheet_index, sheet_name, role::text AS role, header_row, plan,
		plan_source, samples, column_stats, total_rows, mapping_id, header_signature
		FROM import_sheets WHERE import_job_id = {:id}::uuid ORDER BY sheet_index`).
		Bind(dbx.Params{"id": id}).WithContext(bg).All(&rows)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func findSheet(t *testing.T, rows []profileSheetRow, name string) profileSheetRow {
	t.Helper()
	for _, r := range rows {
		if r.SheetName == name {
			return r
		}
	}
	t.Fatalf("no import_sheets row named %q (have %v)", name, sheetNames(rows))
	return profileSheetRow{}
}

func sheetNames(rows []profileSheetRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.SheetName
	}
	return out
}

type samplesJSON struct {
	Head [][]string `json:"head"`
	Rows []struct {
		RowNumber int      `json:"row_number"`
		Values    []string `json:"values"`
	} `json:"rows"`
}

type statsJSON struct {
	Fill   []int    `json:"fill"`
	Pruned []string `json:"pruned"`
}

func unmarshalJSON[T any](t *testing.T, raw json.RawMessage, into *T) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, raw)
	}
}

// TestProfile_DuplicateFile: a second import of the same file loses the claim
// on the hash, is cancelled with duplicate_of set, gets a duplicate_upload
// notification and its own file is removed.
func TestProfile_DuplicateFile(t *testing.T) {
	d := dbtest.New(t)
	fake := &llm.Fake{Default: []byte(validPlanJSON)}
	deps, _ := newDeps(d, fake)

	p1 := copyFixture(t, "best.xlsx")
	p2 := copyFixture(t, "best.xlsx")
	id1 := insertTestJob(t, d, p1, "xlsx")
	id2 := insertTestJob(t, d, p2, "xlsx")

	runProfile(t, deps, id1)
	j1 := readJob(t, d, id1)
	if j1.Status != "awaiting_review" {
		t.Fatalf("first import status = %q, want awaiting_review", j1.Status)
	}
	if len(j1.FileSha256) == 0 {
		t.Fatal("first import has no file_sha256")
	}

	runProfile(t, deps, id2)
	j2 := readJob(t, d, id2)
	if j2.Status != "cancelled" {
		t.Fatalf("second import status = %q, want cancelled (error: %v)", j2.Status, j2.Error)
	}
	if j2.DuplicateOf == nil || *j2.DuplicateOf != id1 {
		t.Fatalf("duplicate_of = %v, want %s", j2.DuplicateOf, id1)
	}

	var n struct {
		Title string `db:"title"`
	}
	if err := d.X.NewQuery(`SELECT title FROM notifications
		WHERE kind = 'duplicate_upload' AND import_job_id = {:id}::uuid`).
		Bind(dbx.Params{"id": id2}).WithContext(bg).One(&n); err != nil {
		t.Fatalf("duplicate_upload notification: %v", err)
	}
	if !strings.Contains(n.Title, "already being imported") {
		t.Fatalf("notification title = %q, want the live-holder message", n.Title)
	}

	// The loser's file is gone; the winner's file stays.
	if _, err := os.Stat(p2); !os.IsNotExist(err) {
		t.Fatalf("duplicate file still present: %v", err)
	}
	if _, err := os.Stat(p1); err != nil {
		t.Fatalf("winner's file was removed: %v", err)
	}
}

// TestProfile_HeaderRowWithTitles: on a sheet with 2 title rows the detected
// header row is 3 (typical.xlsx has two such sheets).
func TestProfile_HeaderRowWithTitles(t *testing.T) {
	d := dbtest.New(t)
	fake := &llm.Fake{Default: []byte(validPlanJSON)}
	deps, _ := newDeps(d, fake)

	p := copyFixture(t, "typical.xlsx")
	id := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id)

	sheets := readSheets(t, d, id)
	var withTwoTitles []string
	for _, s := range sheets {
		if s.HeaderRow != nil && *s.HeaderRow == 3 {
			withTwoTitles = append(withTwoTitles, s.SheetName)
		}
	}
	if len(withTwoTitles) != 2 {
		t.Fatalf("sheets with header row 3 = %v, want exactly the two 2-title sheets", withTwoTitles)
	}
	if !containsString(withTwoTitles, "Contratti firmati") {
		t.Fatalf("sheet %q missing from %v", "Contratti firmati", withTwoTitles)
	}
}

// TestProfile_SamplesDeterministic: profiling the same file twice (the first
// import parked in failed, which frees the hash claim, as deleting or
// cancelling an import would) yields the same sampled row numbers — the seed
// comes from the file hash.
func TestProfile_SamplesDeterministic(t *testing.T) {
	d := dbtest.New(t)
	fake := &llm.Fake{Default: []byte(validPlanJSON)}
	deps, _ := newDeps(d, fake)

	p := copyFixture(t, "best.xlsx")
	id1 := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id1)
	first := readSheets(t, d, id1)

	if _, err := d.X.NewQuery(`UPDATE import_jobs
		SET status = 'failed', finished_at = now(), error = 'test: free the claim'
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id1}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}

	id2 := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id2)
	second := readSheets(t, d, id2)

	if len(first) != len(second) {
		t.Fatalf("sheet count differs: %d vs %d", len(first), len(second))
	}
	for i := range first {
		var s1, s2 samplesJSON
		unmarshalJSON(t, first[i].Samples.V, &s1)
		unmarshalJSON(t, second[i].Samples.V, &s2)
		if len(s1.Rows) != len(s2.Rows) {
			t.Fatalf("sheet %d: sample count %d vs %d", i, len(s1.Rows), len(s2.Rows))
		}
		for k := range s1.Rows {
			if s1.Rows[k].RowNumber != s2.Rows[k].RowNumber {
				t.Fatalf("sheet %d sample %d: row numbers differ (%d vs %d)",
					i, k, s1.Rows[k].RowNumber, s2.Rows[k].RowNumber)
			}
		}
		if len(s1.Rows) == 0 {
			t.Fatalf("sheet %d has no sampled rows", i)
		}
		// The samples must span the sheet, not just the head.
		if s1.Rows[len(s1.Rows)-1].RowNumber <= SampleHeadRows {
			t.Fatalf("sheet %d: samples all from the head (last row number %d)",
				i, s1.Rows[len(s1.Rows)-1].RowNumber)
		}
	}
}

// TestProfile_SparseColumnNotPruned: worst.xlsx sheet "Contratti firmati" has
// a PO column filled only from data row 1000 on; it must be kept, and the
// fill count must be the true one over the whole sheet (600).
func TestProfile_SparseColumnNotPruned(t *testing.T) {
	d := dbtest.New(t)
	fake := &llm.Fake{Default: []byte(validPlanJSON)}
	deps, _ := newDeps(d, fake)

	p := copyFixture(t, "worst.xlsx")
	id := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id)

	poIdx := headerIndexOf(t, p, "Contratti firmati", "PO")

	s := findSheet(t, readSheets(t, d, id), "Contratti firmati")
	var stats statsJSON
	unmarshalJSON(t, s.Stats.V, &stats)
	if poIdx >= len(stats.Fill) {
		t.Fatalf("PO index %d outside fill stats of length %d", poIdx, len(stats.Fill))
	}
	if stats.Fill[poIdx] != 600 {
		t.Fatalf("PO fill = %d, want 600", stats.Fill[poIdx])
	}
	if containsString(stats.Pruned, "PO") {
		t.Fatal("PO column was pruned but is filled from row 1000 on")
	}
}

// TestProfile_WidePrune: worst.xlsx sheet "Placement Q2" spreads 30 real
// columns over ~1,000 slots; the empty pad columns are pruned, so exactly 30
// columns reach the LLM.
func TestProfile_WidePrune(t *testing.T) {
	d := dbtest.New(t)
	fake := &llm.Fake{Default: []byte(validPlanJSON)}
	deps, _ := newDeps(d, fake)

	p := copyFixture(t, "worst.xlsx")
	id := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id)

	var user string
	for _, call := range fake.Calls() {
		if strings.Contains(call.User, "SHEET: Placement Q2\n") {
			user = call.User
			break
		}
	}
	if user == "" {
		t.Fatal("no LLM call for sheet Placement Q2")
	}
	re := regexp.MustCompile(`(?m)^- \[\d+\]`)
	if got := len(re.FindAllString(user, -1)); got != 30 {
		t.Fatalf("column entries in the prompt = %d, want 30", got)
	}

	s := findSheet(t, readSheets(t, d, id), "Placement Q2")
	var stats statsJSON
	unmarshalJSON(t, s.Stats.V, &stats)
	if kept := len(stats.Fill) - len(stats.Pruned); kept != 30 {
		t.Fatalf("kept columns = %d (%d total, %d pruned), want 30", kept, len(stats.Fill), len(stats.Pruned))
	}
}

// TestProfile_RememberedLayoutSkipsLLM: with a saved mapping for every sheet
// signature and no defaults needed, the whole import goes straight to
// splitting and the LLM is never called.
//
// typical.xlsx is the fixture because every one of its sheets has a detected
// header row: worst.xlsx's note sheet holds content without a header, and
// such a sheet is now sent to the LLM by design (a mapping cannot exist for
// it — it has no signature).
func TestProfile_RememberedLayoutSkipsLLM(t *testing.T) {
	d := dbtest.New(t)
	fake := &llm.Fake{} // any call would error: the fake has no responses
	deps, q := newDeps(d, fake)

	p := copyFixture(t, "typical.xlsx")

	// Pre-save one mapping per detected sheet signature (as a confirmed
	// import would have): column plan only, no defaults, the first column
	// as the client name (a plan mapping nothing is never remembered, and
	// confirm refuses a records sheet that maps nothing).
	wb, err := reader.Open(p, "xlsx")
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	for _, name := range wb.Sheets() {
		rows, err := wb.Rows(name)
		if err != nil {
			t.Fatal(err)
		}
		var first [][]string
		for len(first) < 50 && rows.Next() {
			v, err := rows.Values()
			if err != nil {
				t.Fatal(err)
			}
			first = append(first, v)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		idx := Detect(first)
		if idx < 0 {
			continue // no header: such sheets skip on their own
		}
		headers := first[idx]
		cols := make([]plan.Column, len(headers))
		for i, h := range headers {
			cols[i] = plan.Column{Index: i, Header: h, Target: plan.Ignore, Parser: plan.ParserText}
		}
		cols[0].Target = plan.ClientName
		mp := plan.Sheet{Role: plan.RoleRecords, HeaderRow: idx + 1, Columns: cols}
		mpb, err := json.Marshal(mp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.X.NewQuery(`INSERT INTO import_mappings (header_signature, headers, plan)
			VALUES ({:sig}, {:headers}, {:plan}::jsonb)
			ON CONFLICT (header_signature) DO NOTHING`).
			Bind(dbx.Params{"sig": Signature(headers), "headers": headers, "plan": string(mpb)}).
			WithContext(bg).Execute(); err != nil {
			t.Fatal(err)
		}
	}

	id := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id)

	if got := len(fake.Calls()); got != 0 {
		t.Fatalf("LLM was called %d times, want 0", got)
	}
	j := readJob(t, d, id)
	if j.Status != "splitting" {
		t.Fatalf("status = %q, want splitting (error: %v)", j.Status, j.Error)
	}
	if len(q.ids) != 1 || q.ids[0] != id {
		t.Fatalf("split enqueued for %v, want [%s]", q.ids, id)
	}
	for _, s := range readSheets(t, d, id) {
		switch s.Role {
		case "skip":
			if s.PlanSource != "none" {
				t.Fatalf("sheet %q: skip plan_source = %q", s.SheetName, s.PlanSource)
			}
		default:
			if s.PlanSource != "memory" || s.MappingID == nil {
				t.Fatalf("sheet %q: plan_source %q, mapping %v — want memory",
					s.SheetName, s.PlanSource, s.MappingID)
			}
		}
	}
}

// TestProfile_LLMFailureFallsBack: three malformed responses per sheet end in
// the empty plan (every column ignore) and the review, never a stuck import.
func TestProfile_LLMFailureFallsBack(t *testing.T) {
	d := dbtest.New(t)
	fake := &llm.Fake{Default: []byte("this is not json")}
	deps, _ := newDeps(d, fake)

	p := copyFixture(t, "best.xlsx")
	id := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id)

	j := readJob(t, d, id)
	if j.Status != "awaiting_review" {
		t.Fatalf("status = %q, want awaiting_review (error: %v)", j.Status, j.Error)
	}
	sheets := readSheets(t, d, id)
	var llmSheets int
	for _, s := range sheets {
		if s.PlanSource != "llm" {
			t.Fatalf("sheet %q: plan_source = %q, want llm", s.SheetName, s.PlanSource)
		}
		if s.Role != string(plan.RoleRecords) {
			t.Fatalf("sheet %q: role = %q, want records", s.SheetName, s.Role)
		}
		if len(s.Plan.V.Columns) == 0 {
			t.Fatalf("sheet %q: empty plan has no columns", s.SheetName)
		}
		for _, c := range s.Plan.V.Columns {
			if c.Target != plan.Ignore {
				t.Fatalf("sheet %q column %d: target = %q, want ignore", s.SheetName, c.Index, c.Target)
			}
		}
		llmSheets++
	}
	if got := len(fake.Calls()); got != 3*llmSheets {
		t.Fatalf("LLM calls = %d, want 3 per sheet (%d sheets)", got, llmSheets)
	}
}

// beyondWindowWorkbook writes a workbook whose only sheet buries its header
// beyond the 50-row detection window: 60 non-empty single-cell filler rows
// (so they occupy the window), the real header at row 61, then data rows.
// The heuristic scans the first 50 yielded rows and finds nothing.
func beyondWindowWorkbook(t *testing.T) string {
	t.Helper()
	f := excelize.NewFile()
	const sheet = "Ritardo"
	if err := f.SetSheetName("Sheet1", sheet); err != nil {
		t.Fatal(err)
	}
	for r := 1; r <= 60; r++ {
		if err := f.SetCellValue(sheet, fmt.Sprintf("A%d", r),
			fmt.Sprintf("Riga di riempimento numero %d, oltre la finestra di rilevamento", r)); err != nil {
			t.Fatal(err)
		}
	}
	for c, h := range []string{"Cliente", "Nome candidato", "RAL"} {
		if err := f.SetCellValue(sheet, fmt.Sprintf("%c61", 'A'+c), h); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		r := 62 + i
		vals := []string{fmt.Sprintf("Cliente %d", i), fmt.Sprintf("Candidato %d", i), fmt.Sprintf("35000,%d", i)}
		for c, v := range vals {
			if err := f.SetCellValue(sheet, fmt.Sprintf("%c%d", 'A'+c, r), v); err != nil {
				t.Fatal(err)
			}
		}
	}
	p := filepath.Join(t.TempDir(), "ritardo.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func countNotifications(t *testing.T, d *db.DB, id uuid.UUID, kind string) int {
	t.Helper()
	var n int
	if err := d.X.NewQuery(`SELECT count(*) FROM notifications
		WHERE kind = {:kind} AND import_job_id = {:id}::uuid`).
		Bind(dbx.Params{"kind": kind, "id": id}).WithContext(bg).Row(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestProfile_HeuristicMissGoesToReview: a data sheet whose header sits
// beyond the 50-row detection window must not vanish. The LLM answers the
// "header row: none detected" prompt with a plan naming the header row; the
// sampling pass is re-driven from it, and the import stops at the review.
func TestProfile_HeuristicMissGoesToReview(t *testing.T) {
	d := dbtest.New(t)
	fake := &llm.Fake{Default: []byte(`{"role":"records","header_row":5,"columns":[{"index":0,"header":"","target":"client.name","parser":"text","parser_options":{},"confidence":0.9,"rationale":""}]}`)}
	deps, _ := newDeps(d, fake)

	p := beyondWindowWorkbook(t)
	id := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id)

	// The unanchored prompt went to the LLM.
	calls := fake.Calls()
	if len(calls) == 0 {
		t.Fatal("the LLM was never asked about the unanchored sheet")
	}
	if !strings.Contains(calls[0].User, "HEADER ROW: none detected") {
		t.Fatalf("prompt does not say the header row is undetected: %.120s", calls[0].User)
	}

	j := readJob(t, d, id)
	if j.Status != "awaiting_review" {
		t.Fatalf("status = %q, want awaiting_review (error: %v)", j.Status, j.Error)
	}
	if got := countNotifications(t, d, id, "review_ready"); got != 1 {
		t.Fatalf("review_ready notifications = %d, want 1", got)
	}

	sheets := readSheets(t, d, id)
	if len(sheets) != 1 {
		t.Fatalf("sheets = %v, want one", sheetNames(sheets))
	}
	s := sheets[0]
	if s.Role != string(plan.RoleRecords) || s.PlanSource != "llm" {
		t.Fatalf("role/plan_source = %q/%q, want records/llm", s.Role, s.PlanSource)
	}
	if s.Plan.V.HeaderRow != 5 {
		t.Fatalf("plan header_row = %d, want the LLM-proposed 5", s.Plan.V.HeaderRow)
	}
	// The re-driven pass re-derived the header (the filler line the LLM
	// named) and its signature, and counted the rows below it.
	if len(s.Signature) == 0 {
		t.Fatal("header_signature is NULL after the re-driven pass")
	}
	if j.TotalRows != 61 {
		t.Fatalf("total_rows = %d, want 61 (rows 6..66 after the proposed header row 5)", j.TotalRows)
	}
	var samples samplesJSON
	unmarshalJSON(t, s.Samples.V, &samples)
	if len(samples.Rows) == 0 {
		t.Fatal("the re-driven pass produced no sampled rows")
	}
}

// TestProfile_HeuristicMissLLMFailureGoesToReview: when the LLM cannot
// classify a content sheet without a detected header either, the sheet is
// skipped (plan_source "llm") but the import still stops at the review —
// never a silent no-op import.
func TestProfile_HeuristicMissLLMFailureGoesToReview(t *testing.T) {
	d := dbtest.New(t)
	fake := &llm.Fake{Default: []byte("this is not json")}
	deps, _ := newDeps(d, fake)

	p := beyondWindowWorkbook(t)
	id := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id)

	j := readJob(t, d, id)
	if j.Status != "awaiting_review" {
		t.Fatalf("status = %q, want awaiting_review (error: %v)", j.Status, j.Error)
	}
	if got := countNotifications(t, d, id, "review_ready"); got != 1 {
		t.Fatalf("review_ready notifications = %d, want 1", got)
	}
	if len(fake.Calls()) != 3 {
		t.Fatalf("LLM calls = %d, want 3 (one attempt plus two retries)", len(fake.Calls()))
	}

	s := findSheet(t, readSheets(t, d, id), "Ritardo")
	if s.Role != "skip" || s.PlanSource != "llm" {
		t.Fatalf("role/plan_source = %q/%q, want skip/llm", s.Role, s.PlanSource)
	}
	if s.Plan.V.SkipReason == nil || *s.Plan.V.SkipReason != "no header row detected" {
		t.Fatalf("skip_reason = %v, want %q", s.Plan.V.SkipReason, "no header row detected")
	}
	// No header was ever detected: the signature stays NULL, not the hash
	// of an empty header list.
	if len(s.Signature) != 0 {
		t.Fatalf("header_signature = %x, want NULL without a detected header", s.Signature)
	}
}

// TestPrompt_HeaderRowBeyondHeadWindow: when the detected header row lies
// beyond the 10-row head window its cells are sent explicitly, and the
// COLUMNS list names them.
func TestPrompt_HeaderRowBeyondHeadWindow(t *testing.T) {
	f := excelize.NewFile()
	const sheet = "Tardi"
	if err := f.SetSheetName("Sheet1", sheet); err != nil {
		t.Fatal(err)
	}
	for r := 1; r <= 14; r++ {
		if err := f.SetCellValue(sheet, fmt.Sprintf("A%d", r),
			fmt.Sprintf("Intestazione di riempimento numero %d del report", r)); err != nil {
			t.Fatal(err)
		}
	}
	for c, h := range []string{"Cliente", "Nome candidato", "RAL"} {
		if err := f.SetCellValue(sheet, fmt.Sprintf("%c15", 'A'+c), h); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		r := 16 + i
		vals := []string{fmt.Sprintf("Cliente %d", i), fmt.Sprintf("Candidato %d", i), "35000"}
		for c, v := range vals {
			if err := f.SetCellValue(sheet, fmt.Sprintf("%c%d", 'A'+c, r), v); err != nil {
				t.Fatal(err)
			}
		}
	}
	p := filepath.Join(t.TempDir(), "tardi.xlsx")
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}

	d := dbtest.New(t)
	fake := &llm.Fake{Default: []byte(validPlanJSON)}
	deps, _ := newDeps(d, fake)
	id := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id)

	var user string
	for _, call := range fake.Calls() {
		if strings.Contains(call.User, "SHEET: Tardi\n") {
			user = call.User
			break
		}
	}
	if user == "" {
		t.Fatal("no LLM call for sheet Tardi")
	}
	// The header row 15 sits beyond the 10 head rows: sent explicitly.
	if !strings.Contains(user, "HEADER ROW (row 15): Cliente | Nome candidato | RAL") {
		t.Fatalf("prompt misses the explicit header row cells:\n%s", user)
	}
	// The COLUMNS list names the columns from the real header row.
	if !strings.Contains(user, `"Nome candidato"`) {
		t.Fatalf("prompt COLUMNS do not use the header cells:\n%s", user)
	}
	// The detected header row is stored.
	s := findSheet(t, readSheets(t, d, id), sheet)
	if s.HeaderRow == nil || *s.HeaderRow != 15 {
		t.Fatalf("header_row = %v, want 15", s.HeaderRow)
	}
}

// TestProfile_HeaderOnlySheet: a sheet with a header row and no data rows is
// skipped without an LLM call; an import of only such sheets goes straight to
// splitting.
func TestProfile_HeaderOnlySheet(t *testing.T) {
	d := dbtest.New(t)
	fake := &llm.Fake{}
	deps, q := newDeps(d, fake)

	p := filepath.Join(t.TempDir(), "headers.xlsx")
	f := excelize.NewFile()
	f.SetSheetName("Sheet1", "Dati")
	if err := f.SetCellValue("Dati", "A1", "Cliente"); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("Dati", "B1", "Nome candidato"); err != nil {
		t.Fatal(err)
	}
	if err := f.SaveAs(p); err != nil {
		t.Fatal(err)
	}

	id := insertTestJob(t, d, p, "xlsx")
	runProfile(t, deps, id)

	if got := len(fake.Calls()); got != 0 {
		t.Fatalf("LLM calls = %d, want 0", got)
	}
	sheets := readSheets(t, d, id)
	if len(sheets) != 1 {
		t.Fatalf("sheets = %v, want one", sheetNames(sheets))
	}
	s := sheets[0]
	if s.Role != "skip" {
		t.Fatalf("role = %q, want skip", s.Role)
	}
	if s.Plan.V.SkipReason == nil || *s.Plan.V.SkipReason != "no data rows" {
		t.Fatalf("skip_reason = %v, want %q", s.Plan.V.SkipReason, "no data rows")
	}
	if s.HeaderRow == nil || *s.HeaderRow != 1 {
		t.Fatalf("header_row = %v, want 1", s.HeaderRow)
	}
	j := readJob(t, d, id)
	if j.Status != "splitting" {
		t.Fatalf("status = %q, want splitting (all sheets skip)", j.Status)
	}
	if len(q.ids) != 1 {
		t.Fatalf("split enqueued %d times, want 1", len(q.ids))
	}
}

// TestHeader_Detect pins the detection heuristic: the title rows are skipped,
// the width is the columns actually used by the sheet (wide sheets keep their
// sparse header), single-column sheets are never headers.
func TestHeader_Detect(t *testing.T) {
	title := func() []string { return []string{"Report placement - uso interno"} }
	header := make([]string, 20)
	for i := range header {
		header[i] = fmt.Sprintf("colonna %d", i)
	}
	data := func() []string {
		row := make([]string, 20)
		for i := range row {
			row[i] = fmt.Sprintf("valore %d", i)
		}
		return row
	}
	first := [][]string{title(), title(), header, data(), data(), data()}
	if got := Detect(first); got != 2 {
		t.Fatalf("Detect = %d, want 2 (0-based header row)", got)
	}

	// A single-column sheet is never a header.
	if got := Detect([][]string{{"uno"}, {"due"}, {"tre"}}); got != -1 {
		t.Fatalf("single column Detect = %d, want -1", got)
	}

	// Only titles: no header anywhere.
	if got := Detect([][]string{title(), title()}); got != -1 {
		t.Fatalf("titles only Detect = %d, want -1", got)
	}

	// Empty input.
	if got := Detect(nil); got != -1 {
		t.Fatalf("nil Detect = %d, want -1", got)
	}
}

// TestSignature: the header signature is stable under case, accents and
// whitespace, and differs for different headers.
func TestSignature(t *testing.T) {
	a := Signature([]string{"  ÀÉ Spa ", "Nome   Cliente"})
	b := Signature([]string{"ae spa", "nome cliente"})
	if string(a) != string(b) {
		t.Fatalf("signatures differ: %x vs %x", a, b)
	}
	c := Signature([]string{"ae spa", "altro cliente"})
	if string(a) == string(c) {
		t.Fatal("different headers must not share a signature")
	}
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// headerIndexOf opens the workbook and returns the 0-based index of the named
// column within the sheet's detected header row.
func headerIndexOf(t *testing.T, path, sheet, column string) int {
	t.Helper()
	wb, err := reader.Open(path, "xlsx")
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	rows, err := wb.Rows(sheet)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var first [][]string
	for len(first) < 50 && rows.Next() {
		v, err := rows.Values()
		if err != nil {
			t.Fatal(err)
		}
		first = append(first, v)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	idx := Detect(first)
	if idx < 0 {
		t.Fatalf("no header detected on %q", sheet)
	}
	for i, h := range first[idx] {
		if strings.TrimSpace(h) == column {
			return i
		}
	}
	t.Fatalf("column %q not in header row of %q: %q", column, sheet, first[idx])
	return -1
}
