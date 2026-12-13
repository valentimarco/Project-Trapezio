// The split stage (design doc, Stage 2): stream every records/continuation
// sheet once, write one gzipped CSV chunk per CHUNK_ROWS data rows (raw values
// only, blank rows skipped), insert an import_chunks row per chunk, and in one
// final transaction set total_chunks, move the import to processing, enqueue
// one ProcessChunk job per chunk and complete the split job itself.
//
// Resume is restart: a retry deletes this import's chunk rows and chunk files
// and starts over — splitting is cheap compared to processing.
package pipeline

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/pipeline/plan"
	"gyver/internal/pipeline/reader"
	"gyver/internal/storage"
	"gyver/internal/telemetry"
)

// StageSplit is the FailTerminal stage name of the split job.
const StageSplit = "split"

// defaultChunkRows matches config.Config.ChunkRows's env default; a zero value
// (a Config built in tests without parsing the env) falls back to it.
const defaultChunkRows = 5000

// heartbeatEveryRows is how often a long split touches updated_at.
const heartbeatEveryRows = 10000

// SplitDeps is what the split stage needs. The River-facing steps (the chunk job
// inserts and the completion of the split job itself) are functions so RunSplit
// stays testable without a River client: production builds them over
// river.Client InsertManyTx / JobCompleteTx, tests record.
type SplitDeps struct {
	DB       *db.DB
	Store    storage.Storage
	Tel      *telemetry.Client
	Cfg      config.Config
	Pipeline Config

	// CancelJobs cancels the import's outstanding River jobs in the same
	// transaction as a terminal failure (importer.CancelImportJobs).
	CancelJobs CancelJobs
	// EnqueueChunks inserts one ProcessChunkArgs job per chunk in the caller's
	// transaction (River InsertManyTx).
	EnqueueChunks func(ctx context.Context, tx *db.Tx, chunks []ProcessChunkArgs) error
	// EnqueueResolve inserts the ResolveArgs job — the empty-import shortcut
	// (no chunks at all) uses it instead of waiting forever in processing.
	EnqueueResolve func(ctx context.Context, tx *db.Tx, importJobID uuid.UUID) error
	// Complete completes the split job itself (river.JobCompleteTx).
	Complete func(ctx context.Context, tx *db.Tx) error
	// IsFinalAttempt is true when the job is on its last attempt: a failure
	// then ends the stage through FailTerminal instead of retrying
	// (River retries every earlier failure).
	IsFinalAttempt bool
}

// sourceFile is what the stage needs to open the workbook.
type sourceFile struct {
	StorageKey string `db:"storage_key"`
	FileExt    string `db:"file_ext"`
}

// sheetRow is one import_sheets row the stage works on.
type sheetRow struct {
	ID             uuid.UUID            `db:"id"`
	SheetIndex     int                  `db:"sheet_index"`
	SheetName      string               `db:"sheet_name"`
	Role           string               `db:"role"`
	HeaderRow      *int                 `db:"header_row"`
	ContinuationOf *uuid.UUID           `db:"continuation_of"`
	Plan           db.JSONB[plan.Sheet] `db:"plan"`
	ParentID       *uuid.UUID           `db:"parent_id"`
	ParentPlan     db.JSONB[plan.Sheet] `db:"parent_plan"`
}

// effectivePlan returns the plan the sheet's rows are cut with: a continuation
// sheet shares its parent's plan (columns and defaults); anything else uses
// its own. A continuation without a resolvable parent falls back to its own
// plan (confirm only warns about that).
func (s sheetRow) effectivePlan() plan.Sheet {
	if s.Role == string(plan.RoleContinuation) && s.ParentID != nil {
		return s.ParentPlan.V
	}
	return s.Plan.V
}

func (s sheetRow) headerRow() int {
	if s.HeaderRow == nil {
		return 0
	}
	return *s.HeaderRow
}

// chunkRows is the configured chunk size, defaulting like the env var does.
func chunkRows(cfg config.Config) int {
	if cfg.ChunkRows > 0 {
		return cfg.ChunkRows
	}
	return defaultChunkRows
}

