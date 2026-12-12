package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

const testSeed = 42

var workbookNames = []string{"best", "typical", "worst"}

func gen(t *testing.T, seed uint64) string {
	t.Helper()
	dir := t.TempDir()
	if err := generate(dir, seed); err != nil {
		t.Fatalf("generate: %v", err)
	}
	return dir
}

func loadExpected(t *testing.T, dir, name string) Expected {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name+".expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var e Expected
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func openWB(t *testing.T, dir, name string) *excelize.File {
	t.Helper()
	f, err := excelize.OpenFile(filepath.Join(dir, name+".xlsx"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestGenerate_TenSheetsEach(t *testing.T) {
	dir := gen(t, testSeed)
	for _, n := range workbookNames {
		f := openWB(t, dir, n)
		if got := len(f.GetSheetList()); got != 10 {
			t.Errorf("%s: %d sheets, want 10", n, got)
		}
		if e := loadExpected(t, dir, n); len(e.Sheets) != 10 {
			t.Errorf("%s: expected json lists %d sheets, want 10", n, len(e.Sheets))
		}
	}
}

func TestGenerate_HeaderVocabularyDiffers(t *testing.T) {
	dir := gen(t, testSeed)
	for _, n := range workbookNames {
		e := loadExpected(t, dir, n)
		seen := map[string]string{}
		count := 0
		for _, s := range e.Sheets {
			for h, tg := range s.Columns {
				if tg != "placement.ral" {
					continue
				}
				count++
				if prev, dup := seen[h]; dup {
					t.Errorf("%s: RAL header %q used on both %q and %q", n, h, prev, s.Name)
				}
				seen[h] = s.Name
			}
		}
		if count < 5 {
			t.Errorf("%s: only %d sheets with a RAL column", n, count)
		}
	}
}

func TestGenerate_Deterministic(t *testing.T) {
	a, b := gen(t, testSeed), gen(t, testSeed)
	for _, n := range workbookNames {
		ja, _ := os.ReadFile(filepath.Join(a, n+".expected.json"))
		jb, _ := os.ReadFile(filepath.Join(b, n+".expected.json"))
		if string(ja) != string(jb) {
			t.Errorf("%s: expected json differs between runs", n)
		}
		fa, fb := openWB(t, a, n), openWB(t, b, n)
		if !reflect.DeepEqual(fa.GetSheetList(), fb.GetSheetList()) {
			t.Fatalf("%s: sheet lists differ", n)
		}
		for _, s := range fa.GetSheetList() {
			ra, _ := fa.GetRows(s)
			rb, _ := fb.GetRows(s)
			if !reflect.DeepEqual(ra, rb) {
				t.Errorf("%s/%s: cells differ between runs", n, s)
			}
		}
	}
	c := gen(t, testSeed+1)
	jc, _ := os.ReadFile(filepath.Join(c, "typical.expected.json"))
	ja, _ := os.ReadFile(filepath.Join(a, "typical.expected.json"))
	if string(jc) == string(ja) {
		t.Errorf("different seed produced identical expected json")
	}
}

func TestGenerate_ExpectedMatchesModel(t *testing.T) {
	dir := gen(t, testSeed)

	best := loadExpected(t, dir, "best")
	for code, n := range best.Issues {
		if n != 0 {
			t.Errorf("best: issue %s = %d, want 0", code, n)
		}
	}

	typ := loadExpected(t, dir, "typical")
	if typ.Issues["ral_missing"] == 0 {
		t.Errorf("typical: expected ral_missing > 0")
	}

	worst := loadExpected(t, dir, "worst")
	if worst.Issues["end_before_start"] != 3 {
		t.Errorf("worst end_before_start = %d, want 3", worst.Issues["end_before_start"])
	}
	if worst.Issues["renewal_day_out_of_range"] != 2 {
		t.Errorf("worst renewal_day_out_of_range = %d, want 2", worst.Issues["renewal_day_out_of_range"])
	}
	if worst.Issues["name_ambiguous"] == 0 {
		t.Errorf("worst: expected name_ambiguous > 0")
	}

	m := buildModel(Worst, testSeed)
	keys := map[string]bool{}
	refs := 0
	for _, sh := range m.Sheets {
		for _, r := range sh.Rows {
			refs++
			p := m.Placements[r.P]
			if p.Valid() {
				keys[m.naturalKey(p)] = true
			}
		}
	}
	if worst.Entities.Placements != len(keys) {
		t.Errorf("worst placements = %d, model distinct keys = %d", worst.Entities.Placements, len(keys))
	}
	if refs-len(m.Placements) != 10 {
		t.Errorf("worst: %d rendered rows vs %d placements, want exactly 10 repeats", refs, len(m.Placements))
	}
	if worst.Entities.Clients != len(m.Clients) {
		t.Errorf("worst client count does not match model")
	}
}

// A candidate counts if it is identifiable from at least one of its rows, or if
// some of its rows will produce an entity after name resolution. A candidate
// whose ONLY rows are name_ambiguous cannot be created (candidates.first_name /
// last_name are NOT NULL) and must not count.
func TestGenerate_CandidateCountRule(t *testing.T) {
	dir := gen(t, testSeed)
	for _, lv := range levels {
		e := loadExpected(t, dir, lv.String())
		m := buildModel(lv, testSeed)
		identifiable := map[int]bool{}
		for _, sh := range m.Sheets {
			for _, r := range sh.Rows {
				if p := m.Placements[r.P]; !p.Ambiguous {
					identifiable[p.Cand] = true
				}
			}
		}
		want := 0
		for i := range m.Candidates {
			if identifiable[i] {
				want++
			}
		}
		if e.Entities.Candidates != want {
			t.Errorf("%s: candidates = %d, want %d", lv, e.Entities.Candidates, want)
		}
	}
	// worst: the ambiguous-only candidates exist in the model but not in the count.
	e := loadExpected(t, dir, "worst")
	m := buildModel(Worst, testSeed)
	identifiable := map[int]bool{}
	ambiguous := map[int]bool{}
	for _, sh := range m.Sheets {
		for _, r := range sh.Rows {
			p := m.Placements[r.P]
			if p.Ambiguous {
				ambiguous[p.Cand] = true
			} else {
				identifiable[p.Cand] = true
			}
		}
	}
	ambiguousOnly := 0
	for i := range m.Candidates {
		if ambiguous[i] && !identifiable[i] {
			ambiguousOnly++
		}
	}
	if ambiguousOnly == 0 {
		t.Fatal("expected worst to have ambiguous-only candidates")
	}
	if e.Entities.Candidates != len(m.Candidates)-ambiguousOnly {
		t.Errorf("worst candidates = %d, want %d (%d ambiguous-only excluded)",
			e.Entities.Candidates, len(m.Candidates)-ambiguousOnly, ambiguousOnly)
	}
}

// Every expected JSON must state all 8 issue codes, zeros included.
func TestGenerate_AllEightIssueCodes(t *testing.T) {
	dir := gen(t, testSeed)
	for _, n := range workbookNames {
		e := loadExpected(t, dir, n)
		for _, c := range allIssueCodes {
			if _, ok := e.Issues[c]; !ok {
				t.Errorf("%s: missing issue code %q", n, c)
			}
		}
		if len(e.Issues) != len(allIssueCodes) {
			t.Errorf("%s: %d issue codes, want %d", n, len(e.Issues), len(allIssueCodes))
		}
	}
	best := loadExpected(t, dir, "best")
	for c, v := range best.Issues {
		if v != 0 {
			t.Errorf("best: %s = %d, want 0", c, v)
		}
	}
}

// typical and worst must exercise the parsers on comma decimals: money columns
// carry cents and percent columns carry fractional values (also as text like
// "12,5%"), without producing any new issue code.
func TestGenerate_CommaDecimalsAndFractionalPercents(t *testing.T) {
	dir := gen(t, testSeed)
	moneyTargets := map[string]bool{
		"placement.ral": true, "placement.fee_amount": true, "subscription.amount": true,
	}
	pctTargets := map[string]bool{
		"placement.fee_percentage": true, "client.fee_percentage": true,
	}
	reItMoney := regexp.MustCompile(`^€?\s?\d{1,3}(\.\d{3})*,\d{2}$`) // "€ 34.500,25"
	reRawFrac := regexp.MustCompile(`^\d+\.(\d{1,2})$`)               // unstyled float 34500.25 / 12.5
	rePctText := regexp.MustCompile(`^\d+,\d+%$`)                     // "12,5%"
	hasCents := func(v string) bool {
		if m := reItMoney.FindStringSubmatch(strings.TrimPrefix(v, "€ ")); m != nil {
			return !strings.HasSuffix(v, ",00")
		}
		if m := reRawFrac.FindStringSubmatch(v); m != nil {
			return m[1] != "0" && m[1] != "00"
		}
		return false
	}
	for _, n := range []string{"typical", "worst"} {
		e := loadExpected(t, dir, n)
		f := openWB(t, dir, n)
		moneyCents, pctText := 0, 0
		for _, sh := range e.Sheets {
			if sh.Role != "records" {
				continue
			}
			rows, err := f.GetRows(sh.Name)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) < sh.HeaderRow {
				continue
			}
			hdr := rows[sh.HeaderRow-1]
			moneyCols, pctCols := []int{}, []int{}
			for i, h := range hdr {
				tg := sh.Columns[h]
				if moneyTargets[tg] {
					moneyCols = append(moneyCols, i)
				}
				if pctTargets[tg] {
					pctCols = append(pctCols, i)
				}
			}
			for _, r := range rows[sh.HeaderRow:] {
				for _, ci := range moneyCols {
					if ci < len(r) && hasCents(r[ci]) {
						moneyCents++
					}
				}
				for _, ci := range pctCols {
					if ci < len(r) && rePctText.MatchString(r[ci]) {
						pctText++
					}
				}
			}
		}
		if moneyCents == 0 {
			t.Errorf("%s: no money cell with cents found", n)
		}
		if pctText == 0 {
			t.Errorf("%s: no fractional percent text cell (e.g. 12,5%%) found", n)
		}
		// No new issue codes: the comma decimals must parse cleanly.
		exp := loadExpected(t, dir, n)
		for _, c := range []string{"fee_mismatch", "invoiced_amount_unknown", "date_unparseable", "subscription_incomplete"} {
			if exp.Issues[c] != 0 {
				t.Errorf("%s: %s = %d, want 0 (comma decimals must stay parseable)", n, c, exp.Issues[c])
			}
		}
	}
}

func TestGenerate_WorstWideSheet(t *testing.T) {
	dir := gen(t, testSeed)
	e := loadExpected(t, dir, "worst")
	f := openWB(t, dir, "worst")
	sh := e.Sheets[1]
	rows, err := f.GetRows(sh.Name)
	if err != nil {
		t.Fatal(err)
	}
	last := 0
	for _, r := range rows {
		if len(r) > last {
			last = len(r)
		}
	}
	if last < 980 {
		t.Errorf("last used column = %d, want >= 980", last)
	}
	nonEmpty := 0
	for _, c := range rows[sh.HeaderRow-1] {
		if c != "" {
			nonEmpty++
		}
	}
	if nonEmpty != 30 {
		t.Errorf("non-empty header cells = %d, want 30", nonEmpty)
	}
	if len(sh.Columns) != 30 {
		t.Errorf("expected json lists %d columns, want 30", len(sh.Columns))
	}
}

func TestGenerate_WorstLongSheetSparsePO(t *testing.T) {
	dir := gen(t, testSeed)
	e := loadExpected(t, dir, "worst")
	f := openWB(t, dir, "worst")
	sh := e.Sheets[2]
	if sh.HeaderRow != 4 {
		t.Fatalf("header_row = %d, want 4 (3 title rows)", sh.HeaderRow)
	}
	rows, _ := f.GetRows(sh.Name)
	hdr := rows[sh.HeaderRow-1]
	po := -1
	for i, h := range hdr {
		if h == "PO" {
			po = i
		}
	}
	if po < 0 {
		t.Fatal("no PO column")
	}
	data := rows[sh.HeaderRow:]
	if len(data) != 1600 {
		t.Fatalf("%d data rows, want 1600", len(data))
	}
	cell := func(r []string) string {
		if po < len(r) {
			return r[po]
		}
		return ""
	}
	for i := 0; i < 1000; i++ {
		if cell(data[i]) != "" {
			t.Fatalf("PO filled at data row %d, want empty for first 1000", i)
		}
	}
	for i := 1000; i < 1600; i++ {
		if cell(data[i]) == "" {
			t.Fatalf("PO empty at data row %d, want filled after 1000", i)
		}
	}
}

func TestGenerate_TypicalHasThreeEmptyColumns(t *testing.T) {
	dir := gen(t, testSeed)
	e := loadExpected(t, dir, "typical")
	f := openWB(t, dir, "typical")
	for _, sh := range e.Sheets {
		if sh.Role != "records" {
			continue
		}
		rows, _ := f.GetRows(sh.Name)
		rows = rows[sh.HeaderRow-1:] // title rows are not part of the table
		width := 0
		for _, r := range rows {
			if len(r) > width {
				width = len(r)
			}
		}
		empty := 0
		for c := 0; c < width; c++ {
			blank := true
			for _, r := range rows {
				if c < len(r) && r[c] != "" {
					blank = false
					break
				}
			}
			if blank {
				empty++
			}
		}
		if empty < 3 {
			t.Errorf("typical/%s: %d empty columns, want >= 3", sh.Name, empty)
		}
	}
}

func TestGenerate_RolesAndSkipSheets(t *testing.T) {
	dir := gen(t, testSeed)
	w := loadExpected(t, dir, "worst")
	skips := 0
	for _, s := range w.Sheets {
		if s.Role == "skip" {
			skips++
			if len(s.Columns) != 0 {
				t.Errorf("skip sheet %q has columns", s.Name)
			}
		}
	}
	if skips != 3 {
		t.Errorf("worst has %d skip sheets, want 3 (Note, empty, pivot)", skips)
	}
}
