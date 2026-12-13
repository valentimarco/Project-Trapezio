package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/config"
	"gyver/internal/db/dbtest"
	apphttp "gyver/internal/http"
	"gyver/internal/jobs"
	"gyver/internal/pipeline"
	"gyver/internal/storage"
)

// setupImporter builds the server with the import pipeline mounted: the plan
// review routes only exist when the importer's DB and River client are set.
// The store is rooted in a temp dir so tests can watch chunk files.
func setupImporter(t *testing.T) env {
	t.Helper()
	d := dbtest.New(t)
	rc, err := jobs.New(d, jobs.Config{}) // insert-only client
	if err != nil {
		t.Fatal(err)
	}
	store := storage.NewLocal(t.TempDir())
	srv := httptest.NewServer(apphttp.NewServer(apphttp.Deps{
		Config:   config.Config{},
		DB:       d,
		Importer: &pipeline.Deps{DB: d, River: rc, Store: store},
	}))
	t.Cleanup(srv.Close)
	return env{srv: srv, db: d, store: store}
}

// mkImport inserts an import_jobs row in the given status.
func mkImport(t *testing.T, e env, status string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := e.db.X.NewQuery(`INSERT INTO import_jobs
		(id, upload_id, storage_key, file_name, file_ext, file_size, status)
		VALUES ({:id}::uuid, {:up}, '/tmp/x.xlsx', 'x.xlsx', 'xlsx', 10, {:status}::import_status)`).
		Bind(dbx.Params{"id": id, "up": uuid.NewString(), "status": status}).
		WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

// mkSheet inserts an import_sheets row; samples and stats may be "" for '{}'.
func mkSheet(t *testing.T, e env, jobID, name, role, planJSON, planOriginalJSON, source, samples, stats string) string {
	t.Helper()
	if _, err := e.db.X.NewQuery(`INSERT INTO import_sheets
		(import_job_id, sheet_index, sheet_name, role, header_row, header_signature,
		 plan, plan_original, plan_source, samples, column_stats, total_rows)
		VALUES ({:job}::uuid,
			(SELECT coalesce(max(sheet_index), -1) + 1 FROM import_sheets WHERE import_job_id = {:job}::uuid),
			{:name}, {:role}::sheet_role, 1, {:sig},
			{:plan}::jsonb, {:plan_original}::jsonb, {:source},
			{:samples}::jsonb, {:stats}::jsonb, 2)`).
		Bind(dbx.Params{
			"job":           jobID,
			"name":          name,
			"role":          role,
			"sig":           []byte(uuid.NewString()),
			"plan":          planJSON,
			"plan_original": planOriginalJSON,
			"source":        source,
			"samples":       samples,
			"stats":         stats,
		}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := e.db.X.NewQuery(`SELECT id FROM import_sheets WHERE import_job_id = {:job}::uuid AND sheet_name = {:name}`).
		Bind(dbx.Params{"job": jobID, "name": name}).WithContext(context.Background()).Row(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

// validPlan maps the client name, so the confirm check has nothing fatal.
const validPlan = `{"name":"Dati","role":"records","header_row":1,"columns":[
	{"index":0,"header":"Cliente","target":"client.name","parser":"text","parser_options":{},"confidence":0.9}],
	"defaults":{"candidate.full_name":"Rossi"}}`

const validSamples = `{"head":[["Cliente"],["Acme"]],"rows":[{"row_number":5,"values":["Beta"]}]}`

const validStats = `{"fill":[2],"pruned":[]}`

// TestPlan_GetIncludesPreview: the plan response carries the live preview,
// one row per head row plus one per sampled row.
func TestPlan_GetIncludesPreview(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_review")
	planJSON := `{"name":"Dati","role":"records","header_row":1,"columns":[
		{"index":0,"header":"Cliente","target":"client.name","parser":"text","parser_options":{},"confidence":0.9},
		{"index":1,"header":"RAL","target":"placement.ral","parser":"money","parser_options":{},"confidence":0.8}],
		"defaults":{}}`
	samples := `{"head":[["Cliente","RAL"],["Acme","30000"]],
		"rows":[{"row_number":5,"values":["Beta","28000"]}]}`
	mkSheet(t, e, job, "Dati", "records", planJSON, planJSON, "llm", samples, `{"fill":[2,2],"pruned":[]}`)

	st, body := e.do(t, "GET", "/imports/"+job+"/plan", "")
	if st != http.StatusOK {
		t.Fatalf("GET plan = %d %v", st, body)
	}
	sheets, _ := body["sheets"].([]any)
	if len(sheets) != 1 {
		t.Fatalf("sheets = %v, want 1", sheets)
	}
	s := sheets[0].(map[string]any)
	preview, _ := s["preview"].([]any)
	if len(preview) != 3 { // 2 head rows + 1 sampled row
		t.Fatalf("preview rows = %d, want 3", len(preview))
	}
	// The sampled row is the third: its RAL cell parsed the raw "28000".
	cells, _ := preview[2].([]any)
	if len(cells) != 2 {
		t.Fatalf("preview cells = %d, want 2", len(cells))
	}
	ral := cells[1].(map[string]any)
	if ral["raw"] != "28000" {
		t.Fatalf("raw = %v, want 28000", ral["raw"])
	}
	if ral["value"] == nil {
		t.Fatalf("value = %v, want the parsed money", ral["value"])
	}
	if ral["issue"] != nil {
		t.Fatalf("issue = %v, want none", ral["issue"])
	}
	if s["plan_source"] != "llm" {
		t.Fatalf("plan_source = %v", s["plan_source"])
	}
	if s["total_rows"].(float64) != 2 {
		t.Fatalf("total_rows = %v", s["total_rows"])
	}
	if s["mapping_id"] != nil {
		t.Fatalf("mapping_id = %v, want absent", s["mapping_id"])
	}
}

// TestPlan_GetPaginatedAndSingleSheet: the plan list honours limit/offset
// with the total of the whole set, and the single-sheet route returns one
// sheet's full payload — 404 for another import's sheet.
func TestPlan_GetPaginatedAndSingleSheet(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_review")
	id1 := mkSheet(t, e, job, "Uno", "records", validPlan, validPlan, "llm", validSamples, validStats)
	mkSheet(t, e, job, "Due", "skip", validPlan, validPlan, "llm", validSamples, validStats)
	mkSheet(t, e, job, "Tre", "skip", validPlan, validPlan, "llm", validSamples, validStats)

	st, out := e.do(t, "GET", "/imports/"+job+"/plan?limit=2&offset=0", "")
	if st != http.StatusOK {
		t.Fatalf("GET plan = %d %v", st, out)
	}
	sheets := out["sheets"].([]any)
	if len(sheets) != 2 || out["total"].(float64) != 3 {
		t.Fatalf("page = %d sheets, total = %v, want 2 / 3", len(sheets), out["total"])
	}
	first := sheets[0].(map[string]any)
	if first["name"] != "Uno" {
		t.Fatalf("first sheet = %v, want Uno (file order)", first["name"])
	}

	st, out = e.do(t, "GET", "/imports/"+job+"/plan?limit=2&offset=2", "")
	if st != http.StatusOK {
		t.Fatalf("GET plan offset = %d %v", st, out)
	}
	if s := out["sheets"].([]any); len(s) != 1 || s[0].(map[string]any)["name"] != "Tre" {
		t.Fatalf("last page = %v, want Tre alone", out["sheets"])
	}

	// Single sheet: same payload shape as one list item.
	st, out = e.do(t, "GET", "/imports/"+job+"/plan/sheets/"+id1, "")
	if st != http.StatusOK {
		t.Fatalf("GET plan sheet = %d %v", st, out)
	}
	if out["id"] != id1 || out["name"] != "Uno" || out["plan"] == nil {
		t.Fatalf("single sheet = %v", out)
	}

	// Another import's sheet id is a 404, not a leak.
	job2 := mkImport(t, e, "awaiting_review")
	st, out = e.do(t, "GET", "/imports/"+job2+"/plan/sheets/"+id1, "")
	if st != http.StatusNotFound {
		t.Fatalf("cross-import sheet = %d, want 404", st)
	}

	// And a missing import is a 404 with the standard envelope.
	st, _ = e.do(t, "GET", "/imports/00000000-0000-0000-0000-000000000000/plan", "")
	if st != http.StatusNotFound {
		t.Fatalf("missing import = %d, want 404", st)
	}
}

// TestPlan_PutOnlyInAwaitingReview: the edit is refused once the import has
// moved on, with the current status in the error details.
func TestPlan_PutOnlyInAwaitingReview(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "processing")
	sheetID := mkSheet(t, e, job, "Dati", "records", validPlan, validPlan, "llm", validSamples, validStats)

	body := `{"sheets":[{"sheet_id":"` + sheetID + `","plan":` + validPlan + `}]}`
	st, out := e.do(t, "PUT", "/imports/"+job+"/plan", body)
	if st != http.StatusConflict {
		t.Fatalf("PUT plan = %d %v", st, out)
	}
	details, _ := out["error"].(map[string]any)["details"].(map[string]any)
	if details["status"] != "processing" {
		t.Fatalf("details = %v, want the current status", details)
	}

	// And the same edit in awaiting_review goes through, with warnings.
	job2 := mkImport(t, e, "awaiting_review")
	plan := `{"name":"Dati","role":"records","header_row":1,"columns":[
		{"index":0,"header":"Cliente","target":"client.name","parser":"text","parser_options":{},"confidence":0.9},
		{"index":1,"header":"Cliente 2","target":"client.name","parser":"text","parser_options":{},"confidence":0.5}],
		"defaults":{}}`
	sheet2 := mkSheet(t, e, job2, "Dati", "records", plan, plan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	st, out = e.do(t, "PUT", "/imports/"+job2+"/plan", `{"sheets":[{"sheet_id":"`+sheet2+`","plan":`+plan+`}]}`)
	if st != http.StatusOK {
		t.Fatalf("PUT plan = %d %v", st, out)
	}
	warnings, _ := out["warnings"].([]any)
	if len(warnings) == 0 {
		t.Fatalf("warnings = %v, want the duplicate-target demotion", out["warnings"])
	}
	// The cleaned plan is stored: the second column was demoted to ignore.
	st, out = e.do(t, "GET", "/imports/"+job2+"/plan", "")
	if st != http.StatusOK {
		t.Fatalf("GET plan = %d %v", st, out)
	}
	sheet := out["sheets"].([]any)[0].(map[string]any)
	cols, _ := sheet["plan"].(map[string]any)["columns"].([]any)
	if len(cols) != 2 || cols[1].(map[string]any)["target"] != "ignore" {
		t.Fatalf("stored columns = %v, want the second demoted to ignore", cols)
	}
}

// TestConfirm_FatalMissingCandidate: a records sheet with placement fields
// but no client or candidate identity refuses to confirm, naming the sheet.
func TestConfirm_FatalMissingCandidate(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_review")
	plan := `{"name":"Dati","role":"records","header_row":1,"columns":[
		{"index":0,"header":"RAL","target":"placement.ral","parser":"money","parser_options":{},"confidence":0.8}],
		"defaults":{}}`
	mkSheet(t, e, job, "Dati", "records", plan, plan, "llm", validSamples, validStats)

	st, out := e.do(t, "POST", "/imports/"+job+"/confirm", "")
	if st != http.StatusUnprocessableEntity {
		t.Fatalf("confirm = %d %v", st, out)
	}
	if errCode(out) != "validation_failed" {
		t.Fatalf("code = %q, want validation_failed", errCode(out))
	}
	list, _ := out["error"].(map[string]any)["details"].([]any)
	found := false
	for _, it := range list {
		if s, _ := it.(string); strings.Contains(s, "Dati") {
			found = true
		}
	}
	if !found {
		t.Fatalf("details %v do not name the sheet", list)
	}
	// Nothing moved.
	st, out = e.do(t, "GET", "/imports/"+job, "")
	if st != http.StatusOK || out["status"] != "awaiting_review" {
		t.Fatalf("import after refused confirm = %d %v", st, out)
	}
}

// TestConfirm_SavesColumnPlanOnly: the mapping upsert stores the column plan
// (never the sheet defaults), the import moves to splitting and one split job
// is enqueued.
func TestConfirm_SavesColumnPlanOnly(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_review")
	sheetID := mkSheet(t, e, job, "Dati", "records", validPlan, validPlan, "llm", validSamples, validStats)

	var sig []byte
	if err := e.db.X.NewQuery(`SELECT header_signature FROM import_sheets WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": sheetID}).WithContext(context.Background()).Row(&sig); err != nil {
		t.Fatal(err)
	}

	st, out := e.do(t, "POST", "/imports/"+job+"/confirm", "")
	if st != http.StatusAccepted {
		t.Fatalf("confirm = %d %v", st, out)
	}
	if out["status"] != "splitting" {
		t.Fatalf("body = %v, want status splitting", out)
	}

	st, out = e.do(t, "GET", "/imports/"+job, "")
	if out["status"] != "splitting" {
		t.Fatalf("import status = %v, want splitting", out["status"])
	}

	// The mapping holds the column plan only: no defaults key, ever.
	var stored string
	if err := e.db.X.NewQuery(`SELECT plan::text FROM import_mappings WHERE header_signature = {:sig}`).
		Bind(dbx.Params{"sig": sig}).WithContext(context.Background()).Row(&stored); err != nil {
		t.Fatalf("mapping not found: %v", err)
	}
	if strings.Contains(stored, "defaults") {
		t.Fatalf("mapping plan = %s, must not carry defaults", stored)
	}
	if !strings.Contains(stored, "client.name") {
		t.Fatalf("mapping plan = %s, want the mapped column", stored)
	}
	// The sheet keeps its defaults.
	if err := e.db.X.NewQuery(`SELECT plan::text FROM import_sheets WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": sheetID}).WithContext(context.Background()).Row(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stored, "candidate.full_name") {
		t.Fatalf("sheet plan = %s, want the defaults kept on the sheet", stored)
	}

	// Exactly one split job for the import.
	var one int
	if err := e.db.X.NewQuery(`SELECT count(*) FROM river_job WHERE kind = 'split'
		AND args->>'import_job_id' = {:id}`).
		Bind(dbx.Params{"id": job}).WithContext(context.Background()).Row(&one); err != nil {
		t.Fatal(err)
	}
	if one != 1 {
		t.Fatalf("split jobs = %d, want 1", one)
	}
}

// TestImports_ListAndGet: the needs_action filter lists the three waiting
// states, upload_id and status filter narrow the list, and the detail carries
// the counters; an unknown id is a 404.
func TestImports_ListAndGet(t *testing.T) {
	e := setupImporter(t)
	review := mkImport(t, e, "awaiting_review")
	mkImport(t, e, "processing")
	mkImport(t, e, "awaiting_matches")

	st, out := e.do(t, "GET", "/imports?needs_action=true", "")
	if st != http.StatusOK {
		t.Fatalf("list = %d %v", st, out)
	}
	items, _ := out["items"].([]any)
	if len(items) != 2 || out["total"].(float64) != 2 {
		t.Fatalf("needs_action items = %v total %v, want 2", items, out["total"])
	}
	statuses := map[string]bool{}
	for _, it := range items {
		statuses[it.(map[string]any)["status"].(string)] = true
	}
	if !statuses["awaiting_review"] || !statuses["awaiting_matches"] {
		t.Fatalf("statuses = %v", statuses)
	}

	st, out = e.do(t, "GET", "/imports?status=processing", "")
	if st != http.StatusOK || out["total"].(float64) != 1 {
		t.Fatalf("status filter = %d %v", st, out)
	}
	st, out = e.do(t, "GET", "/imports?status=bogus", "")
	if st != http.StatusBadRequest {
		t.Fatalf("bogus status = %d %v", st, out)
	}

	// upload_id finds the job a lost create response left behind.
	var uploadID string
	if err := e.db.X.NewQuery(`SELECT upload_id FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": review}).WithContext(context.Background()).Row(&uploadID); err != nil {
		t.Fatal(err)
	}
	st, out = e.do(t, "GET", "/imports?upload_id="+uploadID, "")
	if st != http.StatusOK || out["total"].(float64) != 1 {
		t.Fatalf("upload_id filter = %d %v", st, out)
	}

	st, out = e.do(t, "GET", "/imports/"+review, "")
	if st != http.StatusOK || out["status"] != "awaiting_review" {
		t.Fatalf("get = %d %v", st, out)
	}
	if _, ok := out["done_chunks"]; !ok {
		t.Fatalf("detail %v misses the chunk counters", out)
	}
	st, _ = e.do(t, "GET", "/imports/"+uuid.NewString(), "")
	if st != http.StatusNotFound {
		t.Fatalf("unknown id = %d, want 404", st)
	}
	st, _ = e.do(t, "GET", "/imports/not-a-uuid", "")
	if st != http.StatusNotFound {
		t.Fatalf("bad id = %d, want 404", st)
	}
}

// TestConfirm_DoubleClick: two racing confirms give one 202 and one 409, and
// exactly one split job.
func TestConfirm_DoubleClick(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_review")
	mkSheet(t, e, job, "Dati", "records", validPlan, validPlan, "llm", validSamples, validStats)

	type result struct {
		status int
		body   map[string]any
	}
	results := make(chan result, 2)
	var start sync.WaitGroup
	start.Add(1)
	var done sync.WaitGroup
	for i := 0; i < 2; i++ {
		done.Add(1)
		go func() {
			defer done.Done()
			start.Wait()
			req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/imports/"+job+"/confirm", strings.NewReader(""))
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			out := map[string]any{}
			_ = json.NewDecoder(resp.Body).Decode(&out)
			results <- result{resp.StatusCode, out}
		}()
	}
	start.Done()
	done.Wait()
	close(results)

	codes := map[int]bool{}
	for r := range results {
		codes[r.status] = true
	}
	if !codes[http.StatusAccepted] || !codes[http.StatusConflict] {
		t.Fatalf("statuses = %v, want one 202 and one 409", codes)
	}
	var one int
	if err := e.db.X.NewQuery(`SELECT count(*) FROM river_job WHERE kind = 'split'
		AND args->>'import_job_id' = {:id}`).
		Bind(dbx.Params{"id": job}).WithContext(context.Background()).Row(&one); err != nil {
		t.Fatal(err)
	}
	if one != 1 {
		t.Fatalf("split jobs = %d, want 1", one)
	}
}

// TestConfirm_EmptyPlanNotRemembered: a sheet whose plan maps no column (the
// LLM's fallback) is never remembered as a layout — here a continuation
// sheet with the same header as its parent: remembering its empty plan would
// overwrite the parent's mapping under the shared header signature.
func TestConfirm_EmptyPlanNotRemembered(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_review")
	parent := mkSheet(t, e, job, "Dati", "records", validPlan, validPlan, "llm", validSamples, validStats)
	empty := `{"name":"Dati 2","role":"continuation","continuation_of":"Dati","header_row":1,"columns":[
		{"index":0,"header":"Cliente","target":"ignore","parser":"text","parser_options":{},"confidence":0}],
		"defaults":{}}`
	child := mkSheet(t, e, job, "Dati 2", "continuation", empty, empty, "llm", validSamples, validStats)
	if _, err := e.db.X.NewQuery(`UPDATE import_sheets SET continuation_of = {:p}::uuid WHERE id = {:c}::uuid`).
		Bind(dbx.Params{"p": parent, "c": child}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}

	st, out := e.do(t, "POST", "/imports/"+job+"/confirm", "")
	if st != http.StatusAccepted {
		t.Fatalf("confirm = %d %v", st, out)
	}
	var stored string
	if err := e.db.X.NewQuery(`SELECT m.plan::text FROM import_mappings m
		JOIN import_sheets s ON s.header_signature = m.header_signature WHERE s.id = {:id}::uuid`).
		Bind(dbx.Params{"id": parent}).WithContext(context.Background()).Row(&stored); err != nil {
		t.Fatalf("parent mapping: %v", err)
	}
	if !strings.Contains(stored, "client.name") {
		t.Fatalf("mapping plan = %s, want the parent's mapped columns, not the empty plan", stored)
	}
	if got := matchSheetMapping(t, e, child); got != "" {
		t.Fatalf("empty sheet mapping_id = %q, want none", got)
	}
}

func matchSheetMapping(t *testing.T, e env, sheetID string) string {
	t.Helper()
	var m *string
	if err := e.db.X.NewQuery(`SELECT mapping_id::text FROM import_sheets WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": sheetID}).WithContext(context.Background()).Row(&m); err != nil {
		t.Fatal(err)
	}
	if m == nil {
		return ""
	}
	return *m
}
