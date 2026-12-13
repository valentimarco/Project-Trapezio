package upload

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/pocketbase/dbx"
	"github.com/tus/tusd/v2/pkg/handler"

	"gyver/internal/config"
	"gyver/internal/db/dbtest"
	"gyver/internal/jobs"
	"gyver/internal/pipeline"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

// TestTus_RejectsXLS checks the pre-create hook: an .xls filename is turned
// down before any byte is sent, with a message telling the user what to do.
func TestTus_RejectsXLS(t *testing.T) {
	e := echo.New()
	deps := pipeline.Deps{Cfg: config.Config{DataDir: t.TempDir()}}
	if err := Mount(e, deps); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(e)
	defer ts.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/uploads/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Upload-Length", "10")
	req.Header.Set("Upload-Metadata", "filename YS54bHM=") // "a.xls"
	req.Header.Set("Tus-Resumable", "1.0.0")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body: %s)", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "save as .xlsx") {
		t.Fatalf("body %q does not mention %q", body, "save as .xlsx")
	}
}

// TestTus_FinishCreatesImportOnce checks the pre-finish hook: the import job
// row is created once per tus upload, a second callback (the design's
// "repeated callback returns the same job") yields the same id and no second
// row, and a profile job is enqueued for it.
func TestTus_FinishCreatesImportOnce(t *testing.T) {
	d := dbtest.New(t)
	rc, err := jobs.New(d, jobs.Config{}) // insert-only client
	if err != nil {
		t.Fatal(err)
	}
	deps := pipeline.Deps{DB: d, River: rc, Cfg: config.Config{DataDir: t.TempDir()}}
	finish := preFinish(deps)

	tusFile := filepath.Join(t.TempDir(), "tus-file")
	if err := os.WriteFile(tusFile, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	event := handler.HookEvent{
		Context: context.Background(),
		Upload: handler.FileInfo{
			ID:   "testupload123",
			Size: 4,
			MetaData: handler.MetaData{
				"filename":            "a.xlsx",
				"posthog_distinct_id": "user-1",
				"posthog_session_id":  "session-1",
			},
			Storage: map[string]string{"Path": tusFile},
		},
	}

	resp1, err := finish(event)
	if err != nil {
		t.Fatalf("first finish: %v", err)
	}
	resp2, err := finish(event)
	if err != nil {
		t.Fatalf("second finish: %v", err)
	}

	id1 := resp1.Header["Gyver-Import-Id"]
	id2 := resp2.Header["Gyver-Import-Id"]
	if id1 == "" {
		t.Fatal("Gyver-Import-Id header missing on first finish")
	}
	if id1 != id2 {
		t.Fatalf("ids differ across callbacks: %q vs %q", id1, id2)
	}

	var one int
	if err := d.X.NewQuery(`SELECT count(*) FROM import_jobs`).Row(&one); err != nil {
		t.Fatal(err)
	}
	if one != 1 {
		t.Fatalf("import_jobs rows = %d, want 1", one)
	}
	var job struct {
		ID                uuid.UUID `db:"id"`
		StorageKey        string    `db:"storage_key"`
		FileName          string    `db:"file_name"`
		FileExt           string    `db:"file_ext"`
		FileSize          int64     `db:"file_size"`
		PosthogDistinctID *string   `db:"posthog_distinct_id"`
		PosthogSessionID  *string   `db:"posthog_session_id"`
	}
	if err := d.X.NewQuery(`SELECT id, storage_key, file_name, file_ext, file_size,
		posthog_distinct_id, posthog_session_id FROM import_jobs`).
		One(&job); err != nil {
		t.Fatal(err)
	}
	if job.ID.String() != id1 {
		t.Fatalf("import id = %s, want %s", job.ID, id1)
	}
	if job.StorageKey != tusFile {
		t.Fatalf("storage_key = %q, want the tus file path %q", job.StorageKey, tusFile)
	}
	if job.FileName != "a.xlsx" || job.FileExt != "xlsx" || job.FileSize != 4 {
		t.Fatalf("file fields wrong: %+v", job)
	}
	if job.PosthogDistinctID == nil || *job.PosthogDistinctID != "user-1" ||
		job.PosthogSessionID == nil || *job.PosthogSessionID != "session-1" {
		t.Fatalf("posthog ids not stored: %+v", job)
	}

	if err := d.X.NewQuery(`SELECT count(*) FROM river_job WHERE kind = 'profile'
		AND args->>'import_job_id' = {:id}`).
		Bind(dbx.Params{"id": job.ID.String()}).Row(&one); err != nil {
		t.Fatal(err)
	}
	if one != 1 {
		t.Fatalf("profile river jobs = %d, want 1", one)
	}
}

// TestTus_PreCreateValidation pins the pre-create hook's rules directly:
// metadata, extension and size limits, and the PostHog header capture.
func TestTus_PreCreateValidation(t *testing.T) {
	deps := pipeline.Deps{Cfg: config.Config{DataDir: t.TempDir(), UploadMaxBytes: 100}}
	create := preCreate(deps)

	hook := func(meta handler.MetaData, size int64, headers http.Header) handler.HookEvent {
		return handler.HookEvent{
			Context: context.Background(),
			Upload:  handler.FileInfo{Size: size, MetaData: meta},
			HTTPRequest: handler.HTTPRequest{
				Method: http.MethodPost,
				Header: headers,
			},
		}
	}

	// Missing filename metadata.
	_, _, err := create(hook(handler.MetaData{}, 10, nil))
	var tusErr handler.Error
	if !errAs(err, &tusErr) || tusErr.HTTPResponse.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing filename: want 400 error, got %v", err)
	}

	// Unsupported extension.
	_, _, err = create(hook(handler.MetaData{"filename": "a.txt"}, 10, nil))
	if !errAs(err, &tusErr) || tusErr.HTTPResponse.StatusCode != http.StatusBadRequest {
		t.Fatalf(".txt: want 400 error, got %v", err)
	}

	// .xls: the message tells the user to save as .xlsx.
	_, _, err = create(hook(handler.MetaData{"filename": "a.xls"}, 10, nil))
	if !errAs(err, &tusErr) || !strings.Contains(tusErr.Message, "save as .xlsx") {
		t.Fatalf(".xls: want %q in message, got %v", "save as .xlsx", err)
	}

	// Size above the limit.
	_, _, err = create(hook(handler.MetaData{"filename": "a.xlsx"}, 101, nil))
	if !errAs(err, &tusErr) || tusErr.HTTPResponse.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize: want 413 error, got %v", err)
	}

	// A good upload carries the user metadata and the PostHog headers.
	headers := http.Header{}
	headers.Set("X-PostHog-Distinct-Id", "user-1")
	headers.Set("X-PostHog-Session-Id", "session-1")
	_, changes, err := create(hook(handler.MetaData{"filename": "a.xlsx"}, 10, headers))
	if err != nil {
		t.Fatalf("valid create: %v", err)
	}
	if changes.MetaData["filename"] != "a.xlsx" {
		t.Fatalf("filename metadata lost: %v", changes.MetaData)
	}
	if changes.MetaData["posthog_distinct_id"] != "user-1" ||
		changes.MetaData["posthog_session_id"] != "session-1" {
		t.Fatalf("posthog headers not captured: %v", changes.MetaData)
	}
}

