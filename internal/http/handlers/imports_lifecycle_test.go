// The lifecycle exit tests: POST /imports/:id/cancel (refused while
// committing, allowed after a partial commit — with the committed records
// kept and the report listing the dropped count and the created entities)
// and DELETE /imports/:id (only for the terminal states, and never touching
// business data: placements stay, imported invoices lose their import_job_id
// and duplicate_of references clear).
package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

// mkImportKey inserts an import_jobs row in the given status with a known
// storage_key, so the delete test can watch the file disappear.
func mkImportKey(t *testing.T, e env, status, storageKey string) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := e.db.X.NewQuery(`INSERT INTO import_jobs
		(id, upload_id, storage_key, file_name, file_ext, file_size, status)
		VALUES ({:id}::uuid, {:up}, {:key}, 'x.xlsx', 'xlsx', 10, {:status}::import_status)`).
		Bind(dbx.Params{"id": id, "up": uuid.NewString(), "key": storageKey, "status": status}).
		WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

// setCommitCounters pins an import's commit counters.
func setCommitCounters(t *testing.T, e env, job string, committed, total int64) {
	t.Helper()
	if _, err := e.db.X.NewQuery(`UPDATE import_jobs
		SET committed_records = {:c}, total_records = {:t} WHERE id = {:job}::uuid`).
		Bind(dbx.Params{"job": job, "c": committed, "t": total}).
		WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
}

// markCommitted stamps a record as committed onto its target entity.
func markCommitted(t *testing.T, e env, job string, seq int64, target string) {
	t.Helper()
	if _, err := e.db.X.NewQuery(`UPDATE import_records
		SET committed_at = now(), target_id = {:target}::uuid
		WHERE import_job_id = {:job}::uuid AND seq = {:seq}`).
		Bind(dbx.Params{"job": job, "seq": seq, "target": target}).
		WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
}

// reportOf reads an import's report jsonb.
func reportOf(t *testing.T, e env, job string) map[string]any {
	t.Helper()
	var raw string
	if err := e.db.X.NewQuery(`SELECT report::text FROM import_jobs WHERE id = {:job}::uuid`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&raw); err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("report %q: %v", raw, err)
	}
	return out
}

