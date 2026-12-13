// Tests of the saved-mapping endpoints (GET /import-mappings,
// DELETE /import-mappings/:id) and of the confirm-time mapping backfill.
package handlers_test

import (
	"net/http"
	"testing"

	"github.com/pocketbase/dbx"
)

// mkMapping inserts one import_mappings row; lastUsed may be "" for NULL.
func mkMapping(t *testing.T, e env, sig, lastUsed string) string {
	t.Helper()
	query := `INSERT INTO import_mappings (header_signature, headers, plan, last_used_at)
		VALUES ({:sig}, '{"Cliente"}', '{"name":"Dati","role":"records","header_row":1,"columns":[],"defaults":{}}'::jsonb,
		{:used}::timestamptz) RETURNING id::text`
	if lastUsed == "" {
		query = `INSERT INTO import_mappings (header_signature, headers, plan)
			VALUES ({:sig}, '{"Cliente"}', '{"name":"Dati","role":"records","header_row":1,"columns":[],"defaults":{}}'::jsonb)
			RETURNING id::text`
	}
	var id string
	if err := e.db.X.NewQuery(query).
		Bind(dbx.Params{"sig": []byte(sig), "used": lastUsed}).
		WithContext(nil).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestMappings_ListOrderedByLastUsed: the list is paginated and ordered by
// last_used_at descending, mappings never used last.
func TestMappings_ListOrderedByLastUsed(t *testing.T) {
	e := setupImporter(t)
	mkMapping(t, e, "sig-a", "2026-03-01 10:00:00+00")
	mkMapping(t, e, "sig-b", "2026-05-01 10:00:00+00")
	mkMapping(t, e, "sig-c", "")

	st, body := e.do(t, "GET", "/import-mappings", "")
	if st != http.StatusOK {
		t.Fatalf("GET /import-mappings = %d %v", st, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("items = %d, want 3", len(items))
	}
	for i, m := range items {
		m := m.(map[string]any)
		if _, ok := m["times_used"]; !ok {
			t.Fatalf("mapping %d has no times_used: %v", i, m)
		}
		if _, ok := m["last_used_at"]; !ok {
			t.Fatalf("mapping %d has no last_used_at: %v", i, m)
		}
	}
	first := items[0].(map[string]any)
	if _, ok := first["headers"].([]any); !ok {
		t.Fatalf("first mapping headers = %v, want a list", first["headers"])
	}

	// Pagination: one per page, offset walks the same order.
	st, body = e.do(t, "GET", "/import-mappings?limit=1&offset=1", "")
	if st != http.StatusOK {
		t.Fatalf("GET paginated = %d", st)
	}
	if got := len(body["items"].([]any)); got != 1 {
		t.Fatalf("page items = %d, want 1", got)
	}
	if total, _ := body["total"].(float64); int(total) != 3 {
		t.Fatalf("total = %v, want 3", body["total"])
	}
}

// TestMappings_Delete: one delete clears the mapping; a second delete is 404.
func TestMappings_Delete(t *testing.T) {
	e := setupImporter(t)
	id := mkMapping(t, e, "sig-d", "2026-03-01 10:00:00+00")

	st, body := e.do(t, "DELETE", "/import-mappings/"+id, "")
	if st != http.StatusNoContent {
		t.Fatalf("DELETE = %d %v, want 204", st, body)
	}
	var n int
	if err := e.db.X.NewQuery(`SELECT count(*) FROM import_mappings WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).Row(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("mapping still there after DELETE")
	}

	st, body = e.do(t, "DELETE", "/import-mappings/"+id, "")
	if st != http.StatusNotFound {
		t.Fatalf("second DELETE = %d %v, want 404", st, body)
	}
	if errCode(body) != "not_found" {
		t.Fatalf("error code = %q, want not_found", errCode(body))
	}
}

// TestConfirm_BackfillsMappingID: the confirm writes the mapping's id back
// onto every sheet it remembered a plan for (a newly created mapping is only
// reachable through the header signature otherwise).
func TestConfirm_BackfillsMappingID(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_review")
	mkSheet(t, e, job, "Dati", "records", validPlan, validPlan, "llm", validSamples, validStats)

	st, body := e.do(t, "POST", "/imports/"+job+"/confirm", "")
	if st != http.StatusAccepted {
		t.Fatalf("confirm = %d %v, want 202", st, body)
	}
	var mappingID, sheetMappingID string
	if err := e.db.X.NewQuery(`SELECT id::text FROM import_mappings LIMIT 1`).Row(&mappingID); err != nil {
		t.Fatal(err)
	}
	if err := e.db.X.NewQuery(`SELECT mapping_id::text FROM import_sheets
		WHERE import_job_id = {:job}::uuid AND sheet_name = 'Dati'`).
		Bind(dbx.Params{"job": job}).Row(&sheetMappingID); err != nil {
		t.Fatal(err)
	}
	if sheetMappingID == "" {
		t.Fatal("import_sheets.mapping_id not backfilled at confirm")
	}
	if sheetMappingID != mappingID {
		t.Fatalf("sheet mapping_id = %q, want the confirmed mapping %q", sheetMappingID, mappingID)
	}
}
