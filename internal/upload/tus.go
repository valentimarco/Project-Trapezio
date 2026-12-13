// The resumable upload stage (design doc, Stage 0): the tusd handler mounted
// in Echo at /uploads with a filestore and filelocker under {DataDir}/uploads.
// The pre-create hook validates the file before any byte is sent and carries
// the PostHog ids along in the upload metadata; the pre-finish hook creates
// the import_jobs row and enqueues the profile job in one transaction, and
// returns the import id in the Gyver-Import-Id header.
package upload

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/pocketbase/dbx"
	"github.com/tus/tusd/v2/pkg/filelocker"
	"github.com/tus/tusd/v2/pkg/filestore"
	"github.com/tus/tusd/v2/pkg/handler"

	"gyver/internal/db"
	"gyver/internal/pipeline"
)

// basePath is the URL path the tus protocol lives under.
const basePath = "/uploads"

// Mount builds the tusd handler and registers it on e for /uploads and
// /uploads/*, any method (POST, HEAD, PATCH, OPTIONS, GET, DELETE).
func Mount(e *echo.Echo, d pipeline.Deps) error {
	h, err := newHandler(d)
	if err != nil {
		return fmt.Errorf("upload: build tus handler: %w", err)
	}
	// The tusd handler expects the base path stripped off the request path
	// ("/" for upload creation, "/<id>" for an upload resource).
	stripped := http.StripPrefix(basePath, h)
	e.Any(basePath, echo.WrapHandler(stripped))
	e.Any(basePath+"/*", echo.WrapHandler(stripped))
	return nil
}

// newHandler builds the routed tusd handler on a filestore and filelocker
// under {DataDir}/uploads.
func newHandler(d pipeline.Deps) (http.Handler, error) {
	dir := filepath.Join(d.Cfg.DataDir, "uploads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("upload: create store dir: %w", err)
	}
	// The filelocker does not create its directory (its docs leave that to
	// the caller); without it every locked request (HEAD, PATCH, …) fails
	// with fs.ErrNotExist, which the locker reports as upload-not-found.
	if err := os.MkdirAll(filepath.Join(dir, "locks"), 0o755); err != nil {
		return nil, fmt.Errorf("upload: create locker dir: %w", err)
	}

	store := filestore.New(dir)
	locker := filelocker.New(filepath.Join(dir, "locks"))
	composer := handler.NewStoreComposer()
	store.UseIn(composer)
	locker.UseIn(composer)

	h, err := handler.NewHandler(handler.Config{
		StoreComposer:             composer,
		BasePath:                  basePath + "/",
		MaxSize:                   d.Cfg.UploadMaxBytes,
		PreUploadCreateCallback:   preCreate(d),
		PreFinishResponseCallback: preFinish(d),
		// Echo's CORS middleware answers preflights and exposes the tus
		// headers; a second CORS layer would duplicate them.
		Cors: &handler.CorsConfig{Disable: true},
	})
	if err != nil {
		return nil, err
	}
	return h, nil
}

// preCreate validates the upload before any byte is sent and stores the
// PostHog ids of the requesting user in the upload's metadata.
func preCreate(d pipeline.Deps) func(handler.HookEvent) (handler.HTTPResponse, handler.FileInfoChanges, error) {
	return func(hook handler.HookEvent) (handler.HTTPResponse, handler.FileInfoChanges, error) {
		name := hook.Upload.MetaData["filename"]
		if name == "" {
			return handler.HTTPResponse{}, handler.FileInfoChanges{},
				handler.NewError("ERR_MISSING_FILENAME",
					`the Upload-Metadata must include a "filename" entry`, http.StatusBadRequest)
		}
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
		if ext == "xls" {
			return handler.HTTPResponse{}, handler.FileInfoChanges{},
				handler.NewError("ERR_UNSUPPORTED_EXT",
					"the old .xls format is not supported: save as .xlsx and upload again",
					http.StatusBadRequest)
		}
		if ext != "xlsx" && ext != "xlsm" && ext != "csv" {
			return handler.HTTPResponse{}, handler.FileInfoChanges{},
				handler.NewError("ERR_UNSUPPORTED_EXT",
					fmt.Sprintf(".%s files are not supported: use xlsx, xlsm or csv", ext),
					http.StatusBadRequest)
		}
		if d.Cfg.UploadMaxBytes > 0 && hook.Upload.Size > d.Cfg.UploadMaxBytes {
			return handler.HTTPResponse{}, handler.FileInfoChanges{},
				handler.NewError("ERR_UPLOAD_TOO_LARGE",
					fmt.Sprintf("the file is larger than the %d byte limit", d.Cfg.UploadMaxBytes),
					http.StatusRequestEntityTooLarge)
		}

		// MetaData non-nil replaces the user metadata wholesale, so keep the
		// user's entries and add ours.
		meta := handler.MetaData{}
		for k, v := range hook.Upload.MetaData {
			meta[k] = v
		}
		if v := hook.HTTPRequest.Header.Get("X-PostHog-Distinct-Id"); v != "" {
			meta["posthog_distinct_id"] = v
		}
		if v := hook.HTTPRequest.Header.Get("X-PostHog-Session-Id"); v != "" {
			meta["posthog_session_id"] = v
		}
		// tus clients cannot send arbitrary headers on every call, so the
		// key rides the metadata from here on (header on create, then
		// Upload-Metadata).
		if v := hook.HTTPRequest.Header.Get("Idempotency-Key"); v != "" {
			meta["idempotency_key"] = v
		}
		return handler.HTTPResponse{}, handler.FileInfoChanges{MetaData: meta}, nil
	}
}

