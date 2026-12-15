// End-to-end tests on the fixture workbooks: the whole pipeline, driven
// through the HTTP API of an httptest server with the workers running
// in-process and the LLM replaced by a fake that answers each sheet with the
// plan the fixture's .expected.json describes. This checks the WIRING
// (upload → profile → review → split → chunks → resolve → review → diff →
// review → commit) against the fixtures' ground truth, not the model.
package pipeline_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/riverqueue/river"

	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/events"
	apphttp "gyver/internal/http"
	"gyver/internal/jobs"
	"gyver/internal/llm"
	"gyver/internal/pipeline"
	"gyver/internal/pipeline/plan"
	"gyver/internal/storage"
)

// The fixtures live at the repo root (cmd/genfixtures renders and checks
// them); the tests run in internal/pipeline.
const fixtureDir = "../../testdata/fixtures/"

// ---------------------------------------------------------------------------
// The fixture ground truth.
// ---------------------------------------------------------------------------

// expSheet is one sheet of an expected.json.
type expSheet struct {
	Name      string            `json:"name"`
	Role      string            `json:"role"`
	HeaderRow int               `json:"header_row"`
	Columns   map[string]string `json:"columns"`
}

type expEntities struct {
	Clients         int `json:"clients"`
	Candidates      int `json:"candidates"`
	AccountManagers int `json:"account_managers"`
	Placements      int `json:"placements"`
	Subscriptions   int `json:"subscriptions"`
}

// expFile is one fixture's .expected.json.
type expFile struct {
	File     string         `json:"file"`
	Sheets   []expSheet     `json:"sheets"`
	Entities expEntities    `json:"entities"`
	Issues   map[string]int `json:"issues"`
}

func loadExpected(t *testing.T, fixture string) expFile {
	t.Helper()
	b, err := os.ReadFile(fixtureDir + fixture + ".expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var exp expFile
	if err := json.Unmarshal(b, &exp); err != nil {
		t.Fatal(err)
	}
	return exp
}

// nameOrders pins, per fixture, the sheets whose full_name column is
// surname-first (render.go's SurnameFirst): the expected.json does not carry
// it, so the fake plans need the override here.
var nameOrders = map[string]map[string]string{
	"worst": {
		"Placement Q2":      "last_first",
		"Contratti firmati": "last_first",
	},
}

// ---------------------------------------------------------------------------
// The fake LLM: one plan per sheet, derived from the expected.json.
// ---------------------------------------------------------------------------

// sheetFake is an llm.Client that answers each sheet-plan completion with the
// expected plan for that sheet. It finds the sheet name from the prompt's
// "SHEET: <name>" first line and the column positions from the prompt's
// COLUMNS list, so the plans stay derived from the fixture instead of being
// hardcoded per file.
type sheetFake struct {
	t   *testing.T
	exp expFile

	mu     sync.Mutex
	orders map[string]string // sheet name → full_name order (surname-first sheets)
	calls  []llm.Request
}

func newSheetFake(t *testing.T, fixture string) *sheetFake {
	return &sheetFake{t: t, exp: loadExpected(t, fixture), orders: nameOrders[fixture]}
}

var promptColRe = regexp.MustCompile(`^- \[(\d+)\] "(.*)" \(fill `)

// Complete builds one sheet's plan from the expected.json and the prompt.
func (f *sheetFake) Complete(_ context.Context, req llm.Request) (llm.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req)

	name, ok := sheetNameOf(req.User)
	if !ok {
		return llm.Response{}, fmt.Errorf("e2e fake: no SHEET line in the prompt")
	}
	sh, ok := f.sheet(name)
	if !ok {
		return llm.Response{}, fmt.Errorf("e2e fake: unexpected sheet %q", name)
	}
	if sh.Role == "skip" {
		return llm.Response{JSON: []byte(`{"role":"skip","header_row":0,
			"continuation_of":null,"skip_reason":"notes / pivot / empty sheet in the fixture",
			"columns":[]}`)}, nil
	}

	order := f.orders[name]
	var cols []plan.Column
	for _, line := range strings.Split(req.User, "\n") {
		m := promptColRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		idx, err := strconv.Atoi(m[1])
		if err != nil {
			return llm.Response{}, fmt.Errorf("e2e fake: bad column index %q", m[1])
		}
		header := m[2]
		target, ok := sh.Columns[header]
		if !ok {
			return llm.Response{}, fmt.Errorf("e2e fake: sheet %q: unexpected column %q", name, header)
		}
		parser, opts := parserFor(plan.Target(target), order)
		cols = append(cols, plan.Column{
			Index: idx, Header: header,
			Target: plan.Target(target), Parser: parser, ParserOptions: opts,
			Confidence: 1, Rationale: "fixture expected.json",
		})
	}
	if len(cols) == 0 {
		return llm.Response{}, fmt.Errorf("e2e fake: sheet %q: no columns parsed from the prompt", name)
	}
	p := plan.Sheet{Role: plan.SheetRole(sh.Role), HeaderRow: sh.HeaderRow, Columns: cols}
	b, err := json.Marshal(p)
	if err != nil {
		return llm.Response{}, err
	}
	return llm.Response{JSON: b}, nil
}

func (f *sheetFake) sheet(name string) (expSheet, bool) {
	for _, s := range f.exp.Sheets {
		if s.Name == name {
			return s, true
		}
	}
	return expSheet{}, false
}

func sheetNameOf(user string) (string, bool) {
	line, _, _ := strings.Cut(user, "\n")
	rest, ok := strings.CutPrefix(line, "SHEET: ")
	return strings.TrimSpace(rest), ok
}