// RunSplit drives one import through the split stage. It returns nil once the
// import moved on or the stage failed terminally; a returned error means the
// bookkeeping itself failed (River retries it).
func RunSplit(ctx context.Context, deps SplitDeps, importJobID uuid.UUID) error {
	// 1. The import must still be splitting. A retry after the final
	// transaction committed (import already processing) or a cancel lands
	// here: nothing to do, nothing to touch — in particular the chunk rows
	// and files of a finished split must survive a post-commit retry.
	status, err := splitStatusOf(ctx, deps.DB, importJobID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // the import is gone
	}
	if err != nil {
		return err
	}
	if status != string(StatusSplitting) {
		return nil
	}

	// 2. Load the job's source file and the sheets (records/continuation
	// only) with their parents' plans.
	src, err := loadSource(ctx, deps.DB, importJobID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // the import is gone
	}
	if err != nil {
		return err
	}
	sheets, err := loadSheets(ctx, deps.DB, importJobID)
	if err != nil {
		return err
	}

	// 3. Resume = restart: drop this import's chunks and chunk files first,
	// so a retry can never mix half of an old split with half of a new one.
	if err := resetChunks(ctx, deps, importJobID); err != nil {
		return deps.fail(ctx, importJobID, err)
	}

	// 4. Stream the sheets into chunk files. The source is read straight
	// from storage_key: for xlsx/xlsm uploads that is the tus filestore's
	// ABSOLUTE path (upload.Mount stores hook.Upload.Storage["Path"]), never
	// a storage key — the profile stage opens it the same way (os.Open on
	// storage_key), and storage.Local.resolve would reject an absolute key.
	// Chunk files, by contrast, are storage keys (imports/{id}/chunks/...)
	// and stay behind Store.
	chunks, err := deps.writeChunks(ctx, importJobID, src.StorageKey, src.FileExt, sheets, chunkRows(deps.Cfg))
	if err != nil {
		return deps.fail(ctx, importJobID, err)
	}

	// 5. One final transaction: total_chunks, splitting → processing, one
	// ProcessChunk job per chunk, complete the split job. The CAS makes a
	// cancel or a concurrent move-on a clean exit (nothing enqueued).
	err = deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		var matched int
		err := tx.X.NewQuery(`UPDATE import_jobs SET total_chunks = {:n}
			WHERE id = {:id}::uuid AND status = 'splitting' RETURNING 1`).
			Bind(dbx.Params{"n": len(chunks), "id": importJobID}).WithContext(ctx).Row(&matched)
		if errors.Is(err, sql.ErrNoRows) {
			return errDone
		}
		if err != nil {
			return fmt.Errorf("split: set total_chunks: %w", err)
		}
		if err := Transition(ctx, tx, importJobID,
			[]Status{StatusSplitting}, StatusProcessing); err != nil {
			return fmt.Errorf("split: enter processing: %w", err)
		}
		if len(chunks) > 0 {
			if deps.EnqueueChunks == nil {
				return errors.New("split: no chunk enqueue configured")
			}
			if err := deps.EnqueueChunks(ctx, tx, chunks); err != nil {
				return fmt.Errorf("split: enqueue chunk jobs: %w", err)
			}
		} else {
			// No chunks at all: nothing would ever finish the processing
			// stage, so hand the import straight to resolve.
			if err := Transition(ctx, tx, importJobID,
				[]Status{StatusProcessing}, StatusResolving); err != nil {
				return fmt.Errorf("split: empty import, enter resolving: %w", err)
			}
			if deps.EnqueueResolve == nil {
				return errors.New("split: no resolve enqueue configured")
			}
			if err := deps.EnqueueResolve(ctx, tx, importJobID); err != nil {
				return fmt.Errorf("split: enqueue resolve job: %w", err)
			}
		}
		if deps.Complete != nil {
			if err := deps.Complete(ctx, tx); err != nil {
				return fmt.Errorf("split: complete split job: %w", err)
			}
		}
		return nil
	})
	if errors.Is(err, errDone) {
		return nil
	}
	if err != nil {
		return deps.fail(ctx, importJobID, err)
	}
	return nil
}

// errDone ends the final transaction as a clean exit: the import left
// 'splitting' while the chunks were being written.
var errDone = errors.New("split: import left the splitting state")

func splitStatusOf(ctx context.Context, d *db.DB, id uuid.UUID) (string, error) {
	var status string
	err := d.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("split: load import %s: %w", id, err)
	}
	return status, err
}

