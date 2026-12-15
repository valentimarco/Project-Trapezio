// The review step 3 tests for the conflict endpoints: the account-manager
// pick that re-points both columns on the record, the re-check that clears a
// blocked record when the user keeps the database value, reopen-matches
// refused once the commit has written anything, the commit's state gate, the
// list endpoint with its summary, and the PUT validation.
package handlers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

// mkAM inserts a business account manager and returns its id.
func mkAM(t *testing.T, e env, name, email string) string {
	t.Helper()
	var id string
	if err := e.db.X.NewQuery(`INSERT INTO account_managers (name, email)
		VALUES ({:name}, {:email}) RETURNING id`).
		Bind(dbx.Params{"name": name, "email": email}).
		WithContext(context.Background()).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// setMatched stores matched_id on an import_matches row.
func setMatched(t *testing.T, e env, matchID, matchedID string) {
	t.Helper()
	if _, err := e.db.X.NewQuery(`UPDATE import_matches SET matched_id = {:mid}::uuid
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"mid": matchedID, "id": matchID}).
		WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
}

// mkLinkMatch inserts a link match with its matched_id set.
func mkLinkMatch(t *testing.T, e env, job, entity, key, display, matched string) string {
	t.Helper()
	id := mkMatch(t, e, job, entity, key, display, 1, "link", "")
	setMatched(t, e, id, matched)
	return id
}

// mkPlacement inserts a business placement and returns its id.
func mkPlacement(t *testing.T, e env, clientID, candID, amID, signed, start, end, ral, fee string) string {
	t.Helper()
	var id string
	if err := e.db.X.NewQuery(`INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, end_date, ral, fee_percentage)
		VALUES ({:c}::uuid, {:k}::uuid, {:a}::uuid, {:signed}::date, {:start}::date, {:end}::date,
			{:ral}::numeric, {:fee}::numeric) RETURNING id`).
		Bind(dbx.Params{"c": clientID, "k": candID, "a": amID,
			"signed": signed, "start": start, "end": end, "ral": ral, "fee": fee}).
		WithContext(context.Background()).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// mkRecord inserts an import_records row; empty strings mean NULL (source_rows
// is a fixed flat pair pair, enough for the tests).
func mkRecord(t *testing.T, e env, job string, seq int64, kind, cm, km, am, clientID, candID, amID, data, targetID, expected, blocked string) {
	t.Helper()
	if _, err := e.db.X.NewQuery(`INSERT INTO import_records
		(import_job_id, seq, kind, client_match_id, candidate_match_id, account_manager_match_id,
		 client_id, candidate_id, account_manager_id, data, source_rows, target_id, expected, blocked_reason)
		VALUES ({:job}::uuid, {:seq}, {:kind}::record_kind,
			NULLIF({:cm}, '')::uuid, NULLIF({:km}, '')::uuid, NULLIF({:am}, '')::uuid,
			NULLIF({:client}, '')::uuid, NULLIF({:cand}, '')::uuid, NULLIF({:amid}, '')::uuid,
			{:data}::jsonb, '{1,5}'::int[],
			NULLIF({:target}, '')::uuid, NULLIF({:expected}, '')::jsonb, NULLIF({:blocked}, ''))`).
		Bind(dbx.Params{
			"job": job, "seq": seq, "kind": kind, "cm": cm, "km": km, "am": am,
			"client": clientID, "cand": candID, "amid": amID,
			"data": data, "target": targetID, "expected": expected, "blocked": blocked,
		}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
}

// mkConflict inserts an import_conflicts row; seq < 0 means NULL record_seq and
// empty strings mean NULL (source_rows is a fixed pair pair).
func mkConflict(t *testing.T, e env, job, kind, entity, field string, seq int64, matchID, dbValue, fileValue, options, chosen, decision string) string {
	t.Helper()
	if _, err := e.db.X.NewQuery(`INSERT INTO import_conflicts
		(import_job_id, kind, entity, record_seq, import_match_id, field, db_value, file_value,
		 options, chosen_value, source_rows, decision)
		VALUES ({:job}::uuid, {:kind}::conflict_kind, {:entity}::conflict_entity,
			CASE WHEN {:seq}::bigint < 0 THEN NULL ELSE {:seq}::bigint END,
			NULLIF({:match}, '')::uuid, {:field},
			NULLIF({:dbv}, ''), NULLIF({:filev}, ''),
			NULLIF({:options}, '')::jsonb, NULLIF({:chosen}, ''), '{1,5}'::int[],
			NULLIF({:decision}, '')::conflict_decision)`).
		Bind(dbx.Params{
			"job": job, "kind": kind, "entity": entity, "seq": seq, "match": matchID,
			"field": field, "dbv": dbValue, "filev": fileValue,
			"options": options, "chosen": chosen, "decision": decision,
		}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := e.db.X.NewQuery(`SELECT id FROM import_conflicts
		WHERE import_job_id = {:job}::uuid AND field = {:field}
		ORDER BY created_at DESC LIMIT 1`).
		Bind(dbx.Params{"job": job, "field": field}).
		WithContext(context.Background()).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// recordCol reads one column of an import_records row as any.
func recordCol(t *testing.T, e env, job string, seq int64, field string) any {
	t.Helper()
	var got any
	if err := e.db.X.NewQuery(`SELECT ` + field + ` FROM import_records
		WHERE import_job_id = {:job}::uuid AND seq = {:seq}`).
		Bind(dbx.Params{"job": job, "seq": seq}).WithContext(context.Background()).Row(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

// conflictCol reads one column of an import_conflicts row as any.
func conflictCol(t *testing.T, e env, conflictID, field string) any {
	t.Helper()
	var got any
	if err := e.db.X.NewQuery(`SELECT ` + field + ` FROM import_conflicts WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": conflictID}).WithContext(context.Background()).Row(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

// countTable counts an import's rows in one table.
func countTable(t *testing.T, e env, table, job string) int {
	t.Helper()
	var n int
	if err := e.db.X.NewQuery(`SELECT count(*) FROM ` + table + ` WHERE import_job_id = {:job}::uuid`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestConflicts_AMPickUpdatesIDs: picking the other account manager from the
// within_file conflict updates both account_manager_match_id (to the chosen
// match) and account_manager_id (to its matched_id) on the record, and the
// recomputed db_vs_file account_manager conflict now pits the database's
// account manager against the newly chosen one.
func TestConflicts_AMPickUpdatesIDs(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	client := mkClient(t, e, "Acme")
	cand := mkCandidate(t, e, "Mario", "Rossi")
	am1 := mkAM(t, e, "Silvia", "silvia@x.it")
	am2 := mkAM(t, e, "Luca", "luca@x.it")
	cm := mkLinkMatch(t, e, job, "client", "acme", "Acme", client)
	km := mkLinkMatch(t, e, job, "candidate", "mario rossi", "Mario Rossi", cand)
	amA := mkLinkMatch(t, e, job, "account_manager", "silvia", "Silvia", am1)
	amB := mkLinkMatch(t, e, job, "account_manager", "luca", "Luca", am2)
	pl := mkPlacement(t, e, client, cand, am1, "2026-01-01", "2026-01-10", "2026-05-01", "30000", "15")
	mkRecord(t, e, job, 1, "placement", cm, km, amA, client, cand, am1,
		`{"placement.signed_at":"2026-01-01","placement.fee_percentage":"15"}`, pl,
		`{"placement.signed_at":"2026-01-01","placement.start_date":"2026-01-10","placement.end_date":"2026-05-01","placement.ral":"30000","placement.fee_percentage":"15","account_manager":"`+am1+`"}`, "")
	wf := mkConflict(t, e, job, "within_file", "placement", "account_manager", 1, "", "", "",
		`[{"value":"`+amA+`","rows":[1,5]},{"value":"`+amB+`","rows":[2,7]}]`, amA, "")

	st, out := e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wf+`","chosen_value":"`+amB+`"}]}`)
	if st != http.StatusOK {
		t.Fatalf("AM pick = %d %v", st, out)
	}
	if m := recordCol(t, e, job, 1, "account_manager_match_id"); m != amB {
		t.Fatalf("account_manager_match_id = %v, want %s", m, amB)
	}
	if a := recordCol(t, e, job, 1, "account_manager_id"); a != am2 {
		t.Fatalf("account_manager_id = %v, want %s", a, am2)
	}
	if cv := conflictCol(t, e, wf, "chosen_value"); cv != amB {
		t.Fatalf("chosen_value = %v, want %s", cv, amB)
	}

	// The pick re-pointed the record away from the database's account
	// manager: the db_vs_file conflict for the reference is recomputed
	// against the expected snapshot.
	if n := countTable(t, e, "import_conflicts", job); n != 2 {
		t.Fatalf("conflicts after pick = %d, want 2 (within_file + recomputed db_vs_file)", n)
	}
	var dvs struct {
		Kind      string `db:"kind"`
		Field     string `db:"field"`
		DbValue   string `db:"db_value"`
		FileValue string `db:"file_value"`
		Decision  string `db:"decision"`
	}
	if err := e.db.X.NewQuery(`SELECT kind::text AS kind, field, db_value, file_value, decision::text AS decision
		FROM import_conflicts WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file'`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).One(&dvs); err != nil {
		t.Fatalf("recomputed db_vs_file conflict: %v", err)
	}
	if dvs.Field != "account_manager" || dvs.DbValue != am1 || dvs.FileValue != amB || dvs.Decision != "take_file" {
		t.Fatalf("recomputed conflict = %+v, want db %s vs file %s take_file", dvs, am1, amB)
	}

	// Picking a value outside the options is a 422.
	st, _ = e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wf+`","chosen_value":"`+amA+`"}]}`)
	if st != http.StatusOK {
		t.Fatalf("pick back to the pre-selection = %d", st)
	}
	if a := recordCol(t, e, job, 1, "account_manager_id"); a != am1 {
		t.Fatalf("account_manager_id after pick back = %v, want %s", a, am1)
	}
}

// TestConflicts_PickRechecksBlocked: choosing keep_db on the start_date
// db_vs_file conflict takes the database's start date, which no longer
// overruns the database's end date, so the record's blocked_reason clears.
func TestConflicts_PickRechecksBlocked(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	client := mkClient(t, e, "Acme")
	cm := mkLinkMatch(t, e, job, "client", "acme", "Acme", client)
	km := mkMatch(t, e, job, "candidate", "mario rossi", "Mario Rossi", 1, "create", "")
	am := mkMatch(t, e, job, "account_manager", "silvia", "Silvia", 1, "create", "")
	mkRecord(t, e, job, 1, "placement", cm, km, am, client, "", "",
		`{"placement.signed_at":"2026-01-01","placement.start_date":"2026-06-01","placement.fee_percentage":"15"}`, "",
		`{"placement.signed_at":"2026-01-01","placement.start_date":"2026-01-10","placement.end_date":"2026-05-01"}`,
		"end_before_start: start 2026-06-01 > end 2026-05-01 (file)")
	dvs := mkConflict(t, e, job, "db_vs_file", "placement", "placement.start_date", 1, "",
		"2026-01-10", "2026-06-01", "", "", "take_file")

	st, out := e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+dvs+`","decision":"keep_db"}]}`)
	if st != http.StatusOK {
		t.Fatalf("keep_db = %d %v", st, out)
	}
	if d := conflictCol(t, e, dvs, "decision::text"); d != "keep_db" {
		t.Fatalf("decision = %v, want keep_db", d)
	}
	if da := conflictCol(t, e, dvs, "decided_at"); da == nil {
		t.Fatalf("decided_at = nil, want set")
	}
	if b := recordCol(t, e, job, 1, "blocked_reason"); b != nil {
		t.Fatalf("blocked_reason = %v, want cleared", b)
	}

	// Back to take_file: the file's start date overruns the database's end
	// date again and the record is blocked once more.
	st, _ = e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+dvs+`","decision":"take_file"}]}`)
	if st != http.StatusOK {
		t.Fatalf("take_file = %d", st)
	}
	if b := recordCol(t, e, job, 1, "blocked_reason"); b == nil ||
		!strings.Contains(b.(string), "end_before_start") {
		t.Fatalf("blocked_reason = %v, want end_before_start again", b)
	}
}