// parserFor maps a catalog target onto the parser and options the fixtures
// need:
//
//   - money: the workbooks carry Italian amounts ("€ 35.250,50", bare floats,
//     "35k") → locale "it";
//   - percentages: a column mixes percent-formatted cells (raw "0.125") and
//     typed whole numbers ("12.5", "12,5%") → scale "auto" (a bare number ≤ 1
//     is a fraction of one, > 1 is a whole percentage; an explicit "%" is
//     always whole);
//   - dates: month-kind columns (signed/start/end, subscription dates)
//     normalise to the month's first day; day-kind columns (birth date,
//     invoice date) keep the day. The parser's default format list covers
//     everything the fixtures render (serials, mm/yyyy, "Marzo 2026",
//     dd/mm/yyyy);
//   - full names: the fixture's surname-first sheets get order last_first,
//     everything else first_last.
func parserFor(t plan.Target, nameOrder string) (plan.Parser, map[string]any) {
	switch t {
	case plan.PlacementRAL, plan.PlacementFeeAmount, plan.SubscriptionAmount:
		return plan.ParserMoney, map[string]any{"locale": "it"}
	case plan.PlacementFeePercent, plan.ClientFeePercentage:
		return plan.ParserPercent, map[string]any{"scale": "auto"}
	case plan.PlacementSignedAt, plan.PlacementStartDate, plan.PlacementEndDate,
		plan.SubscriptionStartedAt, plan.SubscriptionCancelled:
		return plan.ParserDate, map[string]any{"granularity": "month"}
	case plan.CandidateBirthDate, plan.InvoiceIssuedAt:
		return plan.ParserDate, map[string]any{"granularity": "day"}
	case plan.SubscriptionRenewDay:
		return plan.ParserInt, nil
	case plan.PlacementFeeInvoiced, plan.ClientRequiresPO:
		return plan.ParserBool, nil
	case plan.ClientCourtesyEmails, plan.AccountManagerEmail:
		return plan.ParserEmailList, nil
	case plan.CandidateFullName:
		if nameOrder == "" {
			nameOrder = "first_last"
		}
		return plan.ParserFullName, map[string]any{"order": nameOrder}
	default:
		return plan.ParserText, nil
	}
}

// ---------------------------------------------------------------------------
// The environment: database, in-process workers, HTTP API with tus mounted.
// ---------------------------------------------------------------------------

type e2eEnv struct {
	t    *testing.T
	db   *db.DB
	api  *httptest.Server
	fake *sheetFake
}

// startE2E wires the stack the way serve --with-workers does: the importer
// Deps with the fake LLM, the workers registered and running in-process, the
// event hub, and the HTTP server with /uploads and /imports mounted.
func startE2E(t *testing.T, fixture string) *e2eEnv {
	t.Helper()
	d := dbtest.New(t)
	cfg := config.Config{
		DataDir:        t.TempDir(),
		UploadMaxBytes: 64 << 20,
		ChunkWorkers:   2,
		ChunkRows:      5000,
		CommitBatch:    1000,
		DBMaxConns:     12,
	}
	env := &e2eEnv{t: t, db: d, fake: newSheetFake(t, fixture)}

	deps := &pipeline.Deps{
		DB:    d,
		Store: storage.NewLocal(cfg.DataDir),
		LLM:   env.fake,
		Cfg:   cfg,
	}
	ws := river.NewWorkers()
	periodic := pipeline.Register(ws, deps)
	rc, err := jobs.New(d, jobs.Config{
		Workers:      ws,
		Periodic:     periodic,
		ChunkWorkers: cfg.ChunkWorkers,
		Work:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	deps.River = rc

	hub := events.NewHub(d)
	hubCtx, cancelHub := context.WithCancel(context.Background())
	hubDone := make(chan error, 1)
	go func() { hubDone <- hub.Run(hubCtx) }()

	e := apphttp.NewServer(apphttp.Deps{
		Config:   cfg,
		Health:   d.Ping,
		Hub:      hub,
		DB:       d,
		Importer: deps,
	})
	env.api = httptest.NewServer(e)

	if err := jobs.Start(context.Background(), rc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		_ = jobs.StopGracefully(stopCtx, rc)
		env.api.Close()
		cancelHub()
		select {
		case <-hubDone:
		case <-time.After(5 * time.Second):
		}
	})
	return env
}

// ---------------------------------------------------------------------------
// HTTP helpers.
// ---------------------------------------------------------------------------

func (e *e2eEnv) do(method, path string, body any) (int, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.api.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.api.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp.StatusCode, b
}

// doJSON runs one JSON call and fails the test on an unexpected status.
func (e *e2eEnv) doJSON(what, method, path string, body, out any, want int) {
	e.t.Helper()
	code, b := e.do(method, path, body)
	if code != want {
		e.t.Fatalf("%s: status %d, want %d (body: %s)", what, code, want, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatalf("%s: decode response: %v (body: %s)", what, err, b)
		}
	}
}

// upload runs the real tus handshake (POST creation, PATCH of the whole
// body) and returns the import id the pre-finish hook reported.
func (e *e2eEnv) upload(name string, data []byte) string {
	e.t.Helper()
	meta := "filename " + base64.StdEncoding.EncodeToString([]byte(name))
	req, err := http.NewRequest(http.MethodPost, e.api.URL+"/uploads/", nil)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Upload-Length", strconv.Itoa(len(data)))
	req.Header.Set("Upload-Metadata", meta)
	req.Header.Set("Tus-Resumable", "1.0.0")
	resp, err := e.api.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	loc, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("tus create: status %d, want 201 (body: %s)", resp.StatusCode, loc)
	}
	location := resp.Header.Get("Location")
	if location == "" {
		e.t.Fatal("tus create: no Location header")
	}
	// tusd v2 answers with an absolute URL; the PATCH goes to its path.
	path := location
	if u, perr := url.Parse(location); perr == nil && u.Path != "" {
		path = u.Path
	}

	req, err = http.NewRequest(http.MethodPatch, e.api.URL+path, bytes.NewReader(data))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Upload-Offset", "0")
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	req.Header.Set("Tus-Resumable", "1.0.0")
	resp, err = e.api.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		b, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("tus patch: status %d, want 204 (body: %s)", resp.StatusCode, b)
	}
	id := resp.Header.Get("Gyver-Import-Id")
	if _, err := uuid.Parse(id); err != nil {
		e.t.Fatalf("tus patch: no import id in Gyver-Import-Id (err: %v)", err)
	}
	return id
}

