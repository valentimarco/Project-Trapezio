package events_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/events"
)

// NotifyStage writes a gyver_stage notification inside the caller's
// transaction: the payload names the import, the stage and the phase, so
// the SSE stream can drive a stage timeline.
func TestNotifyStage(t *testing.T) {
	d := dbtest.New(t)
	jobID := uuid.MustParse("01a27015-3080-7ce6-b783-c7b6acc9aa34")

	if _, err := d.SQL.Exec(`INSERT INTO import_jobs (id, file_name, file_ext, file_size, upload_id, storage_key, status)
		VALUES ($1::uuid, 'a.xlsx', 'xlsx', 4, 'up1', 'k', 'profiling')`, jobID); err != nil {
		t.Fatal(err)
	}
	err := d.WithTx(context.Background(), func(tx *db.Tx) error {
		return events.NotifyStage(context.Background(), tx, jobID, "profile", "started")
	})
	if err != nil {
		t.Fatalf("NotifyStage: %v", err)
	}

	var payload string
	var nJobID string
	err = d.SQL.QueryRow(`SELECT import_job_id, payload FROM notifications WHERE kind = 'gyver_stage'`).
		Scan(&nJobID, &payload)
	if err != nil {
		t.Fatalf("row: %v", err)
	}
	if nJobID != jobID.String() {
		t.Fatalf("import_job_id = %q, want %q", nJobID, jobID)
	}
	for _, want := range []string{`"stage": "profile"`, `"phase": "started"`, jobID.String()} {
		if !strings.Contains(payload, want) {
			t.Fatalf("payload %q missing %q", payload, want)
		}
	}
}