func loadSource(ctx context.Context, d *db.DB, id uuid.UUID) (sourceFile, error) {
	var src sourceFile
	err := d.X.NewQuery(`SELECT storage_key, file_ext FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).One(&src)
	if err != nil {
		return sourceFile{}, fmt.Errorf("split: load source of %s: %w", id, err)
	}
	return src, nil
}

func loadSheets(ctx context.Context, d *db.DB, id uuid.UUID) ([]sheetRow, error) {
	var rows []sheetRow
	err := d.X.NewQuery(`SELECT s.id, s.sheet_index, s.sheet_name, s.role::text AS role,
		s.header_row, s.continuation_of, s.plan, p.id AS parent_id, p.plan AS parent_plan
		FROM import_sheets s
		LEFT JOIN import_sheets p ON p.id = s.continuation_of
		WHERE s.import_job_id = {:id}::uuid AND s.role::text IN ('records', 'continuation')
		ORDER BY s.sheet_index`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).All(&rows)
	if err != nil {
		return nil, fmt.Errorf("split: load sheets of %s: %w", id, err)
	}
	return rows, nil
}

// resetChunks drops the import's chunk rows (their staged rows cascade) and
// chunk files. Both sides are idempotent, so a crash in between is healed by
// the next attempt.
func resetChunks(ctx context.Context, deps SplitDeps, id uuid.UUID) error {
	if _, err := deps.DB.X.NewQuery(`DELETE FROM import_chunks WHERE import_job_id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Execute(); err != nil {
		return fmt.Errorf("split: delete chunks of %s: %w", id, err)
	}
	if err := deps.Store.DeletePrefix(ctx, "imports/"+id.String()+"/chunks/"); err != nil {
		return fmt.Errorf("split: delete chunk files of %s: %w", id, err)
	}
	return nil
}

// writeChunks streams every sheet into chunk files, inserting one
// import_chunks row per file, and returns the ProcessChunkArgs to enqueue.
func (deps SplitDeps) writeChunks(ctx context.Context, importJobID uuid.UUID, srcPath, fileExt string, sheets []sheetRow, size int) ([]ProcessChunkArgs, error) {
	wb, err := reader.Open(srcPath, fileExt)
	if err != nil {
		return nil, fmt.Errorf("split: open workbook: %w", err)
	}
	defer wb.Close()

	var (
		out      []ProcessChunkArgs
		beats    int
		beatDead bool
	)

	for _, s := range sheets {
		p := s.effectivePlan()
		kept := keptColumns(p)
		if len(kept) == 0 {
			continue
		}

		rows, err := wb.Rows(s.SheetName)
		if err != nil {
			return nil, fmt.Errorf("split: rows of sheet %q: %w", s.SheetName, err)
		}

		// A chunk accumulates in memory (bounded by `size` rows), then lands
		// in storage, then its import_chunks row is inserted. Every chunk
		// file starts with its own header line.
		chunkIndex := 0
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		cw := csv.NewWriter(gw)
		rowsInChunk := 0
		firstRow, lastRow := 0, 0

		// Header record: __row, then the kept column indexes. Chunk-side
		// parsing maps positions back through these.
		header := make([]string, 0, len(kept)+1)
		header = append(header, "__row")
		for _, c := range kept {
			header = append(header, "c"+strconv.Itoa(c.Index))
		}

		startChunk := func() error {
			if err := cw.Write(header); err != nil {
				return err
			}
			return nil
		}
		if err := startChunk(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("split: write header of sheet %q: %w", s.SheetName, err)
		}

		flush := func() error {
			if rowsInChunk == 0 {
				return nil
			}
			cw.Flush()
			if err := cw.Error(); err != nil {
				return err
			}
			if err := gw.Close(); err != nil {
				return err
			}
			key := fmt.Sprintf("imports/%s/chunks/%d/%d.csv.gz", importJobID, s.SheetIndex, chunkIndex)
			if _, err := deps.Store.Put(ctx, key, &buf); err != nil {
				return fmt.Errorf("split: put %s: %w", key, err)
			}
			var chunkID uuid.UUID
			if err := deps.DB.X.NewQuery(`INSERT INTO import_chunks
				(import_job_id, import_sheet_id, chunk_index, first_row, last_row, storage_key)
				VALUES ({:job}::uuid, {:sheet}::uuid, {:idx}, {:first}, {:last}, {:key})
				RETURNING id`).
				Bind(dbx.Params{
					"job":   importJobID,
					"sheet": s.ID,
					"idx":   chunkIndex,
					"first": firstRow,
					"last":  lastRow,
					"key":   key,
				}).WithContext(ctx).Row(&chunkID); err != nil {
				return fmt.Errorf("split: insert chunk row: %w", err)
			}
			out = append(out, ProcessChunkArgs{
				ImportJobID: importJobID,
				SheetIndex:  s.SheetIndex,
				ChunkIndex:  chunkIndex,
				ChunkID:     chunkID,
			})
			chunkIndex++
			buf = bytes.Buffer{}
			gw = gzip.NewWriter(&buf)
			cw = csv.NewWriter(gw)
			rowsInChunk = 0
			return startChunk()
		}

		rowNum := 0
		for rows.Next() {
			rowNum++ // one iteration == one spreadsheet row (see the reader)
			values, err := rows.Values()
			if err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("split: read row %d of sheet %q: %w", rowNum, s.SheetName, err)
			}
			if rowNum <= s.headerRow() {
				continue
			}
			if blankRow(values) {
				continue
			}
			record := make([]string, 0, len(kept)+1)
			record = append(record, strconv.Itoa(rowNum))
			for _, c := range kept {
				if c.Index < len(values) {
					record = append(record, values[c.Index])
				} else {
					record = append(record, "")
				}
			}
			if err := cw.Write(record); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("split: write row %d of sheet %q: %w", rowNum, s.SheetName, err)
			}
			if rowsInChunk == 0 {
				firstRow = rowNum
			}
			rowsInChunk++
			lastRow = rowNum
			beats++
			if beats%heartbeatEveryRows == 0 && !beatDead {
				if err := Heartbeat(ctx, deps.DB, importJobID); err != nil {
					// A lost heartbeat must not fail a healthy split; the
					// watchdog only acts after 30 silent minutes.
					beatDead = true
					slog.WarnContext(ctx, "split: heartbeat failed",
						"import_job_id", importJobID, "err", err)
				}
			}
			if rowsInChunk == size {
				if err := flush(); err != nil {
					_ = rows.Close()
					return nil, err
				}
			}
		}
		// The reader's contract: one more Values after the last Next reports
		// a mid-file CSV error.
		if _, err := rows.Values(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("split: sheet %q: %w", s.SheetName, err)
		}
		if err := flush(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("split: close rows of sheet %q: %w", s.SheetName, err)
		}
	}
	return out, nil
}