// TestConflicts_MatchPickRecomputesConflict: a within_file pick on a match's
// attribute updates import_matches.attributes, and the match-owned db_vs_file
// conflict is recomputed against the match's expected snapshot — refreshed
// while it differs, deleted once the pick matches the database.
func TestConflicts_MatchPickRecomputesConflict(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	cand := mkCandidate(t, e, "Mario", "Rossi")
	if _, err := e.db.X.NewQuery(`UPDATE candidates SET birth_date = '1990-01-01' WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": cand}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	km := mkLinkMatch(t, e, job, "candidate", "mario rossi", "Mario Rossi", cand)
	if _, err := e.db.X.NewQuery(`UPDATE import_matches
		SET attributes = '{"birth_date": "1989-06-15"}'::jsonb,
			expected = '{"candidate.birth_date": "1990-01-01"}'::jsonb
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": km}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	wf := mkConflict(t, e, job, "within_file", "candidate", "candidate.birth_date", -1, km, "", "",
		`[{"value":"1989-06-15","rows":[1,5]},{"value":"1990-01-01","rows":[2,7]},{"value":"1990-05-20","rows":[3,9]}]`, "1989-06-15", "")
	dvs := mkConflict(t, e, job, "db_vs_file", "candidate", "candidate.birth_date", -1, km,
		"1990-01-01", "1989-06-15", "", "", "keep_db")

	// The other value still differs from the database: the db_vs_file
	// conflict is refreshed, and its values changed so the user's keep_db
	// goes back to the take_file pre-selection.
	st, out := e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wf+`","chosen_value":"1990-05-20"}]}`)
	if st != http.StatusOK {
		t.Fatalf("pick = %d %v", st, out)
	}
	var attrs string
	if err := e.db.X.NewQuery(`SELECT attributes->>'birth_date' FROM import_matches WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": km}).WithContext(context.Background()).Row(&attrs); err != nil {
		t.Fatal(err)
	}
	if attrs != "1990-05-20" {
		t.Fatalf("attributes.birth_date = %q, want 1990-05-20", attrs)
	}
	if cv := conflictCol(t, e, wf, "chosen_value"); cv != "1990-05-20" {
		t.Fatalf("chosen_value = %v, want 1990-05-20", cv)
	}
	if fv := conflictCol(t, e, dvs, "file_value"); fv != "1990-05-20" {
		t.Fatalf("db_vs_file file_value = %v, want 1990-05-20", fv)
	}
	if d := conflictCol(t, e, dvs, "decision::text"); d != "take_file" {
		t.Fatalf("db_vs_file decision = %v, want reset take_file", d)
	}

	// Picking the database's own value clears the db_vs_file conflict.
	st, _ = e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wf+`","chosen_value":"1990-01-01"}]}`)
	if st != http.StatusOK {
		t.Fatalf("pick the db value = %d", st)
	}
	if n := countTable(t, e, "import_conflicts", job); n != 1 {
		t.Fatalf("conflicts after picking the db value = %d, want 1 (only within_file)", n)
	}

	// A field with no conflict yet: the pick creates a brand-new db_vs_file
	// row, owned by this import (the upsert's insert branch).
	wfn := mkConflict(t, e, job, "within_file", "candidate", "candidate.nationality", -1, km, "", "",
		`[{"value":"IT","rows":[1,5]},{"value":"ES","rows":[2,7]}]`, "IT", "")
	if _, err := e.db.X.NewQuery(`UPDATE import_matches
		SET attributes = attributes || '{"nationality": "IT"}'::jsonb,
			expected = expected || '{"candidate.nationality": "FR"}'::jsonb
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": km}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	st, out = e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wfn+`","chosen_value":"ES"}]}`)
	if st != http.StatusOK {
		t.Fatalf("nationality pick = %d %v", st, out)
	}
	var fresh struct {
		ImportJobID string `db:"import_job_id"`
		Entity      string `db:"entity"`
		DbValue     string `db:"db_value"`
		FileValue   string `db:"file_value"`
	}
	if err := e.db.X.NewQuery(`SELECT import_job_id::text, entity::text AS entity, db_value, file_value
		FROM import_conflicts
		WHERE import_match_id = {:id}::uuid AND kind = 'db_vs_file' AND field = 'candidate.nationality'`).
		Bind(dbx.Params{"id": km}).WithContext(context.Background()).One(&fresh); err != nil {
		t.Fatalf("newly created db_vs_file conflict: %v", err)
	}
	if fresh.ImportJobID != job || fresh.Entity != "candidate" ||
		fresh.DbValue != "FR" || fresh.FileValue != "ES" {
		t.Fatalf("new conflict = %+v, want import %s candidate db FR vs file ES", fresh, job)
	}
}

// TestConflicts_MatchPickCourtesyEmails: a within_file pick on
// courtesy_emails carries a JSON array into attributes, and the match-owned
// db_vs_file conflict is compared structurally — picking the database's own
// array deletes it.
func TestConflicts_MatchPickCourtesyEmails(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	client := mkClient(t, e, "Acme")
	cm := mkLinkMatch(t, e, job, "client", "acme", "Acme", client)
	if _, err := e.db.X.NewQuery(`UPDATE clients
		SET billing_config = '{"courtesy_emails": ["billing@acme.it"]}'::jsonb WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": client}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.X.NewQuery(`UPDATE import_matches
		SET attributes = '{"courtesy_emails": ["office@acme.it"]}'::jsonb,
			expected = '{"client.courtesy_emails": ["billing@acme.it"]}'::jsonb
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": cm}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	wf := mkConflict(t, e, job, "within_file", "client", "client.courtesy_emails", -1, cm, "", "",
		`[{"value":"[\"office@acme.it\"]","rows":[1,5]},{"value":"[\"billing@acme.it\"]","rows":[2,7]}]`,
		"[\"office@acme.it\"]", "")
	dvs := mkConflict(t, e, job, "db_vs_file", "client", "client.courtesy_emails", -1, cm,
		"[\"billing@acme.it\"]", "[\"office@acme.it\"]", "", "", "take_file")

	st, out := e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wf+`","chosen_value":"[\"billing@acme.it\"]"}]}`)
	if st != http.StatusOK {
		t.Fatalf("courtesy pick = %d %v", st, out)
	}
	var attrs string
	if err := e.db.X.NewQuery(`SELECT attributes->'courtesy_emails' FROM import_matches WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": cm}).WithContext(context.Background()).Row(&attrs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(attrs, "billing@acme.it") {
		t.Fatalf("attributes.courtesy_emails = %q, want the picked array", attrs)
	}
	// The pick now matches the database structurally: the db_vs_file
	// conflict is gone.
	if n := countTable(t, e, "import_conflicts", job); n != 1 {
		t.Fatalf("conflicts after the pick = %d, want 1 (only within_file)", n)
	}
	_ = dvs
}

// TestConflicts_NoClientFeeConflict: a within_file pick on a linked client's
// fee percentage updates the attribute, but never creates a
// client.fee_percentage db_vs_file conflict — the field is never changed by
// an import (the diff's step 5 exclusion).
func TestConflicts_NoClientFeeConflict(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	client := mkClient(t, e, "Acme") // fee_percentage 15 in the database
	cm := mkLinkMatch(t, e, job, "client", "acme", "Acme", client)
	if _, err := e.db.X.NewQuery(`UPDATE import_matches
		SET attributes = '{"fee_percentage": "18"}'::jsonb,
			expected = '{"client.fee_percentage": "15"}'::jsonb
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": cm}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	wf := mkConflict(t, e, job, "within_file", "client", "client.fee_percentage", -1, cm, "", "",
		`[{"value":"18","rows":[1,5]},{"value":"20","rows":[2,7]}]`, "18", "")

	// The picked fee (20) differs from the snapshot's 15: the attribute is
	// written, yet no client.fee_percentage db_vs_file row appears.
	st, out := e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wf+`","chosen_value":"20"}]}`)
	if st != http.StatusOK {
		t.Fatalf("fee pick = %d %v", st, out)
	}
	var fee string
	if err := e.db.X.NewQuery(`SELECT attributes->>'fee_percentage' FROM import_matches WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": cm}).WithContext(context.Background()).Row(&fee); err != nil {
		t.Fatal(err)
	}
	if fee != "20" {
		t.Fatalf("attributes.fee_percentage = %q, want 20", fee)
	}
	var n int
	if err := e.db.X.NewQuery(`SELECT count(*) FROM import_conflicts
		WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file'`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("db_vs_file conflicts = %d, want 0 (client.fee_percentage is never conflicted)", n)
	}
	if total := countTable(t, e, "import_conflicts", job); total != 1 {
		t.Fatalf("conflicts = %d, want 1 (only the within_file)", total)
	}
}

