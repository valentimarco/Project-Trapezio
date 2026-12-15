package pipeline_test

import (
	"encoding/json"
	"sort"
	"testing"

	"gyver/internal/db/dbtest"
	"gyver/internal/pipeline"
)

func TestCommit_ClientsCreatedNotificationOnce(t *testing.T) {
	d := dbtest.New(t)
	id := setupImport(t, d, []map[string]any{
		{
			"client.name":              "Alpha",
			"client.fee_percentage":    "15",
			"subscription.started_at":  "2026-01-01",
			"subscription.amount":      "100",
			"subscription.renewal_day": "10",
		},
		{
			"client.name":              "Beta",
			"client.fee_percentage":    "10",
			"subscription.started_at":  "2026-02-01",
			"subscription.amount":      "200",
			"subscription.renewal_day": "5",
		},
	})
	commitsetStatus(t, d, id, "commit_queued")
	deps, _, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("RunCommit: %v", err)
	}
	if got := commitstatusOf(t, d, id); got != "completed" {
		t.Fatalf("status = %q, want completed", got)
	}

	check := func() {
		t.Helper()
		var n int
		if err := d.SQL.QueryRow(`SELECT count(*) FROM notifications
			WHERE import_job_id = $1 AND kind = 'clients_created'`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("clients_created notifications = %d, want 1", n)
		}
		var title, payloadRaw string
		var columnJob string
		if err := d.SQL.QueryRow(`SELECT title, payload::text, import_job_id::text FROM notifications
			WHERE import_job_id = $1 AND kind = 'clients_created'`, id).
			Scan(&title, &payloadRaw, &columnJob); err != nil {
			t.Fatal(err)
		}
		if columnJob != id.String() {
			t.Fatalf("notification import_job_id = %s, want %s", columnJob, id)
		}
		if title != "2 new clients need billing rules" {
			t.Fatalf("title = %q", title)
		}
		var payload struct {
			ImportJobID string   `json:"import_job_id"`
			ClientIDs   []string `json:"client_ids"`
			Count       int      `json:"count"`
		}
		if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.ImportJobID != id.String() || payload.Count != 2 || len(payload.ClientIDs) != 2 {
			t.Fatalf("payload = %+v", payload)
		}
		var ids []string
		rows, err := d.SQL.Query(`SELECT matched_id::text FROM import_matches
			WHERE import_job_id = $1 AND entity = 'client' AND decision = 'create'
			  AND matched_id IS NOT NULL ORDER BY id`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var cid string
			if err := rows.Scan(&cid); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, cid)
		}
		sort.Strings(ids)
		sort.Strings(payload.ClientIDs)
		if len(ids) != 2 || ids[0] != payload.ClientIDs[0] || ids[1] != payload.ClientIDs[1] {
			t.Fatalf("client_ids = %v, want %v", payload.ClientIDs, ids)
		}
	}
	check()

	// Re-running the commit (a redone batch) does not duplicate it.
	commitsetStatus(t, d, id, "commit_queued")
	if _, err := d.SQL.Exec(`UPDATE import_records SET committed_at = NULL WHERE import_job_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec(`UPDATE import_jobs SET committed_records = 0 WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	deps, _, _ = commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("redo RunCommit: %v", err)
	}
	check()
}
