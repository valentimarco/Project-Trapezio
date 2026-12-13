// The retention and tus-cleanup periodic jobs: retention drops the staged
// rows and chunk files of imports finished more than 30 days ago (keeping the
// import_jobs row and its report), and tus cleanup removes unfinished uploads
// that made no progress for 24 h — never a finished upload, a live import's
// file, or an upload that is still being written.
package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/storage"
)

// mkRetentionImport inserts a completed import with a sheet, a chunk, a
// staged row and a chunk file, returning the import id and the chunk file's
// path. finished is a SQL expression for finished_at.
func mkRetentionImport(t *testing.T, d *db.DB, store *storage.Local, finished string) (string, string) {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	if _, err := d.X.NewQuery(`WITH j AS (
			INSERT INTO import_jobs (id, upload_id, storage_key, file_name, file_ext, file_size,
				 status, report, finished_at)
			VALUES ({:id}::uuid, {:up}, {:key}, 'x.xlsx', 'xlsx', 10, 'completed',
				'{"counts":{"committed_records":3}}'::jsonb, ` + finished + `)
			RETURNING id
		), s AS (
			INSERT INTO import_sheets (import_job_id, sheet_index, sheet_name, role, plan, plan_source)
			SELECT j.id, 0, 'Dati', 'records', '{}'::jsonb, 'llm' FROM j RETURNING id
		), c AS (
			INSERT INTO import_chunks (import_job_id, import_sheet_id, chunk_index, first_row, last_row, storage_key)
			SELECT j.id, s.id, 0, 1, 10, 'imports/' || j.id::text || '/chunks/0/0.csv.gz' FROM j, s RETURNING id
		)
		INSERT INTO staged_rows (import_sheet_id, row_number, import_job_id, chunk_id, row_hash, status, data)
		SELECT s.id, 5, j.id, c.id, {:hash}, 'valid', '{}'::jsonb FROM j, s, c`).
		Bind(dbx.Params{
			"id":   id,
			"up":   uuid.NewString(),
			"key":  "imports/" + id.String() + "/src.xlsx",
			"hash": []byte(uuid.NewString()),
		}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}
	key := "imports/" + id.String() + "/chunks/0/0.csv.gz"
	if _, err := store.Put(ctx, key, strings.NewReader("csv")); err != nil {
		t.Fatal(err)
	}
	full, _ := store.Path(key)
	return id.String(), full
}