// TestConflicts_RecordPickRecomputes: a plain record-owned within_file pick
// updates the record's data field, and its db_vs_file conflict is recomputed
// against the expected snapshot — created while the pick differs from it,
// deleted once the pick equals it.
func TestConflicts_RecordPickRecomputes(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	client := mkClient(t, e, "Acme")
	cm := mkLinkMatch(t, e, job, "client", "acme", "Acme", client)
	km := mkMatch(t, e, job, "candidate", "mario rossi", "Mario Rossi", 1, "create", "")
	am := mkMatch(t, e, job, "account_manager", "silvia", "Silvia", 1, "create", "")
	mkRecord(t, e, job, 1, "placement", cm, km, am, client, "", "",
		`{"placement.signed_at":"2026-01-01","placement.start_date":"2026-06-01","placement.fee_percentage":"15"}`, "",
		`{"placement.signed_at":"2026-01-01","placement.start_date":"2026-01-10","placement.end_date":"2026-05-01"}`, "")
	wf := mkConflict(t, e, job, "within_file", "placement", "placement.start_date", 1, "", "", "",
		`[{"value":"2026-06-01","rows":[1,5]},{"value":"2026-03-15","rows":[2,7]},{"value":"2026-01-10","rows":[3,9]}]`,
		"2026-06-01", "")

	// Pick a value differing from the snapshot: the data field moves and the
	// db_vs_file conflict is upserted against the expected snapshot.
	st, out := e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wf+`","chosen_value":"2026-03-15"}]}`)
	if st != http.StatusOK {
		t.Fatalf("pick = %d %v", st, out)
	}
	if v := recordCol(t, e, job, 1, "data->>'placement.start_date'"); v != "2026-03-15" {
		t.Fatalf("data start_date = %v, want 2026-03-15", v)
	}
	var dvs struct {
		DbValue   string `db:"db_value"`
		FileValue string `db:"file_value"`
		Decision  string `db:"decision"`
	}
	if err := e.db.X.NewQuery(`SELECT db_value, file_value, decision::text AS decision
		FROM import_conflicts WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file'`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).One(&dvs); err != nil {
		t.Fatalf("recomputed db_vs_file conflict: %v", err)
	}
	if dvs.DbValue != "2026-01-10" || dvs.FileValue != "2026-03-15" || dvs.Decision != "take_file" {
		t.Fatalf("recomputed conflict = %+v, want db 2026-01-10 vs file 2026-03-15 take_file", dvs)
	}

	// Pick the snapshot's own value: the conflict is deleted.
	st, out = e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wf+`","chosen_value":"2026-01-10"}]}`)
	if st != http.StatusOK {
		t.Fatalf("pick the snapshot value = %d %v", st, out)
	}
	if v := recordCol(t, e, job, 1, "data->>'placement.start_date'"); v != "2026-01-10" {
		t.Fatalf("data start_date = %v, want 2026-01-10", v)
	}
	if n := countTable(t, e, "import_conflicts", job); n != 1 {
		t.Fatalf("conflicts after picking the snapshot value = %d, want 1 (only within_file)", n)
	}
}