// keptColumns returns the plan's columns the chunk files carry: every mapped
// target (extra included), in column order. Ignore and pruned columns are
// dropped here, which turns a 1,000-column sheet into the ~15–40 that matter.
func keptColumns(p plan.Sheet) []plan.Column {
	kept := make([]plan.Column, 0, len(p.Columns))
	for _, c := range p.Columns {
		if c.Target == plan.Ignore {
			continue
		}
		kept = append(kept, c)
	}
	// The plan is validated (Validate drops out-of-range columns), but the
	// chunk header must be ascending whatever the plan's order is.
	for i := 1; i < len(kept); i++ {
		for j := i; j > 0 && kept[j].Index < kept[j-1].Index; j-- {
			kept[j], kept[j-1] = kept[j-1], kept[j]
		}
	}
	return kept
}

// blankRow reports a row where every cell is empty.
func blankRow(values []string) bool {
	for _, v := range values {
		if v != "" {
			return false
		}
	}
	return true
}

// fail applies the terminal rule (failed + notification + cancel outstanding
// jobs) on the job's FINAL attempt and reports nil so River does not retry a
// finished failure; on an earlier attempt the raw error goes back to River for
// the retry. A cancelled context never terminal-fails the import: the
// bookkeeping runs on a detached context so a shutdown-time error still writes
// its state.
func (deps SplitDeps) fail(ctx context.Context, id uuid.UUID, cause error) error {
	if !deps.IsFinalAttempt {
		return cause
	}
	if errors.Is(cause, context.Canceled) {
		ctx = context.WithoutCancel(ctx)
	}
	err := deps.DB.WithTx(ctx, func(tx *db.Tx) error {
		return FailTerminal(ctx, tx, id, StageSplit, cause, deps.CancelJobs, deps.failCapture())
	})
	if err != nil {
		return fmt.Errorf("split: terminal failure for %s: %w", id, err)
	}
	return nil
}

// failCapture is the optional import_failed capture handed to FailTerminal
// (nil without a telemetry client).
func (deps SplitDeps) failCapture() Capture {
	if deps.Tel == nil {
		return nil
	}
	return func(ctx context.Context, id uuid.UUID, stage string, cause error) {
		deps.Tel.Capture(ctx, "import_failed", map[string]any{
			"import_job_id": id.String(),
			"stage":         stage,
		})
	}
}
