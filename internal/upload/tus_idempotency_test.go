package upload

// The Idempotency-Key contract: the same key returns the same import id, no
// second import row; a cancelled import's key is free again.

import (
	"context"
	"testing"

	"github.com/tus/tusd/v2/pkg/handler"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/jobs"
	"gyver/internal/pipeline"
)

func idemEvent(id, key string) handler.HookEvent {
	return handler.HookEvent{
		Context: context.Background(),
		Upload: handler.FileInfo{
			ID:   id,
			Size: 4,
			MetaData: handler.MetaData{
				"filename":        "a.xlsx",
				"idempotency_key": key,
			},
			Storage: map[string]string{"Path": "/tmp/opencode/" + id + ".xlsx"},
		},
	}
}

// TestTus_IdempotencyKey: the same key returns the same import id and never
// creates a second import; a different key creates a new one; the key of a
// cancelled import is reusable.
func TestTus_IdempotencyKey(t *testing.T) {
	d := dbtest.New(t)
	rc, err := jobs.New(d, jobs.Config{}) // insert-only client
	if err != nil {
		t.Fatal(err)
	}
	finish := preFinish(pipeline.Deps{DB: d, River: rc, Cfg: config.Config{DataDir: t.TempDir()}})

	resp1, err := finish(idemEvent("up1", "key-1"))
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	id1 := resp1.Header["Gyver-Import-Id"]
	if id1 == "" {
		t.Fatal("no Gyver-Import-Id on first finish")
	}

	// Same key: the same import id, no second row.
	resp2, err := finish(idemEvent("up2", "key-1"))
	if err != nil {
		t.Fatalf("same key: %v", err)
	}
	if got := resp2.Header["Gyver-Import-Id"]; got != id1 {
		t.Fatalf("same key returned import %q, want %q", got, id1)
	}

	// Different key: a new import.
	resp3, err := finish(idemEvent("up3", "key-2"))
	if err != nil {
		t.Fatalf("other key: %v", err)
	}
	if got := resp3.Header["Gyver-Import-Id"]; got == id1 {
		t.Fatal("different key reused the same import")
	}

	var n int
	if err := d.X.NewQuery(`SELECT count(*) FROM import_jobs`).Row(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("import_jobs rows = %d, want 2", n)
	}

	// A cancelled import's key is reusable.
	if _, err := d.X.NewQuery(`UPDATE import_jobs SET status = 'cancelled' WHERE upload_id = 'up1'`).
		WithContext(context.Background()).Execute(); err != nil {
		t.Fatal(err)
	}
	resp4, err := finish(idemEvent("up4", "key-1"))
	if err != nil {
		t.Fatalf("after cancel: %v", err)
	}
	if got := resp4.Header["Gyver-Import-Id"]; got == id1 {
		t.Fatal("a cancelled import's key must be reusable")
	}
}

var _ = db.DB{}