// TestConflicts_AMPickMergeFollows: an option that is a merge match is
// followed to its target — account_manager_match_id becomes the TARGET and
// account_manager_id the target's matched_id, like the diff's carry-over.
func TestConflicts_AMPickMergeFollows(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	client := mkClient(t, e, "Acme")
	cand := mkCandidate(t, e, "Mario", "Rossi")
	am1 := mkAM(t, e, "Silvia", "silvia@x.it")
	am2 := mkAM(t, e, "Luca", "luca@x.it")
	cm := mkLinkMatch(t, e, job, "client", "acme", "Acme", client)
	km := mkLinkMatch(t, e, job, "candidate", "mario rossi", "Mario Rossi", cand)
	amA := mkMatch(t, e, job, "account_manager", "zeta", "Zeta", 1, "link", "")
	amB := mkLinkMatch(t, e, job, "account_manager", "beta", "Beta", am2)
	amC := mkLinkMatch(t, e, job, "account_manager", "gamma", "Gamma", am1)
	if _, err := e.db.X.NewQuery(`UPDATE import_matches
		SET decision = 'merge', merged_into = {:target}::uuid WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"target": amB, "id": amA}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	pl := mkPlacement(t, e, client, cand, am1, "2026-01-01", "2026-01-10", "2026-05-01", "30000", "15")
	mkRecord(t, e, job, 1, "placement", cm, km, amC, client, cand, am1,
		`{"placement.signed_at":"2026-01-01","placement.fee_percentage":"15"}`, pl,
		`{"placement.signed_at":"2026-01-01","placement.start_date":"2026-01-10","placement.end_date":"2026-05-01","placement.ral":"30000","placement.fee_percentage":"15","account_manager":"`+am1+`"}`, "")
	wf := mkConflict(t, e, job, "within_file", "placement", "account_manager", 1, "", "", "",
		`[{"value":"`+amA+`","rows":[1,5]},{"value":"`+amC+`","rows":[2,7]}]`, amC, "")

	st, out := e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wf+`","chosen_value":"`+amA+`"}]}`)
	if st != http.StatusOK {
		t.Fatalf("merge-following pick = %d %v", st, out)
	}
	// The option was the merge match Zeta (merged into Beta): the record
	// carries the TARGET Beta and its matched account manager Luca.
	if m := recordCol(t, e, job, 1, "account_manager_match_id"); m != amB {
		t.Fatalf("account_manager_match_id = %v, want the merge target %s", m, amB)
	}
	if a := recordCol(t, e, job, 1, "account_manager_id"); a != am2 {
		t.Fatalf("account_manager_id = %v, want the target's matched_id %s", a, am2)
	}
	// The recompute pits the database's account manager (Silvia) against the
	// newly chosen one (Beta -> Luca).
	var dvs struct {
		DbValue   string `db:"db_value"`
		FileValue string `db:"file_value"`
		Decision  string `db:"decision"`
	}
	if err := e.db.X.NewQuery(`SELECT db_value, file_value, decision::text AS decision
		FROM import_conflicts WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file'`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).One(&dvs); err != nil {
		t.Fatalf("recomputed db_vs_file conflict: %v", err)
	}
	if dvs.DbValue != am1 || dvs.FileValue != amB || dvs.Decision != "take_file" {
		t.Fatalf("recomputed conflict = %+v, want db %s vs file %s take_file", dvs, am1, amB)
	}
}

// TestReopen_RefusedAfterC1: once a create match carries matched_id (C1
// created the entity), reopen-matches gives 409 naming the condition, and a
// clean import reopens to awaiting_matches with everything reset.
func TestReopen_RefusedAfterC1(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	client := mkClient(t, e, "Acme")
	cm := mkLinkMatch(t, e, job, "client", "acme", "Acme", client)
	km := mkMatch(t, e, job, "candidate", "mario rossi", "Mario Rossi", 1, "create", "")
	mkRecord(t, e, job, 1, "placement", cm, km, "", client, "", "",
		`{"placement.signed_at":"2026-01-01"}`, "", ``, "")
	mkConflict(t, e, job, "db_vs_file", "placement", "placement.start_date", 1, "",
		"2026-01-10", "2026-06-01", "", "", "take_file")
	mkConflict(t, e, job, "within_file", "client", "client.fee_percentage", -1, cm, "", "",
		`[{"value":"15","rows":[1,5]},{"value":"18","rows":[2,7]}]`, "15", "")
	if _, err := e.db.X.NewQuery(`UPDATE import_matches
		SET expected = '{"client.fee_percentage": "15"}'::jsonb, stale = true
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": cm}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}

	st, out := e.do(t, "POST", "/imports/"+job+"/reopen-matches", "")
	if st != http.StatusAccepted {
		t.Fatalf("clean reopen = %d %v", st, out)
	}
	if out["status"] != "awaiting_matches" {
		t.Fatalf("body = %v, want status awaiting_matches", out)
	}
	if n := countTable(t, e, "import_records", job); n != 0 {
		t.Fatalf("records after reopen = %d, want 0", n)
	}
	if n := countTable(t, e, "import_conflicts", job); n != 0 {
		t.Fatalf("conflicts after reopen = %d, want 0", n)
	}
	var m struct {
		Expected  any  `db:"expected"`
		AppliedAt any  `db:"applied_at"`
		Stale     bool `db:"stale"`
	}
	if err := e.db.X.NewQuery(`SELECT expected, applied_at, stale FROM import_matches WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": cm}).WithContext(context.Background()).One(&m); err != nil {
		t.Fatal(err)
	}
	if m.Expected != nil || m.AppliedAt != nil || m.Stale {
		t.Fatalf("match after reopen = %+v, want expected/applied/stale cleared", m)
	}
	var notes int
	if err := e.db.X.NewQuery(`SELECT count(*) FROM notifications
		WHERE import_job_id = {:job}::uuid AND kind = 'matches_ready'`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&notes); err != nil {
		t.Fatal(err)
	}
	if notes != 1 {
		t.Fatalf("matches_ready notifications = %d, want 1", notes)
	}

	// Out of awaiting_commit the endpoint is a plain 409.
	st, out = e.do(t, "POST", "/imports/"+job+"/reopen-matches", "")
	if st != http.StatusConflict || errCode(out) != "wrong_state" {
		t.Fatalf("reopen outside awaiting_commit = %d %v", st, out)
	}

	// C1 wrote an entity: reopen is refused, naming the condition.
	job2 := mkImport(t, e, "awaiting_commit")
	created := mkMatch(t, e, job2, "client", "acme", "Acme", 1, "create", "")
	setMatched(t, e, created, client)
	st, out = e.do(t, "POST", "/imports/"+job2+"/reopen-matches", "")
	if st != http.StatusConflict {
		t.Fatalf("reopen after C1 = %d %v", st, out)
	}
	details, _ := out["error"].(map[string]any)["details"].([]any)
	found := false
	for _, it := range details {
		if s, _ := it.(string); strings.Contains(s, "created") {
			found = true
		}
	}
	if !found {
		t.Fatalf("details %v do not name the created entity", details)
	}
	if st, out := e.do(t, "GET", "/imports/"+job2, ""); st != http.StatusOK || out["status"] != "awaiting_commit" {
		t.Fatalf("import status after refused reopen = %d %v", st, out)
	}
}

// TestCommit_OnlyFromAwaitingCommit: from diffing the commit gives 409 with
// the current status; from awaiting_commit it moves to commit_queued, clears
// the error and enqueues exactly one CommitArgs job.
func TestCommit_OnlyFromAwaitingCommit(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "diffing")

	st, out := e.do(t, "POST", "/imports/"+job+"/commit", "")
	if st != http.StatusConflict {
		t.Fatalf("commit while diffing = %d %v", st, out)
	}
	details, _ := out["error"].(map[string]any)["details"].(map[string]any)
	if details["status"] != "diffing" {
		t.Fatalf("details = %v, want the current status", details)
	}

	job2 := mkImport(t, e, "awaiting_commit")
	if _, err := e.db.X.NewQuery(`UPDATE import_jobs SET error = 'commit failed: x' WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": job2}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	st, out = e.do(t, "POST", "/imports/"+job2+"/commit", "")
	if st != http.StatusAccepted {
		t.Fatalf("commit = %d %v", st, out)
	}
	if out["status"] != "commit_queued" {
		t.Fatalf("body = %v, want status commit_queued", out)
	}
	if st, out := e.do(t, "GET", "/imports/"+job2, ""); st != http.StatusOK ||
		out["status"] != "commit_queued" || out["error"] != nil {
		t.Fatalf("import after commit = %d %v, want commit_queued with the error cleared", st, out)
	}
	var one int
	if err := e.db.X.NewQuery(`SELECT count(*) FROM river_job
		WHERE kind = 'commit' AND args->>'import_job_id' = {:id}`).
		Bind(dbx.Params{"id": job2}).WithContext(context.Background()).Row(&one); err != nil {
		t.Fatal(err)
	}
	if one != 1 {
		t.Fatalf("commit jobs = %d, want 1", one)
	}
}

// TestConflicts_Get: the list is paginated, filterable by kind and entity, and
// carries the summary of what the commit would do.
func TestConflicts_Get(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	client := mkClient(t, e, "Acme")
	cm := mkLinkMatch(t, e, job, "client", "acme", "Acme", client)

	mkRecord(t, e, job, 1, "placement", cm, "", "", client, "", "",
		`{"placement.signed_at":"2026-01-01"}`, "", ``, "")
	mkRecord(t, e, job, 2, "placement", cm, "", "", client, "", "",
		`{"placement.signed_at":"2026-02-01"}`, "11111111-1111-5111-8111-111111111111", ``, "")
	mkRecord(t, e, job, 3, "subscription", cm, "", "", client, "", "",
		`{"subscription.started_at":"2026-03-01"}`, "", ``,
		"amount_missing: the amount is missing: the file does not name it and the database has none")
	mkRecord(t, e, job, 4, "placement", cm, "", "", client, "", "",
		`{"placement.signed_at":"2026-04-01","placement.fee_invoiced":"true"}`, "", ``, "")

	dvs := mkConflict(t, e, job, "db_vs_file", "placement", "placement.ral", 2, "",
		"30000", "32000", "", "", "take_file")
	mkConflict(t, e, job, "within_file", "placement", "placement.start_date", 1, "", "", "",
		`[{"value":"2026-01-01","rows":[1,5]},{"value":"2026-01-08","rows":[2,7]}]`, "2026-01-01", "")

	st, out := e.do(t, "GET", "/imports/"+job+"/conflicts", "")
	if st != http.StatusOK {
		t.Fatalf("list = %d %v", st, out)
	}
	if out["total"].(float64) != 2 {
		t.Fatalf("total = %v, want 2", out["total"])
	}
	items, _ := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	first := items[0].(map[string]any)
	if first["field"] != "placement.ral" || first["decision"] != "take_file" {
		t.Fatalf("first item = %v, want the ral db_vs_file conflict", first)
	}
	sum := out["summary"].(map[string]any)
	// to_create/to_update exclude the blocked record (seq 3) — the summary's
	// own blocked list is where it shows.
	if sum["to_create"].(float64) != 2 || sum["to_update"].(float64) != 1 ||
		sum["not_imported"].(float64) != 1 || sum["already_invoiced"].(float64) != 1 {
		t.Fatalf("summary = %v", sum)
	}
	blocked, _ := sum["blocked"].([]any)
	if len(blocked) != 1 || blocked[0].(map[string]any)["reason"] == nil {
		t.Fatalf("blocked = %v, want one reason entry", blocked)
	}

	// A partly-committed import: committed records leave the to_create /
	// to_update counts (they are not what the commit would do anymore).
	if _, err := e.db.X.NewQuery(`UPDATE import_records SET committed_at = now()
		WHERE import_job_id = {:job}::uuid AND seq = 1`).
		Bind(dbx.Params{"job": job}).WithContext(nil).Execute(); err != nil {
		t.Fatal(err)
	}
	st, out = e.do(t, "GET", "/imports/"+job+"/conflicts", "")
	if st != http.StatusOK {
		t.Fatalf("re-list = %d %v", st, out)
	}
	sum = out["summary"].(map[string]any)
	if sum["to_create"].(float64) != 1 || sum["to_update"].(float64) != 1 {
		t.Fatalf("summary after commit = %v, want to_create 1 (the committed record left)", sum)
	}

	st, out = e.do(t, "GET", "/imports/"+job+"/conflicts?kind=db_vs_file", "")
	if out["total"].(float64) != 1 || out["items"].([]any)[0].(map[string]any)["id"] != dvs {
		t.Fatalf("kind filter = %v, want only the db_vs_file conflict", out["items"])
	}
	st, out = e.do(t, "GET", "/imports/"+job+"/conflicts?kind=within_file", "")
	if out["total"].(float64) != 1 {
		t.Fatalf("within_file filter = %v", out["total"])
	}
	st, out = e.do(t, "GET", "/imports/"+job+"/conflicts?entity=placement", "")
	if out["total"].(float64) != 2 {
		t.Fatalf("entity filter = %v", out["total"])
	}
	st, _ = e.do(t, "GET", "/imports/"+job+"/conflicts?kind=bogus", "")
	if st != http.StatusBadRequest {
		t.Fatalf("bogus kind = %d, want 400", st)
	}
	st, _ = e.do(t, "GET", "/imports/"+job+"/conflicts?entity=bogus", "")
	if st != http.StatusBadRequest {
		t.Fatalf("bogus entity = %d, want 400", st)
	}
	st, out = e.do(t, "GET", "/imports/"+job+"/conflicts?limit=1&offset=1", "")
	if out["total"].(float64) != 2 || len(out["items"].([]any)) != 1 {
		t.Fatalf("page = %v %v", out["total"], out["items"])
	}
	st, _ = e.do(t, "GET", "/imports/00000000-0000-0000-0000-000000000000/conflicts", "")
	if st != http.StatusNotFound {
		t.Fatalf("unknown import = %d, want 404", st)
	}
}

func TestConflicts_OwnerAndClientFilter(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	clientA := mkClient(t, e, "Acme")
	clientB := mkClient(t, e, "Beta")
	cmA := mkLinkMatch(t, e, job, "client", "acme", "Acme", clientA)
	cmB := mkLinkMatch(t, e, job, "client", "beta", "Beta", clientB)
	cmNew := mkMatch(t, e, job, "client", "gamma", "Gamma", 1, "create",
		`{"name":"Gamma","fee_percentage":"10"}`)
	km := mkMatch(t, e, job, "candidate", "mario rossi", "Mario Rossi", 1, "create",
		`{"first_name":"Mario","last_name":"Rossi","main_role":"Engineer"}`)
	am := mkMatch(t, e, job, "account_manager", "boss", "Boss", 1, "create", `{"name":"Boss"}`)

	mkRecord(t, e, job, 1, "placement", cmA, km, am, clientA, "", "",
		`{"placement.signed_at":"2026-01-15"}`, "", "", "")
	mkRecord(t, e, job, 2, "placement", cmB, km, am, clientB, "", "",
		`{"placement.signed_at":"2026-02-10"}`, "", "", "")
	mkRecord(t, e, job, 3, "subscription", cmNew, "", "", "", "", "",
		`{"subscription.started_at":"2026-03-05"}`, "", "", "")

	mkConflict(t, e, job, "db_vs_file", "placement", "placement.ral", 1, "", "1", "2", "", "", "take_file")
	mkConflict(t, e, job, "db_vs_file", "placement", "placement.ral", 2, "", "1", "2", "", "", "take_file")
	mkConflict(t, e, job, "db_vs_file", "subscription", "subscription.amount", 3, "", "1", "2", "", "", "take_file")
	mkConflict(t, e, job, "db_vs_file", "client", "client.name", -1, cmA, "Acme", "Acme Srl", "", "", "take_file")
	mkConflict(t, e, job, "db_vs_file", "candidate", "candidate.birth_date", -1, km, "1990-01-01", "1989-05-01", "", "", "take_file")
	mkConflict(t, e, job, "db_vs_file", "account_manager", "account_manager.name", -1, am, "Boss", "Boss Srl", "", "", "take_file")

	st, out := e.do(t, "GET", "/imports/"+job+"/conflicts?kind=db_vs_file", "")
	if st != http.StatusOK || out["total"].(float64) != 6 {
		t.Fatalf("list %d %v", st, out)
	}
	byField := map[string]map[string]any{}
	for _, raw := range out["items"].([]any) {
		it := raw.(map[string]any)
		owner, ok := it["owner"].(map[string]any)
		if !ok {
			t.Fatalf("conflict %v has no owner", it)
		}
		for _, key := range []string{"label", "client_id", "client_name", "candidate_name", "signed_at", "started_at"} {
			if _, ok := owner[key]; !ok {
				t.Fatalf("owner missing %s: %v", key, owner)
			}
		}
		byField[it["field"].(string)+"#"+fmt.Sprint(it["record_seq"])+"#"+fmt.Sprint(it["entity"])] = it
	}
	find := func(field, entity string, seq any) map[string]any {
		t.Helper()
		for _, raw := range out["items"].([]any) {
			it := raw.(map[string]any)
			if it["field"] == field && it["entity"] == entity && it["record_seq"] == seq {
				return it
			}
		}
		t.Fatalf("conflict %s/%s/%v not found", field, entity, seq)
		return nil
	}
	recA := find("placement.ral", "placement", float64(1))
	ownerA := recA["owner"].(map[string]any)
	if ownerA["label"] != "Mario Rossi @ Acme · signed 2026-01" ||
		ownerA["client_id"] != clientA || ownerA["client_name"] != "Acme" ||
		ownerA["candidate_name"] != "Mario Rossi" || ownerA["signed_at"] != "2026-01-15" ||
		ownerA["started_at"] != nil {
		t.Fatalf("placement A owner = %v", ownerA)
	}
	recNew := find("subscription.amount", "subscription", float64(3))
	ownerNew := recNew["owner"].(map[string]any)
	if ownerNew["client_id"] != cmNew || ownerNew["client_name"] != "Gamma" ||
		ownerNew["label"] != "Gamma · started 2026-03" || ownerNew["started_at"] != "2026-03-05" ||
		ownerNew["signed_at"] != nil {
		t.Fatalf("new client record owner = %v", ownerNew)
	}
	cand := find("candidate.birth_date", "candidate", nil)
	ownerCand := cand["owner"].(map[string]any)
	if ownerCand["client_id"] != nil || ownerCand["candidate_name"] != "Mario Rossi" ||
		ownerCand["label"] != "Mario Rossi" {
		t.Fatalf("candidate owner = %v", ownerCand)
	}
	amItem := find("account_manager.name", "account_manager", nil)
	ownerAM := amItem["owner"].(map[string]any)
	if ownerAM["client_id"] != nil || ownerAM["label"] != "Boss" {
		t.Fatalf("account manager owner = %v", ownerAM)
	}

	// client_id filters by owner.client_id, existing client or create match id.
	st, out = e.do(t, "GET", "/imports/"+job+"/conflicts?client_id="+clientA, "")
	if st != http.StatusOK || out["total"].(float64) != 2 {
		t.Fatalf("clientA filter %d %v", st, out)
	}
	for _, raw := range out["items"].([]any) {
		o := raw.(map[string]any)["owner"].(map[string]any)
		if o["client_id"] != clientA {
			t.Fatalf("clientA filter leaked %v", o)
		}
	}
	st, out = e.do(t, "GET", "/imports/"+job+"/conflicts?client_id="+cmNew, "")
	if st != http.StatusOK || out["total"].(float64) != 1 {
		t.Fatalf("create match filter %d %v", st, out)
	}
	st, out = e.do(t, "GET", "/imports/"+job+"/conflicts?client_id="+km, "")
	if st != http.StatusOK || out["total"].(float64) != 0 {
		t.Fatalf("candidate match filter %d %v", st, out)
	}
	if st, _ := e.do(t, "GET", "/imports/"+job+"/conflicts?client_id=nope", ""); st != http.StatusBadRequest {
		t.Fatalf("bad client_id = %d, want 400", st)
	}
}

// TestConflicts_PutValidation: the rule violations give 422 and change
// nothing; an unknown conflict is a 404; outside awaiting_commit is a 409.
func TestConflicts_PutValidation(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	client := mkClient(t, e, "Acme")
	cm := mkLinkMatch(t, e, job, "client", "acme", "Acme", client)
	mkRecord(t, e, job, 1, "placement", cm, "", "", client, "", "",
		`{"placement.signed_at":"2026-01-01"}`, "", ``, "")
	dvs := mkConflict(t, e, job, "db_vs_file", "placement", "placement.ral", 1, "",
		"30000", "32000", "", "", "take_file")
	wf := mkConflict(t, e, job, "within_file", "placement", "placement.start_date", 1, "", "", "",
		`[{"value":"2026-01-01","rows":[1,5]},{"value":"2026-01-08","rows":[2,7]}]`, "2026-01-01", "")

	cases := []struct {
		name string
		body string
	}{
		{"unknown decision", `{"decisions":[{"conflict_id":"` + dvs + `","decision":"overwrite"}]}`},
		{"decision missing", `{"decisions":[{"conflict_id":"` + dvs + `"}]}`},
		{"chosen_value on db_vs_file", `{"decisions":[{"conflict_id":"` + dvs + `","decision":"keep_db","chosen_value":"30000"}]}`},
		{"decision on within_file", `{"decisions":[{"conflict_id":"` + wf + `","decision":"keep_db"}]}`},
		{"chosen_value missing", `{"decisions":[{"conflict_id":"` + wf + `"}]}`},
		{"chosen_value not an option", `{"decisions":[{"conflict_id":"` + wf + `","chosen_value":"2026-02-01"}]}`},
	}
	for _, tc := range cases {
		st, out := e.do(t, "PUT", "/imports/"+job+"/conflicts", tc.body)
		if st != http.StatusUnprocessableEntity {
			t.Fatalf("%s: = %d %v, want 422", tc.name, st, out)
		}
		if errCode(out) != "validation_failed" {
			t.Fatalf("%s: code = %q, want validation_failed", tc.name, errCode(out))
		}
	}
	if d := conflictCol(t, e, dvs, "decision::text"); d != "take_file" {
		t.Fatalf("db_vs_file decision after refused PUT = %v, want take_file", d)
	}

	st, out0 := e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+uuid.NewString()+`","decision":"keep_db"}]}`)
	if st != http.StatusNotFound {
		t.Fatalf("unknown conflict = %d %v, want 404", st, out0)
	}

	job2 := mkImport(t, e, "diffing")
	st, out := e.do(t, "PUT", "/imports/"+job2+"/conflicts",
		`{"decisions":[{"conflict_id":"`+dvs+`","decision":"keep_db"}]}`)
	if st != http.StatusConflict {
		t.Fatalf("PUT conflicts while diffing = %d %v", st, out)
	}
	details, _ := out["error"].(map[string]any)["details"].(map[string]any)
	if details["status"] != "diffing" {
		t.Fatalf("details = %v, want the current status", details)
	}
}

// pgCandName is the candidate.name conflict value (canonical jsonb text).
func pgCandName(t *testing.T, e env, first, last string) string {
	t.Helper()
	var s string
	if err := e.db.X.NewQuery(`SELECT jsonb_build_object('first_name', {:f}::text, 'last_name', {:l}::text)::text`).
		Bind(dbx.Params{"f": first, "l": last}).WithContext(context.Background()).Row(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestConflicts_NamePicks: a within_file pick on a name writes the spelling
// into the match (a candidate's first/last pair together) and recomputes the
// db_vs_file name conflict against the snapshot: picking the stored spelling
// deletes it, another spelling creates it.
func TestConflicts_NamePicks(t *testing.T) {
	e := setupImporter(t)
	ctx := context.Background()
	job := mkImport(t, e, "awaiting_commit")

	client := mkClient(t, e, "Moretti Energia S.n.c.")
	cm := mkLinkMatch(t, e, job, "client", "moretti energia", "moretti energia", client)
	if _, err := e.db.X.NewQuery(`UPDATE import_matches
		SET attributes = '{"name": "moretti energia"}'::jsonb,
			expected = '{"client.name": "Moretti Energia S.n.c."}'::jsonb
		WHERE id = {:id}::uuid`).Bind(dbx.Params{"id": cm}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	wfc := mkConflict(t, e, job, "within_file", "client", "client.name", -1, cm, "", "",
		`[{"value":"MORETTI ENERGIA snc","rows":[0,3]},{"value":"Moretti Energia S.n.c.","rows":[0,4]},{"value":"moretti energia","rows":[0,2,0,5]}]`,
		"moretti energia", "")
	dvc := mkConflict(t, e, job, "db_vs_file", "client", "client.name", -1, cm,
		"Moretti Energia S.n.c.", "moretti energia", "", "", "take_file")

	// Picking the stored spelling: attributes follow, the db_vs_file goes.
	st, out := e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wfc+`","chosen_value":"Moretti Energia S.n.c."}]}`)
	if st != http.StatusOK {
		t.Fatalf("client pick = %d %v", st, out)
	}
	if got := matchField(t, e, cm, "attributes->>'name'"); got != "Moretti Energia S.n.c." {
		t.Fatalf("attributes.name = %v", got)
	}
	var n int
	if err := e.db.X.NewQuery(`SELECT count(*) FROM import_conflicts WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": dvc}).WithContext(ctx).Row(&n); err != nil || n != 0 {
		t.Fatalf("db_vs_file client.name still there (n=%d, err=%v)", n, err)
	}
	// Another spelling brings it back.
	st, out = e.do(t, "PUT", "/imports/"+job+"/conflicts",
		`{"decisions":[{"conflict_id":"`+wfc+`","chosen_value":"MORETTI ENERGIA snc"}]}`)
	if st != http.StatusOK {
		t.Fatalf("client re-pick = %d %v", st, out)
	}
	var dbv, filev string
	if err := e.db.X.NewQuery(`SELECT db_value, file_value FROM import_conflicts
		WHERE import_match_id = {:id}::uuid AND kind = 'db_vs_file' AND field = 'client.name'`).
		Bind(dbx.Params{"id": cm}).WithContext(ctx).Row(&dbv, &filev); err != nil {
		t.Fatalf("db_vs_file client.name not recreated: %v", err)
	}
	if dbv != "Moretti Energia S.n.c." || filev != "MORETTI ENERGIA snc" {
		t.Fatalf("db_vs_file = %q vs %q", dbv, filev)
	}

	// Candidate: the stored split is swapped; picking the other split sets
	// both names and creates the db_vs_file conflict. The value may come back
	// with the keys in another order (any JSON client): it is the same option.
	cand := mkCandidate(t, e, "Fabbri", "Andrea")
	km := mkLinkMatch(t, e, job, "candidate", "andrea fabbri", "Fabbri Andrea", cand)
	stored, swapped := pgCandName(t, e, "Fabbri", "Andrea"), pgCandName(t, e, "Andrea", "Fabbri")
	if _, err := e.db.X.NewQuery(`UPDATE import_matches
		SET attributes = '{"first_name": "Fabbri", "last_name": "Andrea"}'::jsonb,
			expected = jsonb_build_object('candidate.name', {:s}::text)
		WHERE id = {:id}::uuid`).Bind(dbx.Params{"id": km, "s": stored}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	opts, _ := json.Marshal([]map[string]any{{"value": swapped, "rows": []int{0, 2}}, {"value": stored, "rows": []int{0, 3}}})
	wfk := mkConflict(t, e, job, "within_file", "candidate", "candidate.name", -1, km, "", "",
		string(opts), stored, "")
	body, _ := json.Marshal(map[string]any{"decisions": []map[string]any{
		{"conflict_id": wfk, "chosen_value": `{"first_name":"Andrea","last_name":"Fabbri"}`}}})
	st, out = e.do(t, "PUT", "/imports/"+job+"/conflicts", string(body))
	if st != http.StatusOK {
		t.Fatalf("candidate pick = %d %v", st, out)
	}
	if f, l := matchField(t, e, km, "attributes->>'first_name'"), matchField(t, e, km, "attributes->>'last_name'"); f != "Andrea" || l != "Fabbri" {
		t.Fatalf("attributes = %v / %v, want Andrea / Fabbri", f, l)
	}
	if cv := conflictCol(t, e, wfk, "chosen_value"); cv != swapped {
		t.Fatalf("chosen_value = %v, want the option's own text %q", cv, swapped)
	}
	if err := e.db.X.NewQuery(`SELECT db_value, file_value FROM import_conflicts
		WHERE import_match_id = {:id}::uuid AND kind = 'db_vs_file' AND field = 'candidate.name'`).
		Bind(dbx.Params{"id": km}).WithContext(ctx).Row(&dbv, &filev); err != nil {
		t.Fatalf("db_vs_file candidate.name not created: %v", err)
	}
	if dbv != stored || filev != swapped {
		t.Fatalf("db_vs_file = %q vs %q", dbv, filev)
	}
}