// preFinish creates the import_jobs row and enqueues the profile job in one
// transaction when the last byte arrives. A repeated callback for the same
// tus upload (the client lost the response) returns the same import id.
func preFinish(d pipeline.Deps) func(handler.HookEvent) (handler.HTTPResponse, error) {
	return func(hook handler.HookEvent) (handler.HTTPResponse, error) {
		if hook.Upload.IsPartial {
			// A partial upload of a concatenation is not a file yet; only
			// the final upload becomes an import.
			return handler.HTTPResponse{}, nil
		}

		ctx := hook.Context
		if ctx == nil {
			ctx = context.Background()
		}

		name := hook.Upload.MetaData["filename"]
		if name == "" {
			name = hook.Upload.ID // the pre-create hook always sent one
		}
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
		storageKey := hook.Upload.Storage["Path"]
		if storageKey == "" {
			return handler.HTTPResponse{}, errors.New("upload: the store did not report the file path")
		}

		key := hook.Upload.MetaData["idempotency_key"]

		var distinct, session any
		if v := hook.Upload.MetaData["posthog_distinct_id"]; v != "" {
			distinct = v
		}
		if v := hook.Upload.MetaData["posthog_session_id"]; v != "" {
			session = v
		}

		var importID uuid.UUID
		err := d.DB.WithTx(ctx, func(tx *db.Tx) error {
			// An Idempotency-Key the client already used on a live import
			// returns that import (and no new profile job): the key is the
			// client's "this upload is the same attempt" promise.
			if key != "" {
				err := tx.X.NewQuery(`SELECT id FROM import_jobs
					WHERE idempotency_key = {:k} AND status NOT IN ('failed', 'cancelled')`).
					Bind(dbx.Params{"k": key}).WithContext(ctx).Row(&importID)
				if err == nil {
					return nil
				}
				if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			err := tx.X.NewQuery(`INSERT INTO import_jobs
				(upload_id, storage_key, file_name, file_ext, file_size,
				 posthog_distinct_id, posthog_session_id, idempotency_key)
				VALUES ({:upload}, {:skey}, {:name}, {:ext}, {:size}, {:distinct}, {:session}, nullif({:ikey}, ''))
				ON CONFLICT (upload_id) DO NOTHING
				RETURNING id`).
				Bind(dbx.Params{
					"upload":   hook.Upload.ID,
					"skey":     storageKey,
					"name":     name,
					"ext":      ext,
					"size":     hook.Upload.Size,
					"distinct": distinct,
					"session":  session,
					"ikey":     key,
				}).WithContext(ctx).Row(&importID)
			if errors.Is(err, sql.ErrNoRows) {
				// The upload was seen before: return its existing import.
				return tx.X.NewQuery(`SELECT id FROM import_jobs WHERE upload_id = {:upload}`).
					Bind(dbx.Params{"upload": hook.Upload.ID}).WithContext(ctx).Row(&importID)
			}
			if err != nil {
				return err
			}
			if d.River == nil {
				return errors.New("upload: River client not set")
			}
			_, err = d.River.InsertTx(ctx, tx.SQL, pipeline.ProfileArgs{ImportJobID: importID}, nil)
			return err
		})
		if err != nil {
			return handler.HTTPResponse{}, fmt.Errorf("upload: create import for %s: %w", hook.Upload.ID, err)
		}

		return handler.HTTPResponse{Header: handler.HTTPHeader{
			"Gyver-Import-Id": importID.String(),
		}}, nil
	}
}
