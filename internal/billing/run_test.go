package billing_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"gyver/internal/billing"
	"gyver/internal/db/dbtest"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

func TestWorker_FailureMarksRunFailedAndNotifies(t *testing.T) {
	d := dbtest.New(t)
	var runID uuid.UUID
	if err := d.SQL.QueryRow(`INSERT INTO billing_runs (trigger) VALUES ('manual') RETURNING id`).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := &billing.Worker{DB: d}
	job := &river.Job[billing.Args]{Args: billing.Args{RunID: runID}}
	if err := w.Work(ctx, job); err != nil {
		t.Fatalf("Work returned %v, want nil after recording failure", err)
	}
	var status, errText string
	var started, finished *string
	if err := d.SQL.QueryRow(`SELECT status, COALESCE(error,''), started_at::text, finished_at::text
		FROM billing_runs WHERE id = $1`, runID).
		Scan(&status, &errText, &started, &finished); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !strings.Contains(errText, "context canceled") ||
		started == nil || finished == nil {
		t.Fatalf("run status=%s error=%q started=%v finished=%v", status, errText, started, finished)
	}
	var kind, title, payloadRaw string
	if err := d.SQL.QueryRow(`SELECT kind::text, title, payload::text FROM notifications
		WHERE kind = 'billing_run_failed'`).Scan(&kind, &title, &payloadRaw); err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["billing_run_id"] != runID.String() || payload["trigger"] != "manual" ||
		payload["error"] != errText {
		t.Fatalf("payload = %v (error %q)", payload, errText)
	}
	if _, ok := payload["counts"]; !ok {
		t.Fatalf("payload counts missing: %v", payload)
	}
	if title == "" || !strings.Contains(title, "failed") {
		t.Fatalf("title = %q", title)
	}
}