// TestTus_FullHandshake drives the whole tus protocol over the wire against
// the mounted Echo server: POST create → PATCH bytes → the pre-finish hook
// creates the import, and the response carries the Gyver-Import-Id header.
func TestTus_FullHandshake(t *testing.T) {
	d := dbtest.New(t)
	rc, err := jobs.New(d, jobs.Config{}) // insert-only client
	if err != nil {
		t.Fatal(err)
	}
	deps := pipeline.Deps{DB: d, River: rc, Cfg: config.Config{DataDir: t.TempDir()}}
	e := echo.New()
	if err := Mount(e, deps); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(e)
	defer ts.Close()

	// POST: create the upload.
	payload := []byte("fake,xlsx\n1,2\n")
	create, err := http.NewRequest(http.MethodPost, ts.URL+"/uploads/", nil)
	if err != nil {
		t.Fatal(err)
	}
	create.Header.Set("Tus-Resumable", "1.0.0")
	create.Header.Set("Upload-Length", strconv.Itoa(len(payload)))
	create.Header.Set("Upload-Metadata", "filename YS54bHN4") // "a.xlsx"
	resp, err := ts.Client().Do(create)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, want 201 (body: %s)", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Tus-Resumable"); got != "1.0.0" {
		t.Fatalf("create Tus-Resumable = %q, want 1.0.0", got)
	}
	location := resp.Header.Get("Location")
	if location == "" {
		t.Fatal("create response has no Location header")
	}

	// PATCH: send the bytes; the last byte finishes the upload.
	patch, err := http.NewRequest(http.MethodPatch, absURL(ts.URL, location), bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	patch.Header.Set("Tus-Resumable", "1.0.0")
	patch.Header.Set("Upload-Offset", "0")
	patch.Header.Set("Content-Type", "application/offset+octet-stream")
	resp2, err := ts.Client().Do(patch)
	if err != nil {
		t.Fatal(err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNoContent {
		t.Fatalf("patch status = %d, want 204 (body: %s)", resp2.StatusCode, body2)
	}
	importID := resp2.Header.Get("Gyver-Import-Id")
	if importID == "" {
		t.Fatal("patch response has no Gyver-Import-Id header")
	}
	if got := resp2.Header.Get("Upload-Offset"); got != strconv.Itoa(len(payload)) {
		t.Fatalf("patch Upload-Offset = %q, want %d", got, len(payload))
	}

	// The finish hook created exactly one import for this upload.
	tusID := location[strings.LastIndex(location, "/")+1:]
	var job struct {
		ID         uuid.UUID `db:"id"`
		UploadID   string    `db:"upload_id"`
		StorageKey string    `db:"storage_key"`
		FileSize   int64     `db:"file_size"`
	}
	if err := d.X.NewQuery(`SELECT id, upload_id, storage_key, file_size FROM import_jobs`).
		One(&job); err != nil {
		t.Fatalf("import_jobs: %v", err)
	}
	if job.ID.String() != importID {
		t.Fatalf("import id = %s, want the header value %s", job.ID, importID)
	}
	if job.UploadID != tusID {
		t.Fatalf("upload_id = %q, want %q", job.UploadID, tusID)
	}
	if job.FileSize != int64(len(payload)) {
		t.Fatalf("file_size = %d, want %d", job.FileSize, len(payload))
	}
	if _, err := os.Stat(job.StorageKey); err != nil {
		t.Fatalf("tus file %q not on disk: %v", job.StorageKey, err)
	}
}

// absURL resolves a possibly relative Location against the test server root.
func absURL(base, location string) string {
	if strings.HasPrefix(location, "http://") || strings.HasPrefix(location, "https://") {
		return location
	}
	return base + location
}

func errAs(err error, target *handler.Error) bool {
	if e, ok := err.(handler.Error); ok {
		*target = e
		return true
	}
	return false
}
