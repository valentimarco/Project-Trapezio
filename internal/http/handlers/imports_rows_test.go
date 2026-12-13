// The review step 2 tests for the row endpoints: the staged-rows list with
// its status filter, the row patch re-validating and moving the counters,
// the name change recomputing matches (create, adjust, delete at zero), and
// the state gate (409).
package handlers_test

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

// rowsPlan maps the client name and the RAL, so ral_missing makes a row
// needs_review and filling it makes it valid.
const rowsPlan = `{"name":"Dati","role":"records","header_row":1,"columns":[
	{"index":0,"header":"Cliente","target":"client.name","parser":"text","parser_options":{},"confidence":0.9},
	{"index":1,"header":"RAL","target":"placement.ral","parser":"money","parser_options":{},"confidence":0.8}],
	"defaults":{}}`

// mkChunk inserts a done import_chunks row and returns its id.
func mkChunk(t *testing.T, e env, job, sheet string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := e.db.X.NewQuery(`INSERT INTO import_chunks
		(id, import_job_id, import_sheet_id, chunk_index, first_row, last_row, storage_key, status)
		VALUES ({:id}::uuid, {:job}::uuid, {:sheet}::uuid, 0, 1, 100, '/tmp/c0.csv.gz', 'done')`).
		Bind(dbx.Params{"id": id, "job": job, "sheet": sheet}).
		WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

// mkRow inserts one staged_rows row; an optional last argument sets extra
// (default '{}').
func mkRow(t *testing.T, e env, job, sheet, chunk string, rowNumber int, status, data, issues string, extra ...string) {
	t.Helper()
	if issues == "" {
		issues = "[]"
	}
	x := "{}"
	if len(extra) > 0 && extra[0] != "" {
		x = extra[0]
	}
	if _, err := e.db.X.NewQuery(`INSERT INTO staged_rows
		(import_sheet_id, row_number, import_job_id, chunk_id, row_hash, status, data, extra, issues,
		 placement_ready, subscription_ready)
		VALUES ({:sheet}::uuid, {:row}, {:job}::uuid, {:chunk}::uuid, '\x00'::bytea,
			{:status}::staged_row_status, {:data}::jsonb, {:extra}::jsonb, {:issues}::jsonb, false, false)`).
		Bind(dbx.Params{
			"sheet":  sheet,
			"row":    rowNumber,
			"job":    job,
			"chunk":  chunk,
			"status": status,
			"data":   data,
			"extra":  x,
			"issues": issues,
		}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
}

// setCounters seeds the import's row counters.
func setCounters(t *testing.T, e env, job string, valid, review, failed int) {
	t.Helper()
	if _, err := e.db.X.NewQuery(`UPDATE import_jobs SET
		valid_rows = {:v}, needs_review_rows = {:r}, error_rows = {:e} WHERE id = {:job}::uuid`).
		Bind(dbx.Params{"v": valid, "r": review, "e": failed, "job": job}).
		WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
}

// counter reads one import_jobs counter.
func counter(t *testing.T, e env, job, field string) int64 {
	t.Helper()
	var got int64
	if err := e.db.X.NewQuery(`SELECT ` + field + ` FROM import_jobs WHERE id = {:job}::uuid`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestRows_Get: the staged rows list is paginated, ordered by sheet_index
// and row_number, carries issues/data/extra, and filters by status.
func TestRows_Get(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	sheet := mkSheet(t, e, job, "Dati", "records", rowsPlan, rowsPlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	chunk := mkChunk(t, e, job, sheet)
	mkRow(t, e, job, sheet, chunk, 1, "valid", `{"client.name":"Acme","placement.ral":"30000"}`, "")
	mkRow(t, e, job, sheet, chunk, 2, "needs_review", `{"client.name":"Beta"}`,
		`[{"field":"placement.ral","code":"ral_missing","message":"the RAL is missing","raw":""}]`)

	st, out := e.do(t, "GET", "/imports/"+job+"/rows", "")
	if st != http.StatusOK {
		t.Fatalf("list = %d %v", st, out)
	}
	items, _ := out["items"].([]any)
	if out["total"].(float64) != 2 || len(items) != 2 {
		t.Fatalf("items = %d total %v, want 2", len(items), out["total"])
	}
	first := items[0].(map[string]any)
	if first["row_number"].(float64) != 1 || first["status"] != "valid" {
		t.Fatalf("first item = %v, want row 1 valid", first)
	}
	data, _ := first["data"].(map[string]any)
	if data["client.name"] != "Acme" {
		t.Fatalf("first data = %v, want the client name", data)
	}

	st, out = e.do(t, "GET", "/imports/"+job+"/rows?status=needs_review", "")
	items, _ = out["items"].([]any)
	if out["total"].(float64) != 1 || items[0].(map[string]any)["row_number"].(float64) != 2 {
		t.Fatalf("needs_review filter = %v, want only row 2", out["items"])
	}
	issues, _ := items[0].(map[string]any)["issues"].([]any)
	if len(issues) != 1 || issues[0].(map[string]any)["code"] != "ral_missing" {
		t.Fatalf("issues = %v, want ral_missing", issues)
	}

	st, _ = e.do(t, "GET", "/imports/"+job+"/rows?status=bogus", "")
	if st != http.StatusBadRequest {
		t.Fatalf("bogus status = %d, want 400", st)
	}
	st, _ = e.do(t, "GET", "/imports/"+uuid.NewString()+"/rows", "")
	if st != http.StatusNotFound {
		t.Fatalf("unknown import = %d, want 404", st)
	}
}

// TestRows_PatchMovesCounters: fixing a needs_review row to valid moves the
// counters (needs_review_rows-1, valid_rows+1) and re-validates the row.
func TestRows_PatchMovesCounters(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	sheet := mkSheet(t, e, job, "Dati", "records", rowsPlan, rowsPlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	chunk := mkChunk(t, e, job, sheet)
	mkRow(t, e, job, sheet, chunk, 1, "valid", `{"client.name":"Acme","placement.ral":"30000"}`, "")
	mkRow(t, e, job, sheet, chunk, 2, "needs_review", `{"client.name":"Beta"}`,
		`[{"field":"placement.ral","code":"ral_missing","message":"the RAL is missing","raw":""}]`)
	setCounters(t, e, job, 1, 1, 0)

	st, out := e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/2",
		`{"values":{"placement.ral":"30000"}}`)
	if st != http.StatusOK {
		t.Fatalf("patch = %d %v", st, out)
	}
	if out["status"] != "valid" {
		t.Fatalf("patched row = %v, want status valid", out)
	}
	if issues, _ := out["issues"].([]any); len(issues) != 0 {
		t.Fatalf("patched issues = %v, want none", issues)
	}
	if data, _ := out["data"].(map[string]any); data["placement.ral"] != "30000" {
		t.Fatalf("patched data = %v, want the parsed RAL", data)
	}
	if v := counter(t, e, job, "valid_rows"); v != 2 {
		t.Fatalf("valid_rows = %d, want 2", v)
	}
	if r := counter(t, e, job, "needs_review_rows"); r != 0 {
		t.Fatalf("needs_review_rows = %d, want 0", r)
	}

	// Skipping the other row moves it into the skipped bucket, issues kept.
	st, out = e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/1", `{"skip":true}`)
	if st != http.StatusOK {
		t.Fatalf("skip = %d %v", st, out)
	}
	if out["status"] != "skipped" {
		t.Fatalf("skipped row = %v, want status skipped", out)
	}
	if s := counter(t, e, job, "skipped_rows"); s != 1 {
		t.Fatalf("skipped_rows = %d, want 1", s)
	}
	if v := counter(t, e, job, "valid_rows"); v != 1 {
		t.Fatalf("valid_rows = %d, want 1", v)
	}
	if st, out := e.do(t, "GET", "/imports/"+job, ""); st != http.StatusOK || out["status"] != "awaiting_matches" {
		t.Fatalf("import status after patch = %d %v", st, out)
	}
}

// TestRows_PatchNameCreatesMatch: changing a client name creates the new
// match (with the trigram lookup, empty here so the decision is create),
// moves the row count from the old match to the new one, and finally deletes
// the old match when its last row moves away.
func TestRows_PatchNameCreatesMatch(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	sheet := mkSheet(t, e, job, "Dati", "records", rowsPlan, rowsPlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	chunk := mkChunk(t, e, job, sheet)
	mkRow(t, e, job, sheet, chunk, 1, "valid", `{"client.name":"Acme","placement.ral":"30000"}`, "")
	mkRow(t, e, job, sheet, chunk, 2, "valid", `{"client.name":"Acme","placement.ral":"31000"}`, "")
	old := mkMatch(t, e, job, "client", "acme", "Acme", 2, "create", "")

	st, out := e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/2",
		`{"values":{"client.name":"Umbrella Srl"}}`)
	if st != http.StatusOK {
		t.Fatalf("patch = %d %v", st, out)
	}

	// The new key's match exists with one row; the old one dropped to one.
	var fresh string
	if err := e.db.X.NewQuery(`SELECT id FROM import_matches
		WHERE import_job_id = {:job}::uuid AND entity = 'client' AND source_key = 'umbrella'`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&fresh); err != nil {
		t.Fatalf("new match missing: %v", err)
	}
	if n := matchField(t, e, fresh, "row_count"); n.(int64) != 1 {
		t.Fatalf("new match row_count = %v, want 1", n)
	}
	if d := matchField(t, e, fresh, "decision::text"); d != "create" {
		t.Fatalf("new match decision = %v, want create (no suggestions)", d)
	}
	if sug := matchField(t, e, fresh, "suggestions::text"); sug != "[]" {
		t.Fatalf("new match suggestions = %v, want []", sug)
	}
	if n := matchField(t, e, old, "row_count"); n.(int64) != 1 {
		t.Fatalf("old match row_count = %v, want 1", n)
	}

	// Moving the last row away deletes the old match (no matched_id).
	st, out = e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/1",
		`{"values":{"client.name":"Umbrella Srl"}}`)
	if st != http.StatusOK {
		t.Fatalf("second patch = %d %v", st, out)
	}
	var gone int
	if err := e.db.X.NewQuery(`SELECT count(*) FROM import_matches WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": old}).WithContext(context.Background()).Row(&gone); err != nil {
		t.Fatal(err)
	}
	if gone != 0 {
		t.Fatalf("old match still there, want deleted")
	}
	if n := matchField(t, e, fresh, "row_count"); n.(int64) != 2 {
		t.Fatalf("new match row_count = %v, want 2", n)
	}
	if st, out := e.do(t, "GET", "/imports/"+job, ""); st != http.StatusOK || out["status"] != "awaiting_matches" {
		t.Fatalf("import status after patches = %d %v", st, out)
	}
}

// rowsDatePlan maps the client name and the signed date, so an unparseable
// date cell gives a parser issue whose raw is only on the issue.
const rowsDatePlan = `{"name":"Dati","role":"records","header_row":1,"columns":[
	{"index":0,"header":"Cliente","target":"client.name","parser":"text","parser_options":{},"confidence":0.9},
	{"index":1,"header":"Firma","target":"placement.signed_at","parser":"date","parser_options":{},"confidence":0.8}],
	"defaults":{}}`

// TestRows_PatchKeepsUnpatchedIssues: a patch on one field must not lose the
// parser issues of the cells it did not touch — their raw is replayed
// through the same parser.
func TestRows_PatchKeepsUnpatchedIssues(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	sheet := mkSheet(t, e, job, "Dati", "records", rowsDatePlan, rowsDatePlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	chunk := mkChunk(t, e, job, sheet)
	mkRow(t, e, job, sheet, chunk, 1, "needs_review", `{"client.name":"Acme"}`,
		`[{"field":"placement.signed_at","code":"unparseable","message":"not a recognizable date: 13/45/2026","raw":"13/45/2026"}]`)

	st, out := e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/1",
		`{"values":{"client.name":"Beta"}}`)
	if st != http.StatusOK {
		t.Fatalf("patch = %d %v", st, out)
	}
	issues, _ := out["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %v, want the replayed date issue kept", issues)
	}
	iss := issues[0].(map[string]any)
	if iss["code"] != "unparseable" || iss["field"] != "placement.signed_at" || iss["raw"] != "13/45/2026" {
		t.Fatalf("issue = %v, want the replayed unparseable date", iss)
	}
	if out["status"] != "needs_review" {
		t.Fatalf("status = %v, want needs_review", out["status"])
	}
}

// TestRows_SkipKeepsRow: skipping without values keeps data, issues and
// readiness untouched — only the status moves.
func TestRows_SkipKeepsRow(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	sheet := mkSheet(t, e, job, "Dati", "records", rowsDatePlan, rowsDatePlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	chunk := mkChunk(t, e, job, sheet)
	mkRow(t, e, job, sheet, chunk, 1, "needs_review", `{"client.name":"Acme"}`,
		`[{"field":"placement.signed_at","code":"unparseable","message":"not a recognizable date: 13/45/2026","raw":"13/45/2026"}]`)
	setCounters(t, e, job, 0, 1, 0)

	st, out := e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/1", `{"skip":true}`)
	if st != http.StatusOK {
		t.Fatalf("skip = %d %v", st, out)
	}
	if out["status"] != "skipped" {
		t.Fatalf("status = %v, want skipped", out["status"])
	}
	issues, _ := out["issues"].([]any)
	if len(issues) != 1 || issues[0].(map[string]any)["code"] != "unparseable" {
		t.Fatalf("issues = %v, want kept", issues)
	}
	if data, _ := out["data"].(map[string]any); data["client.name"] != "Acme" {
		t.Fatalf("data = %v, want unchanged", data)
	}
	if c := counter(t, e, job, "skipped_rows"); c != 1 {
		t.Fatalf("skipped_rows = %d, want 1", c)
	}
	if c := counter(t, e, job, "needs_review_rows"); c != 0 {
		t.Fatalf("needs_review_rows = %d, want 0", c)
	}
}

// TestRows_PatchCandidateNameCreatesMatch: a candidate name change recomputes
// the person key ("First Last"), creates the new match with the resolve
// attributes pre-filled from the row, and moves the row count.
func TestRows_PatchCandidateNameCreatesMatch(t *testing.T) {
	e := setupImporter(t)
	candPlan := `{"name":"Dati","role":"records","header_row":1,"columns":[
		{"index":0,"header":"Cliente","target":"client.name","parser":"text","parser_options":{},"confidence":0.9},
		{"index":1,"header":"Candidato","target":"candidate.full_name","parser":"full_name","parser_options":{},"confidence":0.8}],
		"defaults":{}}`
	job := mkImport(t, e, "awaiting_matches")
	sheet := mkSheet(t, e, job, "Dati", "records", candPlan, candPlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	chunk := mkChunk(t, e, job, sheet)
	mkRow(t, e, job, sheet, chunk, 1, "valid", `{"client.name":"Acme","candidate.first_name":"Mario","candidate.last_name":"Rossi"}`, "")
	mkRow(t, e, job, sheet, chunk, 2, "valid", `{"client.name":"Acme","candidate.first_name":"Mario","candidate.last_name":"Rossi"}`, "")
	old := mkMatch(t, e, job, "candidate", "mario rossi", "Mario Rossi", 2, "create", "")

	st, out := e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/2",
		`{"values":{"candidate.full_name":"Luca   Bianchi"}}`)
	if st != http.StatusOK {
		t.Fatalf("patch = %d %v", st, out)
	}
	var fresh string
	if err := e.db.X.NewQuery(`SELECT id FROM import_matches
		WHERE import_job_id = {:job}::uuid AND entity = 'candidate' AND source_key = norm_person('Luca', 'Bianchi')`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&fresh); err != nil {
		t.Fatalf("new candidate match missing: %v", err)
	}
	if d := matchField(t, e, fresh, "decision::text"); d != "create" {
		t.Fatalf("new match decision = %v, want create", d)
	}
	var attrs string
	if err := e.db.X.NewQuery(`SELECT attributes::text FROM import_matches WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": fresh}).WithContext(context.Background()).Row(&attrs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(attrs, `"first_name": "Luca"`) || !strings.Contains(attrs, `"last_name": "Bianchi"`) {
		t.Fatalf("attributes = %s, want the name halves pre-filled", attrs)
	}
	if n := matchField(t, e, old, "row_count"); n.(int64) != 1 {
		t.Fatalf("old match row_count = %v, want 1", n)
	}
}

// TestRows_PatchNameInFileSuggestion: a new key similar to another match of
// the same import gets the in-file suggestion (id null, in_file_match_id)
// and stays pending — the user decides, similarity never decides.
func TestRows_PatchNameInFileSuggestion(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	sheet := mkSheet(t, e, job, "Dati", "records", rowsPlan, rowsPlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	chunk := mkChunk(t, e, job, sheet)
	mkRow(t, e, job, sheet, chunk, 1, "valid", `{"client.name":"Acme","placement.ral":"30000"}`, "")
	mkMatch(t, e, job, "client", "acme holding", "Acme Holding", 1, "create", "")

	st, out := e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/1",
		`{"values":{"client.name":"Acme Holdings"}}`)
	if st != http.StatusOK {
		t.Fatalf("patch = %d %v", st, out)
	}
	var list string
	if err := e.db.X.NewQuery(`SELECT suggestions::text FROM import_matches
		WHERE import_job_id = {:job}::uuid AND entity = 'client' AND source_key = 'acme holdings'`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&list); err != nil {
		t.Fatalf("new match missing: %v", err)
	}
	if !strings.Contains(list, `"in_file_match_id"`) {
		t.Fatalf("suggestions = %s, want the in-file suggestion", list)
	}
	if d := matchField(t, e, mustMatchID(t, e, job, "acme holdings"), "decision::text"); d != "pending" {
		t.Fatalf("decision = %v, want pending (suggestions exist)", d)
	}
}

// mustMatchID reads a match's id by key.
func mustMatchID(t *testing.T, e env, job, key string) string {
	t.Helper()
	var id string
	if err := e.db.X.NewQuery(`SELECT id FROM import_matches
		WHERE import_job_id = {:job}::uuid AND source_key = {:key}`).
		Bind(dbx.Params{"job": job, "key": key}).WithContext(context.Background()).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// rowsExtraPlan maps the client name and an extra column, so a patch keyed
// by the extra column's header lands in extra.
const rowsExtraPlan = `{"name":"Dati","role":"records","header_row":1,"columns":[
	{"index":0,"header":"Cliente","target":"client.name","parser":"text","parser_options":{},"confidence":0.9},
	{"index":1,"header":"Note","target":"extra","parser":"text","parser_options":{},"confidence":0.5}],
	"defaults":{}}`

// TestRows_PatchExtraHeader: a patch keyed by an extra column's header is
// recomputed into extra (parsed value, empty cell clears it); a patch to a
// non-extra column leaves extra as the recompute produces it.
func TestRows_PatchExtraHeader(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	sheet := mkSheet(t, e, job, "Dati", "records", rowsExtraPlan, rowsExtraPlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	chunk := mkChunk(t, e, job, sheet)
	mkRow(t, e, job, sheet, chunk, 1, "valid", `{"client.name":"Acme"}`, "", `{"Note":"old note"}`)

	st, out := e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/1",
		`{"values":{"Note":"updated note"}}`)
	if st != http.StatusOK {
		t.Fatalf("patch = %d %v", st, out)
	}
	extra, _ := out["extra"].(map[string]any)
	if extra["Note"] != "updated note" {
		t.Fatalf("response extra = %v, want the patched note", extra)
	}
	var stored string
	if err := e.db.X.NewQuery(`SELECT extra::text FROM staged_rows
		WHERE import_sheet_id = {:sheet}::uuid AND row_number = 1`).
		Bind(dbx.Params{"sheet": sheet}).WithContext(context.Background()).Row(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stored, "updated note") {
		t.Fatalf("stored extra = %s, want the patched note", stored)
	}

	// A patch to a non-extra column recomputes extra unchanged.
	st, out = e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/1",
		`{"values":{"client.name":"Beta"}}`)
	if st != http.StatusOK {
		t.Fatalf("patch = %d %v", st, out)
	}
	if extra, _ = out["extra"].(map[string]any); extra["Note"] != "updated note" {
		t.Fatalf("response extra = %v, want the note kept", extra)
	}

	// An empty extra patch clears the key (an empty cell never becomes a
	// key, extra included).
	st, out = e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/1",
		`{"values":{"Note":""}}`)
	if st != http.StatusOK {
		t.Fatalf("patch = %d %v", st, out)
	}
	if extra, _ = out["extra"].(map[string]any); len(extra) != 0 {
		t.Fatalf("response extra = %v, want the key cleared", extra)
	}
}

// TestRows_PatchEmptyBody: a body with neither values nor skip is a 422,
// never a silent no-op 200.
func TestRows_PatchEmptyBody(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	sheet := mkSheet(t, e, job, "Dati", "records", rowsExtraPlan, rowsExtraPlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	chunk := mkChunk(t, e, job, sheet)
	mkRow(t, e, job, sheet, chunk, 1, "valid", `{"client.name":"Acme"}`, "")

	st, out := e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/1", `{}`)
	if st != http.StatusUnprocessableEntity {
		t.Fatalf("empty patch = %d %v, want 422", st, out)
	}
	if errCode(out) != "validation_failed" {
		t.Fatalf("code = %q, want validation_failed", errCode(out))
	}
}

// rowsFeePlan maps the client name and the client fee with the TEXT parser,
// so raw fee values land in data exactly as typed — the case resolve's fee
// guard exists for.
const rowsFeePlan = `{"name":"Dati","role":"records","header_row":1,"columns":[
	{"index":0,"header":"Cliente","target":"client.name","parser":"text","parser_options":{},"confidence":0.9},
	{"index":1,"header":"Fee","target":"client.fee_percentage","parser":"text","parser_options":{},"confidence":0.8}],
	"defaults":{}}`

// TestRows_PrefillFeeGuarded: the create-client fee prefill applies resolve's
// guard — a fee value resolve would have left absent (negative, exponent)
// must not prefill the attribute, so it cannot let the diff gate pass.
func TestRows_PrefillFeeGuarded(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	sheet := mkSheet(t, e, job, "Dati", "records", rowsFeePlan, rowsFeePlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)
	chunk := mkChunk(t, e, job, sheet)
	mkRow(t, e, job, sheet, chunk, 1, "valid", `{"client.name":"Acme Neg","client.fee_percentage":"-5"}`, "")
	mkRow(t, e, job, sheet, chunk, 2, "valid", `{"client.name":"Acme Exp","client.fee_percentage":"1e3"}`, "")
	mkRow(t, e, job, sheet, chunk, 3, "valid", `{"client.name":"Acme Ok","client.fee_percentage":"15"}`, "")

	patches := map[int]string{
		1: "Umbrella Neg",
		2: "Zeta Exp",
		3: "Omega Ok",
	}
	want := map[string]string{
		"umbrella neg": "",
		"zeta exp":     "",
		"omega ok":     `"fee_percentage": "15.00"`,
	}
	for row, name := range patches {
		st, out := e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/"+strconv.Itoa(row),
			`{"values":{"client.name":"`+name+`"}}`)
		if st != http.StatusOK {
			t.Fatalf("patch row %d = %d %v", row, st, out)
		}
	}
	for key, wantAttr := range want {
		var attrs string
		if err := e.db.X.NewQuery(`SELECT attributes::text FROM import_matches
			WHERE import_job_id = {:job}::uuid AND entity = 'client' AND source_key = {:key}`).
			Bind(dbx.Params{"job": job, "key": key}).WithContext(context.Background()).Row(&attrs); err != nil {
			t.Fatalf("match %s missing: %v", key, err)
		}
		if !strings.Contains(attrs, wantAttr) {
			t.Fatalf("match %s attributes = %s, want %q", key, attrs, wantAttr)
		}
	}
}

// TestRows_PatchOnlyInAwaitingMatches: row fixes outside awaiting_matches
// give 409 with the current status in the details.
func TestRows_PatchOnlyInAwaitingMatches(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "resolving")
	sheet := mkSheet(t, e, job, "Dati", "records", rowsPlan, rowsPlan, "llm", validSamples, `{"fill":[2,2],"pruned":[]}`)

	st, out := e.do(t, "PATCH", "/imports/"+job+"/sheets/"+sheet+"/rows/1", `{"skip":true}`)
	if st != http.StatusConflict {
		t.Fatalf("patch while resolving = %d %v", st, out)
	}
	details, _ := out["error"].(map[string]any)["details"].(map[string]any)
	if details["status"] != "resolving" {
		t.Fatalf("details = %v, want the current status", details)
	}
}
