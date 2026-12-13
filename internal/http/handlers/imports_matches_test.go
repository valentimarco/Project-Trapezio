// The review step 2 tests for the match endpoints: merge decisions with
// their one-level re-pointing, the second-link-becomes-merge rule, the rule
// violations (422), the state gate (409), the list endpoint, and POST /diff
// refusing an undecided or incomplete import before it enqueues the job.
package handlers_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

// mkMatch inserts an import_matches row and returns its id.
func mkMatch(t *testing.T, e env, job, entity, key, display string, rowCount int, decision, attributes string) string {
	t.Helper()
	if attributes == "" {
		attributes = "{}"
	}
	if _, err := e.db.X.NewQuery(`INSERT INTO import_matches
		(import_job_id, entity, source_key, source_display, variants, row_count, decision, attributes)
		VALUES ({:job}::uuid, {:entity}::match_entity, {:key}, {:display},
			ARRAY[{:display}]::text[], {:n}, {:dec}::match_decision, {:attrs}::jsonb)`).
		Bind(dbx.Params{
			"job":     job,
			"entity":  entity,
			"key":     key,
			"display": display,
			"n":       rowCount,
			"dec":     decision,
			"attrs":   attributes,
		}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := e.db.X.NewQuery(`SELECT id FROM import_matches
		WHERE import_job_id = {:job}::uuid AND entity = {:entity}::match_entity AND source_key = {:key}`).
		Bind(dbx.Params{"job": job, "entity": entity, "key": key}).
		WithContext(context.Background()).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// matchField reads one column of an import_matches row as any.
func matchField(t *testing.T, e env, matchID, field string) any {
	t.Helper()
	var got any
	if err := e.db.X.NewQuery(`SELECT ` + field + ` FROM import_matches WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": matchID}).WithContext(context.Background()).Row(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

// mkClient inserts a business client and returns its id.
func mkClient(t *testing.T, e env, name string) string {
	t.Helper()
	if _, err := e.db.X.NewQuery(`INSERT INTO clients (id, name, fee_percentage)
		VALUES ({:id}::uuid, {:name}, 15)`).
		Bind(dbx.Params{"id": uuid.NewString(), "name": name}).
		WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := e.db.X.NewQuery(`SELECT id FROM clients WHERE name = {:name}`).
		Bind(dbx.Params{"name": name}).WithContext(context.Background()).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// mkCandidate inserts a business candidate and returns its id.
func mkCandidate(t *testing.T, e env, first, last string) string {
	t.Helper()
	if _, err := e.db.X.NewQuery(`INSERT INTO candidates (id, first_name, last_name)
		VALUES ({:id}::uuid, {:first}, {:last})`).
		Bind(dbx.Params{"id": uuid.NewString(), "first": first, "last": last}).
		WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := e.db.X.NewQuery(`SELECT id FROM candidates WHERE first_name = {:first} AND last_name = {:last}`).
		Bind(dbx.Params{"first": first, "last": last}).WithContext(context.Background()).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestMatches_MergeOneLevel: merging A into B then B into C re-points A to C
// (merges stay one level deep), and merging into a match whose decision is
// already merge gives 422.
func TestMatches_MergeOneLevel(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	a := mkMatch(t, e, job, "client", "acme", "Acme", 1, "create", "")
	b := mkMatch(t, e, job, "client", "beta", "Beta", 1, "create", "")
	c := mkMatch(t, e, job, "client", "gamma", "Gamma", 1, "create", "")

	st, out := e.do(t, "PUT", "/imports/"+job+"/matches",
		`{"decisions":[{"match_id":"`+a+`","decision":"merge","merged_into":"`+b+`"}]}`)
	if st != http.StatusOK {
		t.Fatalf("merge A into B = %d %v", st, out)
	}
	if d := matchField(t, e, a, "decision::text"); d != "merge" {
		t.Fatalf("A decision = %v, want merge", d)
	}
	if mi := matchField(t, e, a, "merged_into"); mi != b {
		t.Fatalf("A merged_into = %v, want B", mi)
	}
	if mi := matchField(t, e, a, "matched_id"); mi != nil {
		t.Fatalf("A matched_id = %v, want NULL", mi)
	}

	// B becomes a merge into C: A, which was merged into B, is re-pointed
	// to C in the same transaction.
	st, out = e.do(t, "PUT", "/imports/"+job+"/matches",
		`{"decisions":[{"match_id":"`+b+`","decision":"merge","merged_into":"`+c+`"}]}`)
	if st != http.StatusOK {
		t.Fatalf("merge B into C = %d %v", st, out)
	}
	if mi := matchField(t, e, b, "merged_into"); mi != c {
		t.Fatalf("B merged_into = %v, want C", mi)
	}
	if mi := matchField(t, e, a, "merged_into"); mi != c {
		t.Fatalf("A merged_into = %v, want C after the re-point", mi)
	}

	// Merging into a match whose decision is already merge: 422, nothing
	// moves.
	st, out = e.do(t, "PUT", "/imports/"+job+"/matches",
		`{"decisions":[{"match_id":"`+b+`","decision":"merge","merged_into":"`+a+`"}]}`)
	if st != http.StatusUnprocessableEntity {
		t.Fatalf("merge into a merge = %d %v", st, out)
	}
	if mi := matchField(t, e, b, "merged_into"); mi != c {
		t.Fatalf("B merged_into = %v, want unchanged C", mi)
	}
	if st, out := e.do(t, "GET", "/imports/"+job, ""); st != http.StatusOK || out["status"] != "awaiting_matches" {
		t.Fatalf("import status after merges = %d %v", st, out)
	}
}

// TestMatches_SecondLinkBecomesMerge: two matches of one import linked to
// the same client — the second is stored as a merge into the first, so every
// existing entity is reached through exactly one match.
func TestMatches_SecondLinkBecomesMerge(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	client := mkClient(t, e, "Acme")
	m1 := mkMatch(t, e, job, "client", "acme", "Acme", 2, "pending", "")
	m2 := mkMatch(t, e, job, "client", "acme spa", "Acme SpA", 1, "pending", "")
	m3 := mkMatch(t, e, job, "client", "acme due", "Acme Due", 1, "pending", "")

	body := `{"decisions":[
		{"match_id":"` + m1 + `","decision":"link","matched_id":"` + client + `"},
		{"match_id":"` + m2 + `","decision":"link","matched_id":"` + client + `"}]}`
	st, out := e.do(t, "PUT", "/imports/"+job+"/matches", body)
	if st != http.StatusOK {
		t.Fatalf("bulk link = %d %v", st, out)
	}
	if d := matchField(t, e, m1, "decision::text"); d != "link" {
		t.Fatalf("M1 decision = %v, want link", d)
	}
	if mid := matchField(t, e, m1, "matched_id"); mid != client {
		t.Fatalf("M1 matched_id = %v, want the client", mid)
	}
	if da := matchField(t, e, m1, "decided_at"); da == nil {
		t.Fatalf("M1 decided_at = nil, want set")
	}
	// The second link became a merge into the first.
	if d := matchField(t, e, m2, "decision::text"); d != "merge" {
		t.Fatalf("M2 decision = %v, want merge", d)
	}
	if mi := matchField(t, e, m2, "merged_into"); mi != m1 {
		t.Fatalf("M2 merged_into = %v, want M1", mi)
	}
	if mid := matchField(t, e, m2, "matched_id"); mid != nil {
		t.Fatalf("M2 matched_id = %v, want NULL", mid)
	}

	// A later request linking a third match to the same client converts
	// too — into the match that already links it.
	st, out = e.do(t, "PUT", "/imports/"+job+"/matches",
		`{"decisions":[{"match_id":"`+m3+`","decision":"link","matched_id":"`+client+`"}]}`)
	if st != http.StatusOK {
		t.Fatalf("third link = %d %v", st, out)
	}
	if d := matchField(t, e, m3, "decision::text"); d != "merge" {
		t.Fatalf("M3 decision = %v, want merge", d)
	}
	if mi := matchField(t, e, m3, "merged_into"); mi != m1 {
		t.Fatalf("M3 merged_into = %v, want M1", mi)
	}
}

// TestMatches_PutValidation: the rule violations give 422 and change
// nothing; an unknown match id gives 404.
func TestMatches_PutValidation(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	client := mkClient(t, e, "Acme")
	candidate := mkCandidate(t, e, "Mario", "Rossi")
	m := mkMatch(t, e, job, "client", "acme", "Acme", 1, "create", "")
	cand := mkMatch(t, e, job, "candidate", "mario rossi", "Mario Rossi", 1, "pending", "")

	cases := []struct {
		name string
		body string
	}{
		{"link without matched_id", `{"decisions":[{"match_id":"` + m + `","decision":"link"}]}`},
		{"create with matched_id", `{"decisions":[{"match_id":"` + m + `","decision":"create","matched_id":"` + client + `"}]}`},
		{"merge without merged_into", `{"decisions":[{"match_id":"` + m + `","decision":"merge"}]}`},
		{"link to the wrong entity", `{"decisions":[{"match_id":"` + m + `","decision":"link","matched_id":"` + candidate + `"}]}`},
		{"merge across entities", `{"decisions":[{"match_id":"` + m + `","decision":"merge","merged_into":"` + cand + `"}]}`},
		{"link to an unknown entity", `{"decisions":[{"match_id":"` + m + `","decision":"link","matched_id":"` + uuid.NewString() + `"}]}`},
		{"unknown decision", `{"decisions":[{"match_id":"` + m + `","decision":"pending"}]}`},
	}
	for _, tc := range cases {
		st, out := e.do(t, "PUT", "/imports/"+job+"/matches", tc.body)
		if st != http.StatusUnprocessableEntity {
			t.Fatalf("%s: = %d %v, want 422", tc.name, st, out)
		}
		if errCode(out) != "validation_failed" {
			t.Fatalf("%s: code = %q, want validation_failed", tc.name, errCode(out))
		}
	}
	if d := matchField(t, e, m, "decision::text"); d != "create" {
		t.Fatalf("match decision after refused PUT = %v, want create", d)
	}

	// An unknown match id is a 404.
	st, _ := e.do(t, "PUT", "/imports/"+job+"/matches",
		`{"decisions":[{"match_id":"`+uuid.NewString()+`","decision":"create"}]}`)
	if st != http.StatusNotFound {
		t.Fatalf("unknown match = %d, want 404", st)
	}
}

// TestMatches_PutOnlyInAwaitingMatches: decisions outside awaiting_matches
// give 409 with the current status in the details.
func TestMatches_PutOnlyInAwaitingMatches(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "diffing")
	m := mkMatch(t, e, job, "client", "acme", "Acme", 1, "create", "")

	st, out := e.do(t, "PUT", "/imports/"+job+"/matches",
		`{"decisions":[{"match_id":"`+m+`","decision":"create"}]}`)
	if st != http.StatusConflict {
		t.Fatalf("PUT matches while diffing = %d %v", st, out)
	}
	details, _ := out["error"].(map[string]any)["details"].(map[string]any)
	if details["status"] != "diffing" {
		t.Fatalf("details = %v, want the current status", details)
	}
}

// TestMatches_Get: the list is paginated, ordered by entity and
// source_display, filterable by entity and decision; an unknown import is a
// 404.
func TestMatches_Get(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	mkMatch(t, e, job, "candidate", "mario rossi", "Mario Rossi", 1, "pending", "")
	acme := mkMatch(t, e, job, "client", "acme", "Acme", 2, "create", "")
	beta := mkMatch(t, e, job, "client", "beta", "Beta", 1, "pending", "")

	st, out := e.do(t, "GET", "/imports/"+job+"/matches", "")
	if st != http.StatusOK {
		t.Fatalf("list = %d %v", st, out)
	}
	items, _ := out["items"].([]any)
	if out["total"].(float64) != 3 || len(items) != 3 {
		t.Fatalf("items = %d total %v, want 3", len(items), out["total"])
	}
	first := items[0].(map[string]any)
	// Ordered by entity, then source_display: the candidate first.
	if first["entity"] != "candidate" || first["source_display"] != "Mario Rossi" {
		t.Fatalf("first item = %v, want the candidate", first)
	}
	if first["suggestions"] == nil {
		t.Fatalf("item %v misses suggestions", first)
	}

	st, out = e.do(t, "GET", "/imports/"+job+"/matches?entity=client&decision=pending", "")
	items, _ = out["items"].([]any)
	if out["total"].(float64) != 1 || len(items) != 1 || items[0].(map[string]any)["id"] != beta {
		t.Fatalf("client+pending filter = %v, want only Beta", out["items"])
	}

	st, out = e.do(t, "GET", "/imports/"+job+"/matches?decision=create", "")
	items, _ = out["items"].([]any)
	if out["total"].(float64) != 1 || items[0].(map[string]any)["id"] != acme {
		t.Fatalf("create filter = %v, want only Acme", out["items"])
	}

	st, _ = e.do(t, "GET", "/imports/"+job+"/matches?entity=placement", "")
	if st != http.StatusBadRequest {
		t.Fatalf("bogus entity = %d, want 400", st)
	}
	st, _ = e.do(t, "GET", "/imports/"+uuid.NewString()+"/matches", "")
	if st != http.StatusNotFound {
		t.Fatalf("unknown import = %d, want 404", st)
	}
}

// TestDiff_RefusesMissingFee: a create client without fee_percentage gives
// 422 naming the attribute; once set the diff starts, moves the import to
// diffing and enqueues exactly one DiffArgs{Scope:"all"} job.
func TestDiff_RefusesMissingFee(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_matches")
	m := mkMatch(t, e, job, "client", "acme", "Acme", 3, "create", "")

	st, out := e.do(t, "POST", "/imports/"+job+"/diff", "")
	if st != http.StatusUnprocessableEntity {
		t.Fatalf("diff with missing fee = %d %v", st, out)
	}
	if errCode(out) != "validation_failed" {
		t.Fatalf("code = %q, want validation_failed", errCode(out))
	}
	list, _ := out["error"].(map[string]any)["details"].([]any)
	found := false
	for _, it := range list {
		if s, _ := it.(string); strings.Contains(s, "fee_percentage") {
			found = true
		}
	}
	if !found {
		t.Fatalf("details %v do not name fee_percentage", list)
	}
	if st, out := e.do(t, "GET", "/imports/"+job, ""); st != http.StatusOK || out["status"] != "awaiting_matches" {
		t.Fatalf("import status after refused diff = %d %v", st, out)
	}

	// Set the fee with a re-decision (no matched_id: plain create) and the
	// diff goes through.
	st, out = e.do(t, "PUT", "/imports/"+job+"/matches",
		`{"decisions":[{"match_id":"`+m+`","decision":"create","attributes":{"fee_percentage":"15"}}]}`)
	if st != http.StatusOK {
		t.Fatalf("re-decide create with fee = %d %v", st, out)
	}
	var attrs string
	if err := e.db.X.NewQuery(`SELECT attributes::text FROM import_matches WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": m}).WithContext(context.Background()).Row(&attrs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(attrs, "fee_percentage") {
		t.Fatalf("attributes = %s, want the merged fee", attrs)
	}

	st, out = e.do(t, "POST", "/imports/"+job+"/diff", "")
	if st != http.StatusAccepted {
		t.Fatalf("diff = %d %v", st, out)
	}
	if out["status"] != "diffing" {
		t.Fatalf("body = %v, want status diffing", out)
	}
	var one int
	if err := e.db.X.NewQuery(`SELECT count(*) FROM river_job WHERE kind = 'diff'
		AND args->>'import_job_id' = {:id} AND args->>'scope' = 'all'`).
		Bind(dbx.Params{"id": job}).WithContext(context.Background()).Row(&one); err != nil {
		t.Fatal(err)
	}
	if one != 1 {
		t.Fatalf("diff jobs = %d, want 1", one)
	}

	// And a second diff is a 409: the import has moved on.
	st, out = e.do(t, "POST", "/imports/"+job+"/diff", "")
	if st != http.StatusConflict {
		t.Fatalf("second diff = %d %v, want 409", st, out)
	}
}