// TestRetention_DropsStagedRowsOnly: an import finished more than 30 days ago
// loses its staged rows, chunk rows and chunk files but keeps the import_jobs
// row and its report; a recent import keeps everything.
func TestRetention_DropsStagedRowsOnly(t *testing.T) {
	d := dbtest.New(t)
	dataDir := t.TempDir()
	store := storage.NewLocal(dataDir)
	deps := Deps{DB: d, Store: store, Cfg: config.Config{DataDir: dataDir}}
	ctx := context.Background()

	oldID, oldChunk := mkRetentionImport(t, d, store, `now() - interval '40 days'`)
	newID, newChunk := mkRetentionImport(t, d, store, `now() - interval '1 day'`)

	if err := deps.retentionRun(ctx); err != nil {
		t.Fatalf("retentionRun: %v", err)
	}

	count := func(job, table string) int {
		t.Helper()
		var n int
		if err := d.X.NewQuery(`SELECT count(*) FROM ` + table + ` WHERE import_job_id = {:j}::uuid`).
			Bind(dbx.Params{"j": job}).WithContext(ctx).Row(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(oldID, "staged_rows"); n != 0 {
		t.Fatalf("old import staged_rows = %d, want 0", n)
	}
	if n := count(oldID, "import_chunks"); n != 0 {
		t.Fatalf("old import import_chunks = %d, want 0", n)
	}
	if _, err := os.Stat(oldChunk); !os.IsNotExist(err) {
		t.Fatalf("old import chunk file survived: %v", err)
	}
	// The import_jobs row and its report stay.
	var report string
	if err := d.X.NewQuery(`SELECT report::text FROM import_jobs WHERE id = {:j}::uuid`).
		Bind(dbx.Params{"j": oldID}).WithContext(ctx).Row(&report); err != nil {
		t.Fatal(err)
	}
	if report == "" || report == "{}" {
		t.Fatalf("old import report = %q, want it kept", report)
	}

	if n := count(newID, "staged_rows"); n != 1 {
		t.Fatalf("new import staged_rows = %d, want 1", n)
	}
	if n := count(newID, "import_chunks"); n != 1 {
		t.Fatalf("new import import_chunks = %d, want 1", n)
	}
	if _, err := os.Stat(newChunk); err != nil {
		t.Fatalf("new import chunk file: %v", err)
	}
}

// mkUpload writes a tus upload (data file + .info sidecar) in dir and
// backdates both files' mtimes. The .info JSON uses the exact shape tusd v2's
// filestore writes (handler.FileInfo has no json tags, so the keys are the Go
// field names).
func mkUpload(t *testing.T, dir, id string, size, offset int64, age time.Duration) string {
	t.Helper()
	info := map[string]any{
		"ID":             id,
		"Size":           size,
		"Offset":         offset,
		"MetaData":       map[string]string{"filename": "x.xlsx"},
		"IsPartial":      false,
		"IsFinal":        false,
		"PartialUploads": []string{},
		"Storage": map[string]string{
			"Type":     "filestore",
			"Path":     filepath.Join(dir, id),
			"InfoPath": filepath.Join(dir, id+".info"),
		},
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, id)
	if err := os.WriteFile(data, make([]byte, offset), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(data+".info", raw, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-age)
	for _, p := range []string{data, data + ".info"} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	return data
}

// TestTusCleanup_RemovesStaleUploads: unfinished uploads with no progress for
// 24 h are removed; a fresh upload, a finished upload, a live import's file
// and a locked upload survive.
func TestTusCleanup_RemovesStaleUploads(t *testing.T) {
	d := dbtest.New(t)
	dataDir := t.TempDir()
	deps := Deps{DB: d, Cfg: config.Config{DataDir: dataDir}}
	ctx := context.Background()
	uploads := filepath.Join(dataDir, "uploads")
	if err := os.MkdirAll(filepath.Join(uploads, "locks"), 0o755); err != nil {
		t.Fatal(err)
	}

	stale := mkUpload(t, uploads, "stale1", 100, 40, 25*time.Hour)
	fresh := mkUpload(t, uploads, "fresh1", 100, 40, time.Hour)
	finished := mkUpload(t, uploads, "fin1", 100, 100, 25*time.Hour)
	live := mkUpload(t, uploads, "live1", 100, 40, 25*time.Hour)
	locked := mkUpload(t, uploads, "lock1", 100, 40, 25*time.Hour)
	// tusd's filelocker writes {id}.lock in the locks dir while a request
	// works on the upload (filelocker.NewLock: name := id + ".lock").
	if err := os.WriteFile(filepath.Join(uploads, "locks", "lock1.lock"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// live1 belongs to an import that is still going.
	if _, err := d.X.NewQuery(`INSERT INTO import_jobs
		(upload_id, storage_key, file_name, file_ext, file_size, status)
		VALUES ('live1', {:key}, 'x.xlsx', 'xlsx', 100, 'awaiting_review')`).
		Bind(dbx.Params{"key": live}).WithContext(ctx).Execute(); err != nil {
		t.Fatal(err)
	}

	if err := deps.tusCleanupRun(ctx); err != nil {
		t.Fatalf("tusCleanupRun: %v", err)
	}

	for _, p := range []string{stale, stale + ".info"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("stale upload %s survived: %v", p, err)
		}
	}
	for _, p := range []string{fresh, fresh + ".info", finished, finished + ".info", live, live + ".info", locked, locked + ".info"} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("upload %s must survive: %v", p, err)
		}
	}
}