func (e *e2eEnv) uploadFixture(name string) string {
	e.t.Helper()
	data, err := os.ReadFile(fixtureDir + name)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.upload(name, data)
}

// importDetail is the slice of GET /imports/:id the tests consume.
type importDetail struct {
	ID          uuid.UUID        `json:"id"`
	Status      string           `json:"status"`
	DuplicateOf *uuid.UUID       `json:"duplicate_of"`
	Error       *string          `json:"error"`
	Report      *json.RawMessage `json:"report"`
}

func (e *e2eEnv) getImport(id string) importDetail {
	e.t.Helper()
	var out importDetail
	e.doJSON("GET /imports/"+id, http.MethodGet, "/imports/"+id, nil, &out, http.StatusOK)
	return out
}

// waitStatus polls the API until the import is in `want`; failed/cancelled
// fail fast with the import's error.
func (e *e2eEnv) waitStatus(id, want string, timeout time.Duration) string {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		d := e.getImport(id)
		if d.Status == want {
			return want
		}
		switch d.Status {
		case "failed", "cancelled":
			if d.Status != want {
				e.t.Fatalf("import %s: %s while waiting for %s (error: %v)",
					id, d.Status, want, d.Error)
			}
			return d.Status
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("import %s: still %q after %s, waiting for %q (error: %v)",
				id, d.Status, timeout, want, d.Error)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ---------------------------------------------------------------------------
// The review steps.
// ---------------------------------------------------------------------------

type planSheetOut struct {
	Name       string     `json:"name"`
	Role       string     `json:"role"`
	HeaderRow  *int       `json:"header_row"`
	PlanSource string     `json:"plan_source"`
	Plan       plan.Sheet `json:"plan"`
	TotalRows  int64      `json:"total_rows"`
}

type planResponse struct {
	Sheets []planSheetOut `json:"sheets"`
}

// assertPlan checks every sheet's proposed role, header row and targets
// against the expected.json. With the fake LLM this checks the wiring from
// the LLM answer to the stored plan, not the model.
func (e *e2eEnv) assertPlan(id string, exp expFile) {
	e.t.Helper()
	var out planResponse
	e.doJSON("GET plan", http.MethodGet, "/imports/"+id+"/plan", nil, &out, http.StatusOK)
	if len(out.Sheets) != len(exp.Sheets) {
		e.t.Fatalf("plan: %d sheets, want %d", len(out.Sheets), len(exp.Sheets))
	}
	byName := map[string]expSheet{}
	for _, s := range exp.Sheets {
		byName[s.Name] = s
	}
	for _, s := range out.Sheets {
		want, ok := byName[s.Name]
		if !ok {
			e.t.Fatalf("plan: unexpected sheet %q", s.Name)
		}
		if s.Role != want.Role {
			e.t.Fatalf("sheet %q: role %q, want %q", s.Name, s.Role, want.Role)
		}
		if want.Role == "skip" {
			continue // skip sheets pin no header row of their own
		}
		if s.HeaderRow == nil || *s.HeaderRow != want.HeaderRow {
			e.t.Fatalf("sheet %q: header_row %v, want %d", s.Name, s.HeaderRow, want.HeaderRow)
		}
		if s.PlanSource != "llm" {
			e.t.Fatalf("sheet %q: plan_source %q, want %q", s.Name, s.PlanSource, "llm")
		}
		got := map[string]string{}
		for _, c := range s.Plan.Columns {
			if c.Target == plan.Ignore {
				continue
			}
			wantTarget, ok := want.Columns[c.Header]
			if !ok {
				e.t.Fatalf("sheet %q: unexpected mapped column %q", s.Name, c.Header)
			}
			if string(c.Target) != wantTarget {
				e.t.Fatalf("sheet %q: column %q target %q, want %q",
					s.Name, c.Header, c.Target, wantTarget)
			}
			got[c.Header] = wantTarget
		}
		if len(got) != len(want.Columns) {
			e.t.Fatalf("sheet %q: %d mapped columns, want %d", s.Name, len(got), len(want.Columns))
		}
	}
}

// assertLLMCalls pins the completion wiring: every call is a sheet-plan
// completion for this fixture's schema.
func (e *e2eEnv) assertLLMCalls() {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	if len(e.fake.calls) == 0 {
		e.t.Fatal("the fake LLM was never called")
	}
	for _, c := range e.fake.calls {
		if c.SchemaName != "plan_sheet" {
			e.t.Fatalf("LLM schema name %q, want %q", c.SchemaName, "plan_sheet")
		}
	}
}

type matchOut struct {
	ID            uuid.UUID       `json:"id"`
	Entity        string          `json:"entity"`
	SourceDisplay string          `json:"source_display"`
	Variants      []string        `json:"variants"`
	RowCount      int             `json:"row_count"`
	Suggestions   json.RawMessage `json:"suggestions"`
	Decision      string          `json:"decision"`
	Attributes    json.RawMessage `json:"attributes"`
}

// listMatches fetches every match of the import (paginated at the API's
// 200-row page cap).
func (e *e2eEnv) listMatches(id string) []matchOut {
	e.t.Helper()
	var out []matchOut
	for offset := 0; ; offset += 200 {
		var page struct {
			Items []matchOut `json:"items"`
			Total int        `json:"total"`
		}
		e.doJSON("GET matches", http.MethodGet,
			fmt.Sprintf("/imports/%s/matches?limit=200&offset=%d", id, offset),
			nil, &page, http.StatusOK)
		out = append(out, page.Items...)
		if len(out) >= page.Total || len(page.Items) == 0 {
			break
		}
	}
	return out
}

// matchCount answers one entity's match total.
func (e *e2eEnv) matchCount(id, entity string) int {
	e.t.Helper()
	var page struct {
		Total int `json:"total"`
	}
	e.doJSON("GET matches", http.MethodGet,
		fmt.Sprintf("/imports/%s/matches?entity=%s&limit=1", id, entity),
		nil, &page, http.StatusOK)
	return page.Total
}

// surnameParticles mirrors the full-name parser's surname particles, so a
// match's display name ("Alberto De Luca") splits back into the two names
// resolve staged it from.
var surnameParticles = map[string]bool{
	"de": true, "di": true, "da": true, "del": true, "della": true,
	"dei": true, "lo": true, "la": true, "dal": true,
	"van": true, "von": true, "mc": true,
}

// splitDisplayName splits a match's "First Last" display name back into the
// required candidate name attributes (the surname particles attach to the
// surname, like the parser does).
func splitDisplayName(display string) (first, last string) {
	tokens := strings.Fields(display)
	units := make([]string, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if surnameParticles[strings.ToLower(tok)] && i+1 < len(tokens) {
			units = append(units, tok+" "+tokens[i+1])
			i++
			continue
		}
		units = append(units, tok)
	}
	switch len(units) {
	case 0:
		return "", ""
	case 1:
		return units[0], ""
	default:
		return strings.Join(units[:len(units)-1], " "), units[len(units)-1]
	}
}

// decideAll decides every pending match as create. Only the attributes the
// resolve prefill left missing are sent: the client's fee percentage (15, the
// brief's fill value — the fixture's registry sheet prefills the rest), the
// candidate's two names (from the display name the resolve stage staged) and
// a main role (a fixed value; the fixtures' file values override it in diff).
func (e *e2eEnv) decideAll(id string, exp expEntities) {
	e.t.Helper()
	matches := e.listMatches(id)
	var decisions []map[string]any
	for _, m := range matches {
		var a map[string]any
		_ = json.Unmarshal(m.Attributes, &a)
		if m.Decision != "pending" {
			// A resolve-preselected create candidate still needs a main role.
			if m.Decision == "create" && m.Entity == "candidate" {
				if v, ok := a["main_role"]; !ok || fmt.Sprintf("%v", v) == "" {
					decisions = append(decisions, map[string]any{
						"match_id": m.ID, "decision": "create",
						"attributes": map[string]any{"main_role": "Engineer"},
					})
				}
			}
			continue
		}
		d := map[string]any{"match_id": m.ID, "decision": "create"}
		attrs := map[string]any{}
		switch m.Entity {
		case "client":
			if v, ok := a["fee_percentage"]; !ok || fmt.Sprintf("%v", v) == "" {
				attrs["fee_percentage"] = "15"
			}
		case "candidate":
			first, last := splitDisplayName(m.SourceDisplay)
			if v, ok := a["first_name"]; !ok || fmt.Sprintf("%v", v) == "" {
				attrs["first_name"] = first
			}
			if v, ok := a["last_name"]; !ok || fmt.Sprintf("%v", v) == "" {
				attrs["last_name"] = last
			}
			if v, ok := a["main_role"]; !ok || fmt.Sprintf("%v", v) == "" {
				attrs["main_role"] = "Engineer"
			}
		}
		d["attributes"] = attrs
		decisions = append(decisions, d)
	}
	if len(decisions) > 0 {
		e.doJSON("PUT matches", http.MethodPut, "/imports/"+id+"/matches",
			map[string]any{"decisions": decisions}, nil, http.StatusOK)
	}
	// No pending left, and every decided match is a create (a fresh database
	// holds nothing to link to).
	matches = e.listMatches(id)
	pending, nonCreate := 0, 0
	for _, m := range matches {
		switch m.Decision {
		case "pending":
			pending++
		case "create":
		default:
			nonCreate++
		}
	}
	if pending != 0 || nonCreate != 0 {
		e.t.Fatalf("matches after decisions: %d pending, %d not create", pending, nonCreate)
	}
	// The matches mirror the file's distinct entities (the same merge
	// semantics the expected.json counts with).
	for entity, want := range map[string]int{
		"client":          exp.Clients,
		"candidate":       exp.Candidates,
		"account_manager": exp.AccountManagers,
	} {
		if got := e.matchCount(id, entity); got != want {
			e.t.Fatalf("%d %s matches, want %d", got, entity, want)
		}
	}
	// Variants spot-check: every match's display name is one of its
	// spellings, and every match has at least one.
	for _, m := range matches {
		if len(m.Variants) == 0 {
			e.t.Fatalf("match %s (%s) has no variants", m.ID, m.SourceDisplay)
		}
		found := false
		for _, v := range m.Variants {
			if v == m.SourceDisplay {
				found = true
			}
		}
		if !found {
			e.t.Fatalf("match %s: source_display %q not among variants %v",
				m.ID, m.SourceDisplay, m.Variants)
		}
	}
}

// ---------------------------------------------------------------------------
// The whole flow, and the final assertions.
// ---------------------------------------------------------------------------

// driveFixture runs one fixture workbook through the whole pipeline and
// returns the import id.
func driveFixture(t *testing.T, env *e2eEnv, fixture string, timeout time.Duration) string {
	t.Helper()
	id := env.uploadFixture(fixture + ".xlsx")
	env.waitStatus(id, "awaiting_review", timeout)
	env.assertPlan(id, env.fake.exp)
	env.assertLLMCalls()
	env.doJSON("confirm", http.MethodPost, "/imports/"+id+"/confirm", nil, nil, http.StatusAccepted)
	env.waitStatus(id, "awaiting_matches", timeout)
	env.decideAll(id, env.fake.exp.Entities)
	env.doJSON("start diff", http.MethodPost, "/imports/"+id+"/diff", nil, nil, http.StatusAccepted)
	env.waitStatus(id, "awaiting_commit", timeout)
	env.doJSON("commit", http.MethodPost, "/imports/"+id+"/commit", nil, nil, http.StatusAccepted)
	env.waitStatus(id, "completed", timeout)
	return id
}

type reportEntry struct {
	Seq    int64  `json:"seq"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

type reportShape struct {
	Counts struct {
		TotalRecords     int64 `json:"total_records"`
		CommittedRecords int64 `json:"committed_records"`
		BlockedRecords   int64 `json:"blocked_records"`
		RowsNotReady     struct {
			NeedsReview int64 `json:"needs_review"`
			Error       int64 `json:"error"`
			Skipped     int64 `json:"skipped"`
		} `json:"rows_not_ready"`
	} `json:"counts"`
	NotImported     []reportEntry          `json:"not_imported"`
	CreatedEntities map[string][]uuid.UUID `json:"created_entities"`
	InvoicedUnknown []int64                `json:"invoiced_amount_unknown"`
}

// getReport fetches the import's report jsonb.
func (e *e2eEnv) getReport(id string) reportShape {
	e.t.Helper()
	d := e.getImport(id)
	if d.Report == nil {
		e.t.Fatalf("import %s completed without a report", id)
	}
	var r reportShape
	if err := json.Unmarshal(*d.Report, &r); err != nil {
		e.t.Fatalf("decode report: %v (raw: %s)", err, *d.Report)
	}
	return r
}

func (e *e2eEnv) countQuery(query string, args dbx.Params) int {
	e.t.Helper()
	var n int
	if err := e.db.X.NewQuery(query).Bind(args).Row(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// assertIssues checks every pinned issue code of the fixture against the
// staged rows (staged_rows.issues jsonb). The fixtures pin all eight codes,
// zeros included, so the assertion catches every parser's noise.
func (e *e2eEnv) assertIssues(id string, exp expFile) {
	e.t.Helper()
	for _, code := range []string{
		"ral_missing", "end_before_start", "renewal_day_out_of_range",
		"name_ambiguous", "subscription_incomplete", "fee_mismatch",
		"invoiced_amount_unknown", "date_unparseable",
	} {
		got := e.countQuery(`SELECT count(*) FROM staged_rows
			WHERE import_job_id = {:job}::uuid AND issues @> {:cond}::jsonb`,
			dbx.Params{"job": id, "cond": `[{"code":` + strconv.Quote(code) + `}]`})
		if got != exp.Issues[code] {
			e.t.Fatalf("issue %s: %d rows, want %d", code, got, exp.Issues[code])
		}
	}
}

// assertOutcome checks the completed import's end state against the
// fixture's ground truth: the business-table counts, the report (committed
// vs not-imported, created entities) and the pinned issue counts.
func (e *e2eEnv) assertOutcome(id string, exp expFile) {
	e.t.Helper()
	want := exp.Entities
	counts := map[string]int{
		"clients":          e.countQuery(`SELECT count(*) FROM clients`, nil),
		"candidates":       e.countQuery(`SELECT count(*) FROM candidates`, nil),
		"account_managers": e.countQuery(`SELECT count(*) FROM account_managers`, nil),
		"placements":       e.countQuery(`SELECT count(*) FROM placements`, nil),
		"subscriptions":    e.countQuery(`SELECT count(*) FROM subscriptions`, nil),
	}
	if counts["clients"] != want.Clients {
		e.t.Fatalf("clients: %d, want %d", counts["clients"], want.Clients)
	}
	if counts["candidates"] != want.Candidates {
		e.t.Fatalf("candidates: %d, want %d", counts["candidates"], want.Candidates)
	}
	if counts["account_managers"] != want.AccountManagers {
		e.t.Fatalf("account_managers: %d, want %d", counts["account_managers"], want.AccountManagers)
	}
	if counts["placements"] != want.Placements {
		e.t.Fatalf("placements: %d, want %d", counts["placements"], want.Placements)
	}
	if counts["subscriptions"] != want.Subscriptions {
		e.t.Fatalf("subscriptions: %d, want %d", counts["subscriptions"], want.Subscriptions)
	}

	report := e.getReport(id)
	// The diff builds a record for every ready natural key — including the
	// placements and subscriptions the check then blocks (end_before_start
	// and renewal_day_out_of_range), which the expected entity counts leave
	// out on purpose.
	blockedExpected := exp.Issues["end_before_start"] + exp.Issues["renewal_day_out_of_range"]
	total := int64(want.Placements + want.Subscriptions + blockedExpected)
	if report.Counts.TotalRecords != total {
		e.t.Fatalf("report total_records %d, want %d", report.Counts.TotalRecords, total)
	}
	if len(report.NotImported) != blockedExpected {
		e.t.Fatalf("report not_imported has %d entries, want %d", len(report.NotImported), blockedExpected)
	}
	if report.Counts.CommittedRecords != total-int64(len(report.NotImported)) {
		e.t.Fatalf("report committed_records %d, want %d",
			report.Counts.CommittedRecords, total-int64(len(report.NotImported)))
	}
	if report.Counts.BlockedRecords != int64(len(report.NotImported)) {
		e.t.Fatalf("report blocked_records %d, not_imported has %d entries",
			report.Counts.BlockedRecords, len(report.NotImported))
	}
	// The created entities mirror the file's distinct entities.
	if n := len(report.CreatedEntities["clients"]); n != want.Clients {
		e.t.Fatalf("report created clients %d, want %d", n, want.Clients)
	}
	if n := len(report.CreatedEntities["candidates"]); n != want.Candidates {
		e.t.Fatalf("report created candidates %d, want %d", n, want.Candidates)
	}
	if n := len(report.CreatedEntities["account_managers"]); n != want.AccountManagers {
		e.t.Fatalf("report created account_managers %d, want %d", n, want.AccountManagers)
	}

	// Every issue-carrying row is needs_review (the fixtures flag exactly one
	// issue per offending row), and the skip sheets produced no rows.
	issueRows := 0
	for _, n := range exp.Issues {
		issueRows += n
	}
	if report.Counts.RowsNotReady.NeedsReview != int64(issueRows) {
		e.t.Fatalf("report needs_review rows %d, want %d (one issue per row)",
			report.Counts.RowsNotReady.NeedsReview, issueRows)
	}
	if report.Counts.RowsNotReady.Error != 0 || report.Counts.RowsNotReady.Skipped != 0 {
		e.t.Fatalf("report rows_not_ready error/skipped: %d/%d, want 0/0",
			report.Counts.RowsNotReady.Error, report.Counts.RowsNotReady.Skipped)
	}
	skipRows := e.countQuery(`SELECT count(*) FROM staged_rows r
		JOIN import_sheets s ON s.id = r.import_sheet_id
		WHERE r.import_job_id = {:job}::uuid AND s.role::text = 'skip'`,
		dbx.Params{"job": id})
	if skipRows != 0 {
		e.t.Fatalf("%d staged rows belong to skip sheets, want 0", skipRows)
	}
	totalRows := e.countQuery(`SELECT COALESCE(sum(total_rows), 0) FROM import_sheets
		WHERE import_job_id = {:job}::uuid AND role::text = 'records'`,
		dbx.Params{"job": id})
	staged := e.countQuery(`SELECT count(*) FROM staged_rows WHERE import_job_id = {:job}::uuid`,
		dbx.Params{"job": id})
	if staged != totalRows {
		e.t.Fatalf("%d staged rows, want the %d data rows of the records sheets", staged, totalRows)
	}
	e.assertIssues(id, exp)
}

// ---------------------------------------------------------------------------
// The four scenarios.
// ---------------------------------------------------------------------------

func TestE2E_Best(t *testing.T) {
	env := startE2E(t, "best")
	id := driveFixture(t, env, "best", 90*time.Second)
	env.assertOutcome(id, env.fake.exp)
	report := env.getReport(id)
	if len(report.NotImported) != 0 {
		t.Fatalf("best: not_imported holds %d entries, want 0: %+v",
			len(report.NotImported), report.NotImported)
	}
}

func TestE2E_Typical(t *testing.T) {
	env := startE2E(t, "typical")
	id := driveFixture(t, env, "typical", 90*time.Second)
	env.assertOutcome(id, env.fake.exp)
	// ral_missing is the fixture's pinned issue; the others are checked in
	// assertOutcome via assertIssues.
}

func TestE2E_Worst(t *testing.T) {
	env := startE2E(t, "worst")
	id := driveFixture(t, env, "worst", 180*time.Second)
	env.assertOutcome(id, env.fake.exp)

	report := env.getReport(id)
	var endBefore, renewal int
	for _, r := range report.NotImported {
		switch {
		case strings.HasPrefix(r.Reason, "end_before_start:"):
			endBefore++
		case strings.HasPrefix(r.Reason, "renewal_day_out_of_range:"):
			renewal++
		default:
			t.Fatalf("worst: unexpected not_imported reason %q", r.Reason)
		}
	}
	if endBefore != 3 || renewal != 2 {
		t.Fatalf("worst: not_imported = %d end_before_start + %d renewal_day_out_of_range, want 3 + 2",
			endBefore, renewal)
	}

	// The within-file conflicts: the fixture's four repeated placements whose
	// second copy disagrees on the start date. The raw file adds three more,
	// on placement.ral: the generator renders the same RAL with lossy formats
	// on the two copies ("41500.25" vs "41500"), which the ground-truth model
	// does not account for — the pipeline flags a genuine disagreement there,
	// so the test pins the field-level breakdown instead of the raw total.
	// (Noted as a generator concern: the lossy RAL rendering is what the
	// workbook actually contains, and the pipeline's behaviour is correct.)
	// And the generator writes 179 of the 180 clients in several spellings
	// ("Acme Impianti S.r.l." / "ACME IMPIANTI srl" / "acme impianti"): one
	// client.name conflict each, the user picks the spelling to store.
	withinFields := map[string]int{
		"placement.start_date": 4,
		"placement.ral":        3,
		"client.name":          179,
	}
	env.assertWithinFileConflicts(id, withinFields)

	// A fresh database has no db_vs_file conflicts at all.
	var conflicts struct {
		Total int `json:"total"`
	}
	env.doJSON("GET conflicts", http.MethodGet,
		"/imports/"+id+"/conflicts?kind=db_vs_file&limit=1", nil, &conflicts, http.StatusOK)
	if conflicts.Total != 0 {
		t.Fatalf("worst: %d db_vs_file conflicts, want 0", conflicts.Total)
	}
}

// conflictOutJSON is one row of GET /imports/:id/conflicts.
type conflictOutJSON struct {
	Kind        string           `json:"kind"`
	Field       string           `json:"field"`
	Options     *json.RawMessage `json:"options"`
	ChosenValue *string          `json:"chosen_value"`
}

// assertWithinFileConflicts checks the within_file conflicts' field-level
// breakdown and that every one of them is pre-selected: the chosen value (the
// merge rule's value) sits inside the conflict's options, so committing needs
// no pick from the user.
func (e *e2eEnv) assertWithinFileConflicts(id string, fields map[string]int) {
	e.t.Helper()
	var out struct {
		Items []conflictOutJSON `json:"items"`
		Total int               `json:"total"`
	}
	e.doJSON("GET conflicts", http.MethodGet,
		"/imports/"+id+"/conflicts?kind=within_file&limit=200", nil, &out, http.StatusOK)
	if out.Total != len(out.Items) {
		e.t.Fatalf("%d within_file conflicts but the page holds %d", out.Total, len(out.Items))
	}
	got := map[string]int{}
	for _, c := range out.Items {
		got[c.Field]++
		if c.ChosenValue == nil {
			e.t.Fatalf("conflict on %s has no pre-selected chosen_value", c.Field)
		}
		if c.Options == nil {
			e.t.Fatalf("conflict on %s has no options", c.Field)
		}
		var options []map[string]any
		if err := json.Unmarshal(*c.Options, &options); err != nil {
			e.t.Fatalf("conflict on %s: decode options: %v", c.Field, err)
		}
		found := false
		for _, o := range options {
			if v, ok := o["value"].(string); ok && v == *c.ChosenValue {
				found = true
			}
		}
		if !found {
			e.t.Fatalf("conflict on %s: chosen_value %q is not one of its options",
				c.Field, *c.ChosenValue)
		}
	}
	for field, want := range fields {
		if got[field] != want {
			e.t.Fatalf("%d within_file conflicts on %s, want %d (all: %v)",
				got[field], field, want, got)
		}
	}
	if len(got) != len(fields) {
		e.t.Fatalf("within_file conflicts on unexpected fields: %v", got)
	}
}

func TestE2E_ReimportIsDuplicate(t *testing.T) {
	env := startE2E(t, "best")
	first := driveFixture(t, env, "best", 90*time.Second)

	// The same bytes again: the hash claim loses, the import is cancelled as
	// a duplicate of the completed one.
	second := env.uploadFixture("best.xlsx")
	env.waitStatus(second, "cancelled", 60*time.Second)
	d := env.getImport(second)
	if d.DuplicateOf == nil || *d.DuplicateOf != uuid.MustParse(first) {
		t.Fatalf("duplicate import duplicate_of = %v, want %s", d.DuplicateOf, first)
	}
}

// TestE2E_StaleRediffRecommit: the database changes between the diff and the
// commit, the commit's stale check catches it, and the pipeline walks the C3
// path back to a second commit — both re-enqueues of COMPLETED jobs (the
// first diff job and the first commit job) must actually run, which is what
// the stage jobs' unique-state fix guarantees (a silent duplicate skip would
// strand the import in diffing / awaiting_commit forever).
//
// The stale path needs a diff-time target: on a fresh database every match is
// a create and the commit creates everything, so one subscription's client
// match is re-decided as a LINK to a pre-seeded client with a pre-seeded
// subscription (the same natural key the file names). The diff then snapshots
// that row; after the diff its amount is changed by direct SQL (as if another
// writer had touched it), and the flow runs:
//
//	drive to awaiting_commit → change the row → POST /commit run 1:
//	committing → the record's stale check fails → C3: diffing +
//	DiffArgs{Scope:"stale"} (job already completed once: re-enqueued) →
//	re-diff → awaiting_commit (its conflicts_ready is the notification).
//
//	POST /commit run 2 (CommitArgs again: the first commit job completed):
//	committing → the re-diffed record commits with its take_file decision →
//	completed, the subscription's amount back to the file value.
//
// The linked client is not a create, so assertOutcome's created-entity counts
// do not apply here; the committed/not-imported counts and the entity totals
// do, and the amount assertion pins the whole chain.
func TestE2E_StaleRediffRecommit(t *testing.T) {
	env := startE2E(t, "worst")
	id := env.uploadFixture("worst.xlsx")
	env.waitStatus(id, "awaiting_review", 180*time.Second)
	env.doJSON("confirm", http.MethodPost, "/imports/"+id+"/confirm", nil, nil, http.StatusAccepted)
	env.waitStatus(id, "awaiting_matches", 180*time.Second)
	env.decideAll(id, env.fake.exp.Entities)

	// One subscription row of the file, and the client match behind it.
	type subRow struct {
		Client    string `db:"client"`
		StartedAt string `db:"started_at"`
		Amount    string `db:"amount"`
	}
	var sub subRow
	if err := env.db.X.NewQuery(`SELECT r.data->>'client.name' AS client,
			r.data->>'subscription.started_at' AS started_at,
			r.data->>'subscription.amount' AS amount
		FROM staged_rows r JOIN import_sheets s ON s.id = r.import_sheet_id
		WHERE r.import_job_id = {:job}::uuid AND s.role = 'records'
		  AND coalesce(r.data->>'subscription.started_at', '') <> ''
		  AND coalesce(r.data->>'subscription.amount', '') <> ''
		LIMIT 1`).
		Bind(dbx.Params{"job": id}).One(&sub); err != nil {
		t.Fatalf("no subscription row staged: %v", err)
	}

	var matchID string
	if err := env.db.X.NewQuery(`SELECT id::text FROM import_matches
		WHERE import_job_id = {:job}::uuid AND entity = 'client'
		  AND (source_display = {:name} OR {:name} = ANY(variants))
		LIMIT 1`).
		Bind(dbx.Params{"job": id, "name": sub.Client}).Row(&matchID); err != nil {
		t.Fatalf("no client match for %q: %v", sub.Client, err)
	}

	// Pre-seed the client and its subscription (the file's natural key, with
	// the file's own values), then re-decide the match as a link to it.
	// (Test-only SQL: the review handler allows create→link with the entity's
	// id, and the pipeline reads decision/matched_id the same way.)
	var clientID string
	if err := env.db.X.NewQuery(`INSERT INTO clients (name, fee_percentage)
		VALUES ({:name}, 15) RETURNING id::text`).
		Bind(dbx.Params{"name": sub.Client}).Row(&clientID); err != nil {
		t.Fatal(err)
	}
	var subID string
	if err := env.db.X.NewQuery(`INSERT INTO subscriptions (client_id, amount, renewal_day, started_at)
		VALUES ({:client}::uuid, {:amount}::numeric, 15, {:started}::date) RETURNING id::text`).
		Bind(dbx.Params{"client": clientID, "amount": sub.Amount, "started": sub.StartedAt}).
		Row(&subID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.X.NewQuery(`UPDATE import_matches
		SET decision = 'link', matched_id = {:client}::uuid
		WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"client": clientID, "id": matchID}).WithContext(nil).Execute(); err != nil {
		t.Fatal(err)
	}

	env.doJSON("start diff", http.MethodPost, "/imports/"+id+"/diff", nil, nil, http.StatusAccepted)
	env.waitStatus(id, "awaiting_commit", 180*time.Second)

	// The diff found the target (else the whole scenario is void).
	var targets int
	if err := env.db.X.NewQuery(`SELECT count(*) FROM import_records
		WHERE import_job_id = {:job}::uuid AND target_id = {:sub}::uuid`).
		Bind(dbx.Params{"job": id, "sub": subID}).Row(&targets); err != nil {
		t.Fatal(err)
	}
	if targets == 0 {
		t.Fatalf("no record targets the pre-seeded subscription (link match %s)", matchID)
	}

	// The post-diff DB change: another writer touched the target row.
	if _, err := env.db.SQL.Exec(
		`UPDATE subscriptions SET amount = amount + 7777 WHERE id = $1`, subID); err != nil {
		t.Fatal(err)
	}

	// Commit run 1: the stale record is skipped, everything else commits, and
	// C3 hands the stale parts to the scoped re-diff. Awaiting_commit again
	// can only mean the stale path ran: a commit without a caught change
	// would go straight to completed (and the amount assertion would fail).
	env.doJSON("commit", http.MethodPost, "/imports/"+id+"/commit", nil, nil, http.StatusAccepted)
	deadline := time.Now().Add(180 * time.Second)
	for {
		d := env.getImport(id)
		if d.Status == "awaiting_commit" {
			break
		}
		if d.Status == "completed" {
			t.Fatal("import completed without the stale re-diff path")
		}
		if d.Status == "failed" || d.Status == "cancelled" {
			t.Fatalf("import %s while waiting for the stale handover (error: %v)", d.Status, d.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("import still %q after the first commit, waiting for awaiting_commit", d.Status)
		}
		time.Sleep(100 * time.Millisecond)
	}

	// The re-diff recomputed the record: a db_vs_file conflict on the
	// subscription amount (database now amount+7777, file pre-selected).
	var conflicts struct {
		Total int               `json:"total"`
		Items []conflictOutJSON `json:"items"`
	}
	env.doJSON("GET conflicts", http.MethodGet,
		"/imports/"+id+"/conflicts?kind=db_vs_file&limit=200", nil, &conflicts, http.StatusOK)
	amountSeen := false
	for _, c := range conflicts.Items {
		if c.Field == "subscription.amount" {
			amountSeen = true
		}
	}
	if !amountSeen || conflicts.Total == 0 {
		t.Fatalf("stale re-diff produced %d db_vs_file conflicts, none on subscription.amount",
			conflicts.Total)
	}

	// Commit run 2: the re-diffed record commits with its take_file decision,
	// the subscription's amount is back to the file value, and the import is
	// completed.
	env.doJSON("commit again", http.MethodPost, "/imports/"+id+"/commit", nil, nil, http.StatusAccepted)
	env.waitStatus(id, "completed", 180*time.Second)

	var same bool
	if err := env.db.X.NewQuery(`SELECT amount = {:file}::numeric AS same
		FROM subscriptions WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": subID, "file": sub.Amount}).Row(&same); err != nil {
		t.Fatal(err)
	}
	if !same {
		// (The numeric column renders "1500" as "1500.00", so the compare is
		// numeric, not textual.)
		var now string
		_ = env.db.X.NewQuery(`SELECT amount::text FROM subscriptions WHERE id = {:id}::uuid`).
			Bind(dbx.Params{"id": subID}).Row(&now)
		t.Fatalf("stale subscription amount = %q after the re-commit, want the file value %q",
			now, sub.Amount)
	}

	// Same record ground truth as the plain run: everything not blocked
	// commits, the blocked ones are listed (worst: 3 end_before_start + 2
	// renewal_day_out_of_range).
	exp := env.fake.exp
	blockedExpected := exp.Issues["end_before_start"] + exp.Issues["renewal_day_out_of_range"]
	total := int64(exp.Entities.Placements + exp.Entities.Subscriptions + blockedExpected)
	if n := env.countQuery(`SELECT count(*) FROM subscriptions`, nil); n != exp.Entities.Subscriptions {
		t.Fatalf("subscriptions = %d, want %d", n, exp.Entities.Subscriptions)
	}
	report := env.getReport(id)
	if report.Counts.TotalRecords != total {
		t.Fatalf("report total_records %d, want %d", report.Counts.TotalRecords, total)
	}
	if report.Counts.CommittedRecords != total-int64(blockedExpected) {
		t.Fatalf("report committed_records %d, want %d",
			report.Counts.CommittedRecords, total-int64(blockedExpected))
	}
	if len(report.NotImported) != blockedExpected {
		t.Fatalf("report not_imported has %d entries, want %d",
			len(report.NotImported), blockedExpected)
	}
}