// countNotifications counts the import's notifications (cancel sends none).
func countNotifications(t *testing.T, e env, job string, kinds ...string) int {
	t.Helper()
	var n int
	if len(kinds) == 0 {
		if err := e.db.X.NewQuery(`SELECT count(*) FROM notifications WHERE import_job_id = {:job}::uuid`).
			Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	q := `SELECT count(*) FROM notifications WHERE import_job_id = {:job}::uuid AND kind::text = ANY({:kinds})`
	if err := e.db.X.NewQuery(q).
		Bind(dbx.Params{"job": job, "kinds": kinds}).WithContext(context.Background()).Row(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// rowExists reports whether a row still exists (by primary key).
func rowExists(t *testing.T, e env, table, id string) bool {
	t.Helper()
	var one int
	err := e.db.X.NewQuery(`SELECT 1 FROM ` + table + ` WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(context.Background()).Row(&one)
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			return false
		}
		t.Fatal(err)
	}
	return one == 1
}

// TestCancel_RefusedWhileCommitting: cancel is refused in committing — a
// running commit batch is never interrupted.
func TestCancel_RefusedWhileCommitting(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "committing")

	st, body := e.do(t, "POST", "/imports/"+job+"/cancel", "")
	if st != http.StatusConflict {
		t.Fatalf("POST cancel = %d %v, want 409", st, body)
	}
	var status string
	if err := e.db.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:job}::uuid`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&status); err != nil {
		t.Fatal(err)
	}
	if status != "committing" {
		t.Fatalf("status = %q after refused cancel, want committing", status)
	}
}

// TestCancel_AfterPartialCommitKeepsData: cancelling a partly committed
// import keeps the committed records, lists committed vs dropped in the
// report and the entities C1 created, cancels the state, and sends no
// notification.
func TestCancel_AfterPartialCommitKeepsData(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")
	client := mkClient(t, e, "Acme")
	cand := mkCandidate(t, e, "Mario", "Rossi")
	am := mkAM(t, e, "Anna", "anna@x.it")
	placement := mkPlacement(t, e, client, cand, am, "2026-01-02", "2026-01-02", "2026-12-31", "100", "15")
	// C1 created the client (create match with matched_id) and committed the
	// first record; the second never made it.
	cm := mkMatch(t, e, job, "client", "acme", "Acme", 1, "create", "")
	setMatched(t, e, cm, client)
	mkRecord(t, e, job, 1, "placement", cm, "", "", "", "", "", "{}", "", "", "")
	mkRecord(t, e, job, 2, "placement", cm, "", "", "", "", "", "{}", "", "", "")
	markCommitted(t, e, job, 1, placement)
	setCommitCounters(t, e, job, 1, 2)

	st, body := e.do(t, "POST", "/imports/"+job+"/cancel", "")
	if st != http.StatusOK {
		t.Fatalf("POST cancel = %d %v, want 200", st, body)
	}

	var status string
	if err := e.db.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:job}::uuid`).
		Bind(dbx.Params{"job": job}).WithContext(context.Background()).Row(&status); err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" {
		t.Fatalf("status = %q, want cancelled", status)
	}
	if !rowExists(t, e, "placements", placement) {
		t.Fatal("committed placement was deleted by the cancel")
	}
	report := reportOf(t, e, job)
	counts, ok := report["counts"].(map[string]any)
	if !ok {
		t.Fatalf("report counts missing: %v", report)
	}
	if got, _ := counts["committed_records"].(float64); got != 1 {
		t.Fatalf("report counts.committed_records = %v, want 1", counts["committed_records"])
	}
	if got, _ := counts["dropped_records"].(float64); got != 1 {
		t.Fatalf("report counts.dropped_records = %v, want 1", counts["dropped_records"])
	}
	created, ok := report["created_entities"].(map[string]any)
	if !ok {
		t.Fatalf("report created_entities missing: %v", report)
	}
	clients, _ := created["clients"].([]any)
	if len(clients) != 1 || clients[0] != client {
		t.Fatalf("report created_entities.clients = %v, want [%s]", clients, client)
	}
	// gyver_stage events ride the notifications table too; the assertion is
	// that cancel sent no user-facing notification (review/completion kinds).
	if n := countNotifications(t, e, job, "review_ready", "matches_ready", "conflicts_ready", "completed", "failed", "commit_failed", "duplicate_upload"); n != 0 {
		t.Fatalf("cancel sent %d notifications, want none", n)
	}
}

// TestDelete_KeepsBusinessData: deleting a completed import removes its rows
// and files, keeps its business data, clears invoices.import_job_id and the
// duplicate_of references of other imports.
func TestDelete_KeepsBusinessData(t *testing.T) {
	e := setupImporter(t)

	// The tus upload file and its .info sidecar, as the profile stage leaves
	// them for a finished import.
	dir := t.TempDir()
	tusPath := filepath.Join(dir, "up1")
	if err := os.WriteFile(tusPath, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tusPath+".info", []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	job := mkImportKey(t, e, "completed", tusPath)
	other := mkImportKey(t, e, "awaiting_review", filepath.Join(dir, "up2"))
	if _, err := e.db.X.NewQuery(`UPDATE import_jobs SET duplicate_of = {:job}::uuid WHERE id = {:other}::uuid`).
		Bind(dbx.Params{"job": job, "other": other}).WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}

	client := mkClient(t, e, "Acme")
	cand := mkCandidate(t, e, "Mario", "Rossi")
	am := mkAM(t, e, "Anna", "anna@x.it")
	placement := mkPlacement(t, e, client, cand, am, "2026-01-02", "2026-01-02", "2026-12-31", "100", "15")
	var invoice string
	if err := e.db.X.NewQuery(`INSERT INTO invoices (client_id, kind, import_job_id)
		VALUES ({:c}::uuid, 'placement', {:job}::uuid) RETURNING id`).
		Bind(dbx.Params{"c": client, "job": job}).WithContext(context.Background()).Row(&invoice); err != nil {
		t.Fatal(err)
	}

	// A chunk file under the import's storage prefix.
	if _, err := e.store.Put(context.Background(), "imports/"+job+"/chunks/0/0.csv.gz",
		strings.NewReader("chunk")); err != nil {
		t.Fatal(err)
	}

	st, body := e.do(t, "DELETE", "/imports/"+job, "")
	if st != http.StatusNoContent {
		t.Fatalf("DELETE import = %d %v, want 204", st, body)
	}

	if rowExists(t, e, "import_jobs", job) {
		t.Fatal("import_jobs row survived the delete")
	}
	if !rowExists(t, e, "placements", placement) {
		t.Fatal("committed placement was deleted by the import delete")
	}
	if !rowExists(t, e, "invoices", invoice) {
		t.Fatal("imported invoice was deleted by the import delete")
	}
	var invJob any
	if err := e.db.X.NewQuery(`SELECT import_job_id FROM invoices WHERE id = {:inv}::uuid`).
		Bind(dbx.Params{"inv": invoice}).WithContext(context.Background()).Row(&invJob); err != nil {
		t.Fatal(err)
	}
	if invJob != nil {
		t.Fatalf("invoices.import_job_id = %v, want NULL", invJob)
	}
	var dupOf any
	if err := e.db.X.NewQuery(`SELECT duplicate_of FROM import_jobs WHERE id = {:other}::uuid`).
		Bind(dbx.Params{"other": other}).WithContext(context.Background()).Row(&dupOf); err != nil {
		t.Fatal(err)
	}
	if dupOf != nil {
		t.Fatalf("duplicate_of = %v, want NULL", dupOf)
	}
	if _, err := os.Stat(tusPath); !os.IsNotExist(err) {
		t.Fatalf("tus file survived: %v", err)
	}
	if _, err := os.Stat(tusPath + ".info"); !os.IsNotExist(err) {
		t.Fatalf("tus .info sidecar survived: %v", err)
	}
	chunkPath, _ := e.store.Path("imports/" + job + "/chunks/0/0.csv.gz")
	if _, err := os.Stat(chunkPath); !os.IsNotExist(err) {
		t.Fatalf("chunk file survived: %v", err)
	}
}

// TestDelete_RefusedWhileLive: delete is only for completed, failed and
// cancelled imports.
func TestDelete_RefusedWhileLive(t *testing.T) {
	e := setupImporter(t)
	job := mkImport(t, e, "awaiting_commit")

	st, body := e.do(t, "DELETE", "/imports/"+job, "")
	if st != http.StatusConflict {
		t.Fatalf("DELETE live import = %d %v, want 409", st, body)
	}
	if !rowExists(t, e, "import_jobs", job) {
		t.Fatal("refused delete removed the import")
	}
}

// TestLifecycle_MissingImport404: both new endpoints answer 404 for an
// unknown import.
func TestLifecycle_MissingImport404(t *testing.T) {
	e := setupImporter(t)
	missing := uuid.NewString()
	if st, _ := e.do(t, "POST", "/imports/"+missing+"/cancel", ""); st != http.StatusNotFound {
		t.Fatalf("cancel missing import = %d, want 404", st)
	}
	if st, _ := e.do(t, "DELETE", "/imports/"+missing, ""); st != http.StatusNotFound {
		t.Fatalf("delete missing import = %d, want 404", st)
	}
}
