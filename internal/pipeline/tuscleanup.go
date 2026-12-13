package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/riverqueue/river"
)

// TusCleanupInterval is how often the tus-cleanup job runs (hourly).
const TusCleanupInterval = time.Hour

// tusStaleAfter is how long an unfinished upload may sit without progress
// before the cleanup removes it (design: 24 h, my call).
const tusStaleAfter = 24 * time.Hour

// tusFileInfo is the part of the .info JSON tusd v2's filestore writes that
// the cleanup needs. handler.FileInfo has no json tags, so the keys are the
// Go field names: {"ID":…,"Size":…,"SizeIsDeferred":…,"Offset":…,
// "MetaData":{…},"IsPartial":…,"IsFinal":…,"PartialUploads":[…],
// "Storage":{"Type":"filestore","Path":"<dir>/<id>","InfoPath":"<dir>/<id>.info"}}.
type tusFileInfo struct {
	ID     string
	Size   int64
	Offset int64
	// Storage names the data file ("Path") and the .info sidecar
	// ("InfoPath") under the uploads dir. The key set is the tusd
	// library's file-store shape, not ours — it mirrors their JSON sidecar.
	Storage map[string]string
}

type tusCleanupWorker struct {
	river.WorkerDefaults[TusCleanupArgs]
	deps *Deps
}

func (w tusCleanupWorker) Work(ctx context.Context, _ *river.Job[TusCleanupArgs]) error {
	return w.deps.tusCleanupRun(ctx)
}

// tusCleanupRun removes abandoned partial tus uploads: unfinished uploads
// (Offset < Size in their .info file) with no progress for 24 h. An upload
// being written right now has a fresh data-file mtime, and tusd's filelocker
// leaves a `locks/{id}.lock` file while a request runs — both are skipped, as
// is any upload a live import row still references. Finished uploads are never
// touched: their file is the import's source file until the profile stage or
// a delete removes it.
func (deps *Deps) tusCleanupRun(ctx context.Context) error {
	dir := filepath.Join(deps.Cfg.DataDir, "uploads")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // no uploads dir: nothing to clean
		}
		return fmt.Errorf("importer: tus cleanup: read %s: %w", dir, err)
	}

	// Upload ids a live import still references are never touched.
	live := map[string]bool{}
	var ids []struct {
		UploadID string `db:"upload_id"`
	}
	if deps.DB != nil {
		if err := deps.DB.X.NewQuery(`SELECT upload_id FROM import_jobs`).WithContext(ctx).All(&ids); err != nil {
			return fmt.Errorf("importer: tus cleanup: list upload ids: %w", err)
		}
		for _, r := range ids {
			live[r.UploadID] = true
		}
	}

	now := time.Now()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".info") {
			continue
		}
		id := strings.TrimSuffix(name, ".info")
		infoPath := filepath.Join(dir, name)

		// A lock file means a request is working on the upload right now.
		// tusd's filelocker writes {id}.lock in the locks dir
		// (filelocker.NewLock: name := id + ".lock").
		if _, err := os.Stat(filepath.Join(dir, "locks", id+".lock")); err == nil {
			continue
		}
		if live[id] {
			continue
		}

		raw, err := os.ReadFile(infoPath)
		if err != nil {
			// Gone already, or unreadable: never delete blindly, retry next
			// hour.
			if !os.IsNotExist(err) {
				slog.WarnContext(ctx, "importer: tus cleanup: read info file", "path", infoPath, "err", err)
			}
			continue
		}
		var info tusFileInfo
		if err := json.Unmarshal(raw, &info); err != nil {
			slog.WarnContext(ctx, "importer: tus cleanup: parse info file", "path", infoPath, "err", err)
			continue
		}
		if info.Offset >= info.Size && info.Size >= 0 {
			continue // finished upload: its file belongs to an import
		}

		// The data file's mtime is the progress clock: every PATCH touches
		// it, and the .info's mtime moves with the offset writes.
		binPath := filepath.Join(dir, id)
		if p := info.Storage["Path"]; p != "" && filepath.Dir(p) == dir {
			binPath = p
		}
		age := tusStaleAge(now, infoPath, binPath)
		if age < tusStaleAfter {
			continue
		}

		for _, p := range []string{binPath, infoPath} {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				slog.WarnContext(ctx, "importer: tus cleanup: remove", "path", p, "err", err)
			}
		}
		slog.InfoContext(ctx, "importer: tus cleanup: removed abandoned upload",
			"id", id, "idle", age.Round(time.Second))
	}
	return nil
}

// tusStaleAge returns how long ago the most recently touched of the two
// upload files changed.
func tusStaleAge(now time.Time, infoPath, binPath string) time.Duration {
	age := now
	for _, p := range []string{infoPath, binPath} {
		if st, err := os.Stat(p); err == nil && st.ModTime().Before(age) {
			age = st.ModTime()
		}
	}
	return now.Sub(age)
}
