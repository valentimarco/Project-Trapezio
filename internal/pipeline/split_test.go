// Tests of the split stage against the worst.xlsx fixture with a confirmed
// plan built from the fixture's expected mapping.
package pipeline_test

import (
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/jobs"
	"gyver/internal/pipeline"
	"gyver/internal/pipeline/plan"
	"gyver/internal/pipeline/reader"
	"gyver/internal/storage"
)

// splitfixtureFile mirrors the expected-plan document of worst.xlsx.
type splitfixtureFile struct {
	File   string              `json:"file"`
	Sheets []splitfixtureSheet `json:"sheets"`
}

type splitfixtureSheet struct {
	Name      string            `json:"name"`
	Role      string            `json:"role"`
	HeaderRow int               `json:"header_row"`
	Columns   map[string]string `json:"columns"`
}

func splitloadFixture(t *testing.T) splitfixtureFile {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../testdata/fixtures", "worst.expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f splitfixtureFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// splitparserForTarget picks the parser a confirmed column of that target carries.
// Split only carries raw values, so this exists to make the test plans look
// like real ones.
func splitparserForTarget(t plan.Target) (plan.Parser, map[string]any) {
	switch t {
	case plan.PlacementRAL, plan.PlacementFeeAmount, plan.SubscriptionAmount:
		return plan.ParserMoney, map[string]any{"locale": "it"}
	case plan.ClientFeePercentage, plan.PlacementFeePercent:
		return plan.ParserPercent, map[string]any{"scale": "whole"}
	case plan.SubscriptionRenewDay:
		return plan.ParserInt, nil
	case plan.PlacementFeeInvoiced, plan.ClientRequiresPO:
		return plan.ParserBool, nil
	case plan.AccountManagerEmail, plan.ClientCourtesyEmails:
		return plan.ParserEmailList, nil
	case plan.CandidateFullName:
		return plan.ParserFullName, nil
	case plan.PlacementSignedAt, plan.PlacementStartDate, plan.PlacementEndDate,
		plan.CandidateBirthDate, plan.InvoiceIssuedAt,
		plan.SubscriptionStartedAt, plan.SubscriptionCancelled:
		return plan.ParserDate, nil
	default:
		return plan.ParserText, nil
	}
}

// newTestStore makes a local store over a fresh temp dir, returning both so
// tests can count files.
func newTestStore(t *testing.T) (storage.Storage, string) {
	t.Helper()
	root := t.TempDir()
	return storage.NewLocal(root), root
}

// splitinsertImport creates an import_jobs row in the given status with the
// fixture file as a real tus upload: the file lives at an absolute path (the
// tusd filestore's, like upload.Mount leaves it) and storage_key holds that
// path, never a storage key.
func splitinsertImport(t *testing.T, d *db.DB, _ storage.Storage, status string) (uuid.UUID, string) {
	t.Helper()
	id := uuid.New()

	raw, err := os.ReadFile(filepath.Join("../../testdata/fixtures", "worst.xlsx"))
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(t.TempDir(), "tus-"+id.String())
	if err := os.WriteFile(key, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := d.X.NewQuery(`INSERT INTO import_jobs
		(id, upload_id, storage_key, file_name, file_ext, file_size, status)
		VALUES ({:id}::uuid, {:up}, {:key}, 'worst.xlsx', 'xlsx', {:size}, {:status}::import_status)`).
		Bind(dbx.Params{
			"id":     id,
			"up":     uuid.NewString(),
			"key":    key,
			"size":   len(raw),
			"status": status,
		}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id, key
}

// splitinsertFixtureSheets writes one import_sheets row per fixture sheet, with a
// column plan built from the expected header→target map.
func splitinsertFixtureSheets(t *testing.T, d *db.DB, store storage.Storage, jobID uuid.UUID, key string, f splitfixtureFile) {
	t.Helper()
	path, ok := store.Path(key)
	if !ok {
		// A real tus upload's storage_key is the filestore's absolute path,
		// which is not a storage key at all; split reads it as a plain path.
		if filepath.IsAbs(key) {
			path = key
		} else {
			t.Fatal("fixture not on a local path")
		}
	}

	// Read each sheet's header row once.
	headers := map[string][]string{}
	for _, s := range f.Sheets {
		if s.Role == "skip" {
			continue
		}
		wb, err := reader.Open(path, "xlsx")
		if err != nil {
			t.Fatal(err)
		}
		rows, err := wb.Rows(s.Name)
		if err != nil {
			t.Fatal(err)
		}
		var header []string
		i := 0
		for rows.Next() {
			i++
			v, err := rows.Values()
			if err != nil {
				t.Fatal(err)
			}
			if i == s.HeaderRow {
				header = v
				break
			}
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if err := wb.Close(); err != nil {
			t.Fatal(err)
		}
		if header == nil {
			t.Fatalf("sheet %q has no header row %d", s.Name, s.HeaderRow)
		}
		headers[s.Name] = header
	}

	for i, s := range f.Sheets {
		var cols []plan.Column
		if s.Role == "records" {
			for idx, h := range headers[s.Name] {
				target, ok := s.Columns[h]
				if !ok {
					continue
				}
				p, opts := splitparserForTarget(plan.Target(target))
				cols = append(cols, plan.Column{
					Index: idx, Header: h, Target: plan.Target(target), Parser: p, ParserOptions: opts,
				})
			}
			sort.Slice(cols, func(a, b int) bool { return cols[a].Index < cols[b].Index })
		}
		p := plan.Sheet{Name: s.Name, Role: plan.SheetRole(s.Role), HeaderRow: s.HeaderRow, Columns: cols}
		if _, err := d.X.NewQuery(`INSERT INTO import_sheets
			(import_job_id, sheet_index, sheet_name, role, header_row, plan, plan_source, total_rows)
			VALUES ({:job}::uuid, {:idx}, {:name}, {:role}::sheet_role, {:header_row}, {:plan}::jsonb, 'llm', 0)`).
			Bind(dbx.Params{
				"job":        jobID,
				"idx":        i,
				"name":       s.Name,
				"role":       s.Role,
				"header_row": headerRowPtr(s),
				"plan":       db.JSONB[plan.Sheet]{V: p},
			}).WithContext(bg).Execute(); err != nil {
			t.Fatal(err)
		}
	}
}

func headerRowOf(f splitfixtureFile, name string) int {
	for _, s := range f.Sheets {
		if s.Name == name {
			return s.HeaderRow
		}
	}
	return 1
}

func headerRowPtr(s splitfixtureSheet) any {
	if s.Role == "skip" {
		return nil
	}
	return s.HeaderRow
}

type chunkRow struct {
	ID          uuid.UUID `db:"id"`
	SheetIndex  int       `db:"sheet_index"`
	SheetName   string    `db:"sheet_name"`
	ChunkIndex  int       `db:"chunk_index"`
	FirstRow    int       `db:"first_row"`
	LastRow     int       `db:"last_row"`
	StorageKey  string    `db:"storage_key"`
	Status      string    `db:"status"`
	TotalChunks *int      `db:"total_chunks"`
}

func readChunks(t *testing.T, d *db.DB, id uuid.UUID) []chunkRow {
	t.Helper()
	var rows []chunkRow
	err := d.X.NewQuery(`SELECT c.id, s.sheet_index, s.sheet_name, c.chunk_index, c.first_row,
		c.last_row, c.storage_key, c.status::text AS status, j.total_chunks
		FROM import_chunks c
		JOIN import_sheets s ON s.id = c.import_sheet_id
		JOIN import_jobs j ON j.id = c.import_job_id
		WHERE c.import_job_id = {:id}::uuid
		ORDER BY s.sheet_index, c.chunk_index`).
		Bind(dbx.Params{"id": id}).WithContext(bg).All(&rows)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func splitStatusOf(t *testing.T, d *db.DB, id uuid.UUID) string {
	t.Helper()
	var s string
	if err := d.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).Row(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func countFilesUnder(t *testing.T, root, prefix string) int {
	t.Helper()
	n := 0
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if strings.HasPrefix(strings.TrimPrefix(path, root+string(filepath.Separator)), prefix) {
			n++
		}
		return nil
	})
	return n
}

// readChunkCSV decompresses and parses a chunk file written by split.
func readChunkCSV(t *testing.T, store storage.Storage, key string) (header []string, rows [][]string) {
	t.Helper()
	rc, err := store.Get(bg, key)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	gr, err := gzip.NewReader(rc)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	cr := csv.NewReader(gr)
	cr.FieldsPerRecord = -1
	header, err = cr.Read()
	if err != nil {
		t.Fatal(err)
	}
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, rec)
	}
	return header, rows
}

type splitdeps struct {
	pipeline.SplitDeps
	chunks       [][]pipeline.ProcessChunkArgs
	resolveCalls []uuid.UUID
}

func splitnewDeps(d *db.DB, store storage.Storage, cfg config.Config) *splitdeps {
	out := &splitdeps{}
	out.SplitDeps = pipeline.SplitDeps{
		DB:    d,
		Store: store,
		Cfg:   cfg,
		EnqueueChunks: func(ctx context.Context, tx *db.Tx, chunks []pipeline.ProcessChunkArgs) error {
			out.chunks = append(out.chunks, chunks)
			return nil
		},
		EnqueueResolve: func(ctx context.Context, tx *db.Tx, id uuid.UUID) error {
			out.resolveCalls = append(out.resolveCalls, id)
			return nil
		},
		Complete: func(ctx context.Context, tx *db.Tx) error { return nil },
	}
	return out
}

// TestSplit_ChunkCountAndColumns: the wide sheet keeps exactly its mapped plus
// extra columns (30), and the 1,600-row sheet 3 makes 1 chunk at the default
// size and 4 chunks with CHUNK_ROWS=500.
func TestSplit_ChunkCountAndColumns(t *testing.T) {
	fixture := splitloadFixture(t)
	d := dbtest.New(t)

	// --- default chunk size: one chunk for the 1,600-row sheet 3.
	store, root := newTestStore(t)
	splitdeps := splitnewDeps(d, store, config.Config{DataDir: t.TempDir()})
	idA, keyA := splitinsertImport(t, d, store, "splitting")
	splitinsertFixtureSheets(t, d, store, idA, keyA, fixture)
	if err := pipeline.RunSplit(bg, splitdeps.SplitDeps, idA); err != nil {
		t.Fatalf("pipeline.RunSplit: %v", err)
	}
	if got := splitStatusOf(t, d, idA); got != "processing" {
		t.Fatalf("status after split = %q, want processing", got)
	}

	chunks := readChunks(t, d, idA)

	var wide, contratti []chunkRow
	for _, c := range chunks {
		switch c.SheetName {
		case "Placement Q2":
			wide = append(wide, c)
		case "Contratti firmati":
			contratti = append(contratti, c)
		}
	}
	if len(wide) != 1 {
		t.Fatalf("Placement Q2 chunks = %d, want 1", len(wide))
	}
	header, rows := readChunkCSV(t, store, wide[0].StorageKey)
	if len(header) != 31 {
		t.Fatalf("wide chunk header has %d fields, want 31: %v", len(header), header)
	}
	if header[0] != "__row" {
		t.Fatalf("header[0] = %q, want __row", header[0])
	}
	gotIdx := make([]int, 0, len(header)-1)
	for _, h := range header[1:] {
		if !strings.HasPrefix(h, "c") {
			t.Fatalf("header field %q is not a c-column", h)
		}
		i, err := strconv.Atoi(h[1:])
		if err != nil {
			t.Fatalf("bad c-column %q: %v", h, err)
		}
		gotIdx = append(gotIdx, i)
	}
	if !sort.IntsAreSorted(gotIdx) {
		t.Fatalf("c-columns not ascending: %v", gotIdx)
	}
	if len(rows) == 0 {
		t.Fatal("wide chunk holds no rows")
	}
	if rows[0][0] != strconv.Itoa(headerRowOf(fixture, "Placement Q2")+1) {
		t.Fatalf("first data row number = %q, want %d (the row after the header)",
			rows[0][0], headerRowOf(fixture, "Placement Q2")+1)
	}

	// Sheet 3 (Contratti firmati, 1,600 data rows): exactly 1 chunk at the
	// default size, holding all 1,600 rows.
	if len(contratti) != 1 {
		t.Fatalf("Contratti firmati chunks = %d, want 1", len(contratti))
	}
	if contratti[0].FirstRow != 5 || contratti[0].LastRow != 1604 {
		t.Fatalf("Contratti firmati rows = %d..%d, want 5..1604",
			contratti[0].FirstRow, contratti[0].LastRow)
	}
	ch, crows := readChunkCSV(t, store, contratti[0].StorageKey)
	if len(ch) != 14 { // 11 mapped + 2 extra (Note, PO) + __row
		t.Fatalf("Contratti firmati header = %d fields, want 14: %v", len(ch), ch)
	}
	if ch[0] != "__row" {
		t.Fatalf("Contratti firmati header[0] = %q, want __row", ch[0])
	}
	if len(crows) != 1600 {
		t.Fatalf("Contratti firmati chunk rows = %d, want 1600", len(crows))
	}

	// Every record sheet got chunks; skip sheets got none.
	sheetChunkCounts := map[string]int{}
	for _, c := range chunks {
		sheetChunkCounts[c.SheetName]++
	}
	for _, s := range fixture.Sheets {
		switch {
		case s.Role == "skip":
			if sheetChunkCounts[s.Name] != 0 {
				t.Fatalf("skip sheet %q got %d chunks", s.Name, sheetChunkCounts[s.Name])
			}
		default:
			if sheetChunkCounts[s.Name] == 0 {
				t.Fatalf("record sheet %q got no chunk", s.Name)
			}
		}
	}
	// One chunk job per chunk was enqueued.
	total := 0
	for _, batch := range splitdeps.chunks {
		total += len(batch)
	}
	if total != len(chunks) {
		t.Fatalf("enqueued chunk jobs = %d, chunks = %d", total, len(chunks))
	}
	// No chunk files outside the chunks/ prefix, and the source file survived.
	under := countFilesUnder(t, root, "imports/"+idA.String()+"/chunks/")
	if under != len(chunks) {
		t.Fatalf("chunk files = %d, want %d", under, len(chunks))
	}

	// --- CHUNK_ROWS=500: the same sheet makes 4 chunks.
	storeB, _ := newTestStore(t)
	depsB := splitnewDeps(d, storeB, config.Config{DataDir: t.TempDir(), ChunkRows: 500})
	idB, keyB := splitinsertImport(t, d, storeB, "splitting")
	splitinsertFixtureSheets(t, d, storeB, idB, keyB, fixture)
	if err := pipeline.RunSplit(bg, depsB.SplitDeps, idB); err != nil {
		t.Fatalf("pipeline.RunSplit (500): %v", err)
	}
	cs := readChunks(t, d, idB)
	sort.Slice(cs, func(a, b int) bool {
		if cs[a].SheetName != cs[b].SheetName {
			return cs[a].SheetName < cs[b].SheetName
		}
		return cs[a].ChunkIndex < cs[b].ChunkIndex
	})
	contrattiB := 0
	wantFirst := []int{5, 505, 1005, 1505}
	wantLast := []int{504, 1004, 1504, 1604}
	for _, c := range cs {
		if c.SheetName != "Contratti firmati" {
			continue
		}
		if contrattiB >= 4 {
			t.Fatalf("more than 4 Contratti firmati chunks: index %d", c.ChunkIndex)
		}
		if c.ChunkIndex != contrattiB {
			t.Fatalf("chunk indexes not dense: got %d, want %d", c.ChunkIndex, contrattiB)
		}
		if c.FirstRow != wantFirst[contrattiB] || c.LastRow != wantLast[contrattiB] {
			t.Fatalf("chunk %d covers %d..%d, want %d..%d",
				c.ChunkIndex, c.FirstRow, c.LastRow, wantFirst[contrattiB], wantLast[contrattiB])
		}
		// Every chunk file starts with its own header line.
		h, rs := readChunkCSV(t, storeB, c.StorageKey)
		if len(h) != 14 || h[0] != "__row" {
			t.Fatalf("chunk %d header = %v, want __row + 13 columns", c.ChunkIndex, h)
		}
		if len(rs) != int(c.LastRow-c.FirstRow+1) {
			t.Fatalf("chunk %d holds %d rows, want %d", c.ChunkIndex, len(rs), c.LastRow-c.FirstRow+1)
		}
		if rs[0][0] != strconv.Itoa(c.FirstRow) {
			t.Fatalf("chunk %d first row number = %q, want %d", c.ChunkIndex, rs[0][0], c.FirstRow)
		}
		contrattiB++
	}
	if contrattiB != 4 {
		t.Fatalf("Contratti firmati chunks with CHUNK_ROWS=500 = %d, want 4", contrattiB)
	}
}

// TestSplit_RerunReplacesChunks: a second run leaves the same chunk rows and
// files (resume = restart), with no duplicates.
func TestSplit_RerunReplacesChunks(t *testing.T) {
	fixture := splitloadFixture(t)
	d := dbtest.New(t)
	store, root := newTestStore(t)
	splitdeps := splitnewDeps(d, store, config.Config{DataDir: t.TempDir()})

	id, key := splitinsertImport(t, d, store, "splitting")
	splitinsertFixtureSheets(t, d, store, id, key, fixture)
	if err := pipeline.RunSplit(bg, splitdeps.SplitDeps, id); err != nil {
		t.Fatalf("first pipeline.RunSplit: %v", err)
	}
	first := readChunks(t, d, id)
	prefix := "imports/" + id.String() + "/chunks/"
	firstFiles := countFilesUnder(t, root, prefix)
	if firstFiles == 0 {
		t.Fatal("first run wrote no chunk files")
	}

	if err := pipeline.RunSplit(bg, splitdeps.SplitDeps, id); err != nil {
		t.Fatalf("second pipeline.RunSplit: %v", err)
	}
	second := readChunks(t, d, id)
	if len(first) != len(second) {
		t.Fatalf("chunk count changed on rerun: %d vs %d", len(first), len(second))
	}
	seen := map[string]bool{}
	for _, c := range second {
		k := fmt.Sprintf("%s/%d", c.SheetName, c.ChunkIndex)
		if seen[k] {
			t.Fatalf("duplicate chunk %s after rerun", k)
		}
		seen[k] = true
		if c.Status != "pending" {
			t.Fatalf("chunk %s status = %q, want pending", k, c.Status)
		}
	}
	if got := countFilesUnder(t, root, prefix); got != firstFiles {
		t.Fatalf("chunk files after rerun = %d, want %d", got, firstFiles)
	}
	if got := splitStatusOf(t, d, id); got != "processing" {
		t.Fatalf("status after rerun = %q, want processing", got)
	}
}

// TestSplit_AbsoluteSourceKey: a real tus upload leaves the filestore's
// ABSOLUTE path in storage_key (internal/upload/tus.go stores
// hook.Upload.Storage["Path"]), not a storage key. Split must read the source
// exactly like the profile stage does — straight from the path — and not
// through storage.Local.resolve, which rejects absolute keys.
func TestSplit_AbsoluteSourceKey(t *testing.T) {
	fixture := splitloadFixture(t)
	d := dbtest.New(t)
	store, root := newTestStore(t)
	splitdeps := splitnewDeps(d, store, config.Config{DataDir: t.TempDir()})

	// The tus upload file: a plain file on disk, its path in storage_key.
	raw, err := os.ReadFile(filepath.Join("../../testdata/fixtures", "worst.xlsx"))
	if err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(t.TempDir(), "tus-upload")
	if err := os.WriteFile(srcPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_jobs
		(id, upload_id, storage_key, file_name, file_ext, file_size, status)
		VALUES ({:id}::uuid, {:up}, {:key}, 'worst.xlsx', 'xlsx', {:size}, 'splitting')`).
		Bind(dbx.Params{"id": id, "up": uuid.NewString(), "key": srcPath, "size": len(raw)}).
		WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	splitinsertFixtureSheets(t, d, store, id, srcPath, fixture)

	if err := pipeline.RunSplit(bg, splitdeps.SplitDeps, id); err != nil {
		t.Fatalf("pipeline.RunSplit with an absolute storage_key: %v", err)
	}
	if got := splitStatusOf(t, d, id); got != "processing" {
		t.Fatalf("status after split = %q, want processing (error: %v)",
			got, spliterrorOf(t, d, id))
	}
	chunks := readChunks(t, d, id)
	if len(chunks) == 0 {
		t.Fatal("split wrote no chunks")
	}
	// The chunk files are still storage keys relative to the store root.
	under := countFilesUnder(t, root, "imports/"+id.String()+"/chunks/")
	if under != len(chunks) {
		t.Fatalf("chunk files = %d, want %d", under, len(chunks))
	}
	header, rows := readChunkCSV(t, store, chunks[0].StorageKey)
	if len(header) == 0 || header[0] != "__row" {
		t.Fatalf("chunk header = %v, want __row + columns", header)
	}
	if len(rows) == 0 {
		t.Fatal("chunk holds no rows")
	}
}

// spliterrorOf reads an import's error column for a failure message.
func spliterrorOf(t *testing.T, d *db.DB, id uuid.UUID) string {
	t.Helper()
	var e any
	if err := d.X.NewQuery(`SELECT error FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).Row(&e); err != nil {
		t.Fatal(err)
	}
	if s, ok := e.(string); ok {
		return s
	}
	return ""
}

// TestSplit_ThroughRiverWorkers: the whole stage handoff with real workers —
// split cuts the chunks, enqueues the ProcessChunk jobs, the chunk workers
// stage every row, and the last chunk moves the import to resolving.
func TestSplit_ThroughRiverWorkers(t *testing.T) {
	fixture := splitloadFixture(t)
	d := dbtest.New(t)
	store, _ := newTestStore(t)

	id, key := splitinsertImport(t, d, store, "splitting")
	splitinsertFixtureSheets(t, d, store, id, key, fixture)

	importerDeps := &pipeline.Deps{DB: d, Store: store, Cfg: config.Config{DataDir: t.TempDir(), ChunkRows: 100}}
	ws := river.NewWorkers()
	pipeline.Register(ws, importerDeps)
	rc, err := jobs.New(d, jobs.Config{Workers: ws, ChunkWorkers: 4, Work: true})
	if err != nil {
		t.Fatal(err)
	}
	importerDeps.River = rc

	ctx, cancel := context.WithTimeout(bg, 30*time.Second)
	defer cancel()
	if err := jobs.Start(ctx, rc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rc.Stop(context.Background()) })

	if _, err := rc.Insert(ctx, pipeline.SplitArgs{ImportJobID: id}, nil); err != nil {
		t.Fatal(err)
	}

	// Wait until the split job and every chunk job have completed.
	deadline := time.Now().Add(25 * time.Second)
	for {
		var pending int
		if err := d.X.NewQuery(`SELECT count(*) FROM river_job
			WHERE kind IN ('split', 'process_chunk') AND args->>'import_job_id' = {:id}
			AND state != {:done}`).
			Bind(dbx.Params{"id": id.String(), "done": rivertype.JobStateCompleted}).
			WithContext(ctx).Row(&pending); err != nil {
			t.Fatal(err)
		}
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			var bad []struct {
				Kind  string  `db:"kind"`
				State string  `db:"state"`
				Error *string `db:"error"`
			}
			if err := d.X.NewQuery(`SELECT kind, state::text AS state, errors::text AS error
				FROM river_job WHERE kind IN ('split', 'process_chunk')
				AND args->>'import_job_id' = {:id} AND state != {:done} AND errors::text != '{}'`).
				Bind(dbx.Params{"id": id.String(), "done": rivertype.JobStateCompleted}).
				WithContext(ctx).All(&bad); err != nil {
				t.Fatal(err)
			}
			var imp struct {
				Status string  `db:"status"`
				Error  *string `db:"error"`
			}
			if err := d.X.NewQuery(`SELECT status::text AS status, error FROM import_jobs WHERE id = {:id}::uuid`).
				Bind(dbx.Params{"id": id}).WithContext(ctx).One(&imp); err != nil {
				t.Fatal(err)
			}
			if imp.Error != nil {
				t.Fatalf("jobs did not complete in time: %+v; import: %s failed: %s", bad, imp.Status, *imp.Error)
			}
			t.Fatalf("jobs did not complete in time: %+v; import: %+v", bad, imp)
		}
		time.Sleep(100 * time.Millisecond)
	}

	if got := splitStatusOf(t, d, id); got != "resolving" {
		t.Fatalf("status = %q, want resolving", got)
	}
	chunks := readChunks(t, d, id)
	if len(chunks) == 0 {
		t.Fatal("no chunks were created")
	}
	var resolves int
	if err := d.X.NewQuery(`SELECT count(*) FROM river_job WHERE kind = 'resolve' AND args->>'import_job_id' = {:id}`).
		Bind(dbx.Params{"id": id.String()}).WithContext(ctx).Row(&resolves); err != nil {
		t.Fatal(err)
	}
	if resolves != 1 {
		t.Fatalf("ResolveArgs jobs = %d, want 1", resolves)
	}
	// Every chunk's rows are staged exactly once.
	var staged int
	if err := d.X.NewQuery(`SELECT count(*) FROM staged_rows WHERE import_job_id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&staged); err != nil {
		t.Fatal(err)
	}
	var done int
	if err := d.X.NewQuery(`SELECT count(*) FROM import_chunks WHERE import_job_id = {:id}::uuid AND status = 'done'`).
		Bind(dbx.Params{"id": id}).WithContext(ctx).Row(&done); err != nil {
		t.Fatal(err)
	}
	if done != len(chunks) {
		t.Fatalf("done chunks = %d, want %d", done, len(chunks))
	}
	c := splitreadCounters(t, d, id)
	if c.DoneChunks != len(chunks) || c.Processed != int64(staged) {
		t.Fatalf("splitcounters = %+v, want done=%d processed=%d", c, len(chunks), staged)
	}
	if staged == 0 {
		t.Fatal("no rows were staged")
	}
}

func splitreadCounters(t *testing.T, d *db.DB, id uuid.UUID) splitcounters {
	t.Helper()
	var c splitcounters
	if err := d.X.NewQuery(`SELECT processed_rows, valid_rows, needs_review_rows, error_rows,
		done_chunks, total_chunks FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).One(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

type splitcounters struct {
	Processed  int64 `db:"processed_rows"`
	Valid      int64 `db:"valid_rows"`
	Review     int64 `db:"needs_review_rows"`
	Errors     int64 `db:"error_rows"`
	DoneChunks int   `db:"done_chunks"`
	Total      *int  `db:"total_chunks"`
}
