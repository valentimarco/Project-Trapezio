package main

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/brianvoe/gofakeit/v7"
	"github.com/xuri/excelize/v2"

	"gyver/internal/pipeline/plan"
)

type ExpSheet struct {
	Name      string            `json:"name"`
	Role      string            `json:"role"`
	HeaderRow int               `json:"header_row"`
	Columns   map[string]string `json:"columns"`
}

type Expected struct {
	File     string         `json:"file"`
	Sheets   []ExpSheet     `json:"sheets"`
	Entities Entities       `json:"entities"`
	Issues   map[string]int `json:"issues"`
}

type valKind int

const (
	kText valKind = iota
	kMonth
	kDay
	kMoney
	kPct
)

type rowCtx struct {
	idx int
	ref RowRef
	p   *Placement
	cl  *Client
	cd  *Candidate
	am  *AccountManager
	sub *Subscription
}

type colSpec struct {
	header     string
	target     plan.Target
	kind       valKind
	val        func(rc *rowCtx) any
	sparseFrom int // values only from this data row on
}

const (
	wideCols     = 1000
	wideRealCols = 30
)

type renderer struct {
	m      *Model
	rng    *rand.Rand
	fk     *gofakeit.Faker
	f      *excelize.File
	styles map[valKind]int
}

func render(m *Model) (*excelize.File, Expected, error) {
	s := m.Seed + uint64(m.Level)*104729 + 1
	r := &renderer{
		m:   m,
		rng: rand.New(rand.NewPCG(s, s)),
		fk:  gofakeit.New(s),
		f:   excelize.NewFile(),
	}
	if err := r.initStyles(); err != nil {
		return nil, Expected{}, err
	}
	exp := Expected{File: m.Level.String() + ".xlsx", Entities: m.entities(), Issues: m.issues()}
	for i, sm := range m.Sheets {
		if i == 0 {
			if err := r.f.SetSheetName("Sheet1", sm.Name); err != nil {
				return nil, exp, err
			}
		} else if _, err := r.f.NewSheet(sm.Name); err != nil {
			return nil, exp, err
		}
		es, err := r.renderSheet(sm)
		if err != nil {
			return nil, exp, fmt.Errorf("sheet %q: %w", sm.Name, err)
		}
		exp.Sheets = append(exp.Sheets, es)
	}
	return r.f, exp, nil
}

func (r *renderer) initStyles() error {
	r.styles = map[valKind]int{}
	custom := "mm/yyyy"
	defs := map[valKind]excelize.Style{
		kMonth: {CustomNumFmt: &custom},
		kDay:   {NumFmt: 14},
		kMoney: {NumFmt: 4},
		kPct:   {NumFmt: 9},
	}
	for k, d := range defs {
		d := d
		id, err := r.f.NewStyle(&d)
		if err != nil {
			return err
		}
		r.styles[k] = id
	}
	return nil
}

// ---- value formatting (the messiness lives here) ----

func (r *renderer) month(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	if r.m.Level == Best {
		return t
	}
	switch r.rng.IntN(3) {
	case 0:
		return t
	case 1:
		return t.Format("01/2006")
	default:
		return fmt.Sprintf("%s %d", itMonths[t.Month()-1], t.Year())
	}
}

func (r *renderer) day(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	if r.m.Level != Best && r.rng.IntN(3) == 0 {
		return t.Format("02/01/2006")
	}
	return t
}

func itMoney(v float64) string {
	whole := strconv.FormatInt(int64(v), 10)
	var parts []string
	for len(whole) > 3 {
		parts = append([]string{whole[len(whole)-3:]}, parts...)
		whole = whole[:len(whole)-3]
	}
	parts = append([]string{whole}, parts...)
	return fmt.Sprintf("€ %s,%02d", strings.Join(parts, "."), int(v*100+0.5)%100)
}

func (r *renderer) money(v float64, allowK bool) any {
	switch r.m.Level {
	case Best:
		return v
	case Typical:
		switch n := r.rng.IntN(10); {
		case n < 5:
			return v
		case n < 8:
			return itMoney(v)
		default:
			return strconv.Itoa(int(v))
		}
	default:
		switch n := r.rng.IntN(10); {
		case n < 4:
			return v
		case n < 6:
			return itMoney(v)
		case n < 8:
			return strconv.Itoa(int(v))
		case n == 8 && allowK && int(v)%1000 == 0:
			return fmt.Sprintf("%dk", int(v)/1000)
		default:
			return v
		}
	}
}

func (r *renderer) pctKind() valKind {
	if r.m.Level == Best {
		return kPct
	}
	return kText
}

func (r *renderer) pct(p float64) any {
	switch r.m.Level {
	case Best:
		return p / 100
	case Typical:
		if r.rng.IntN(2) == 0 {
			return pctText(p)
		}
		return p
	default:
		switch n := r.rng.IntN(3); {
		case n == 0:
			return p / 100 // 0.125 ...
		case n == 1:
			return p // ... vs 12.5
		default:
			return pctText(p) // "12,5%"
		}
	}
}

// pctText renders a percentage the way an Italian sheet writes it: "12%" or
// "12,5%" (comma decimal), so the percent parser handles comma decimals.
func pctText(p float64) string {
	if p == float64(int(p)) {
		return fmt.Sprintf("%d%%", int(p))
	}
	return strings.ReplaceAll(strconv.FormatFloat(p, 'f', -1, 64), ".", ",") + "%"
}

func (r *renderer) boolVal(b bool) any {
	switch r.m.Level {
	case Best:
		return b
	case Typical:
		if b {
			return "Sì"
		}
		return "No"
	default:
		if !b {
			return nil
		}
		return []string{"Sì", "X", "true"}[r.rng.IntN(3)]
	}
}

func (r *renderer) clientName(c *Client) string {
	if r.m.Level == Best {
		return c.Name
	}
	switch r.rng.IntN(4) {
	case 1:
		return strings.ToUpper(c.Base) + " " + strings.ToLower(strings.ReplaceAll(c.Suffix, ".", ""))
	case 2:
		return strings.ToLower(c.Base)
	default:
		return c.Name
	}
}

func fullName(cd *Candidate, surnameFirst bool) string {
	if cd.Last == "" {
		return cd.First
	}
	if surnameFirst {
		return cd.Last + " " + cd.First
	}
	return cd.First + " " + cd.Last
}

func (r *renderer) extraVal(header string, force bool) any {
	if !force && r.rng.IntN(10) < 3 {
		return nil
	}
	switch header {
	case "Note", "Commenti":
		return noteTexts[r.rng.IntN(len(noteTexts))]
	case "Sede", "Città":
		return r.fk.City()
	case "Telefono":
		return r.fk.Phone()
	case "PO":
		return "PO-" + r.fk.DigitN(6)
	case "CAP":
		return r.fk.DigitN(5)
	default:
		return r.fk.Word()
	}
}

// ---- column builders ----

func hdr(t plan.Target, v int) string { return vocab[t][v%10] }

func (r *renderer) col(t plan.Target, v int, k valKind, val func(rc *rowCtx) any) colSpec {
	return colSpec{header: hdr(t, v), target: t, kind: k, val: val}
}

func (r *renderer) extraCols(names []string) []colSpec {
	var out []colSpec
	for _, n := range names {
		n := n
		out = append(out, colSpec{header: n, target: plan.Extra, val: func(rc *rowCtx) any { return r.extraVal(n, false) }})
	}
	return out
}

func (r *renderer) placementCols(sm *SheetModel) []colSpec {
	v := sm.Idx
	cols := []colSpec{
		r.col(plan.ClientName, v, kText, func(rc *rowCtx) any { return r.clientName(rc.cl) }),
		r.col(plan.AccountManagerName, v, kText, func(rc *rowCtx) any { return rc.am.Name }),
		r.col(plan.PlacementSignedAt, v, kMonth, func(rc *rowCtx) any { return r.month(rc.p.Signed) }),
		r.col(plan.PlacementStartDate, v, kMonth, func(rc *rowCtx) any {
			if rc.ref.Alt {
				return r.month(rc.p.AltStart)
			}
			return r.month(rc.p.Start)
		}),
		r.col(plan.PlacementEndDate, v, kMonth, func(rc *rowCtx) any { return r.month(rc.p.End) }),
		r.col(plan.PlacementRAL, v, kMoney, func(rc *rowCtx) any {
			if rc.p.RALMissing {
				return nil
			}
			return r.money(rc.p.RAL, true)
		}),
		r.col(plan.PlacementFeePercent, v, r.pctKind(), func(rc *rowCtx) any { return r.pct(rc.p.FeePct) }),
		r.col(plan.PlacementFeeAmount, v, kMoney, func(rc *rowCtx) any { return r.money(rc.p.FeeAmount, false) }),
		r.col(plan.PlacementFeeInvoiced, v, kText, func(rc *rowCtx) any { return r.boolVal(rc.p.Invoiced) }),
	}
	if sm.PairNames {
		cols = append(cols,
			colSpec{header: pairFirst[sm.PairVariant], target: plan.CandidateFirstName, val: func(rc *rowCtx) any { return rc.cd.First }},
			colSpec{header: pairLast[sm.PairVariant], target: plan.CandidateLastName, val: func(rc *rowCtx) any {
				if rc.cd.Last == "" {
					return nil
				}
				return rc.cd.Last
			}},
		)
	} else {
		cols = append(cols, r.col(plan.CandidateFullName, v, kText, func(rc *rowCtx) any { return fullName(rc.cd, sm.SurnameFirst) }))
	}
	if v%2 == 0 {
		cols = append(cols, r.col(plan.CandidateMainRole, v, kText, func(rc *rowCtx) any { return rc.cd.MainRole }))
	}
	if v%3 == 1 {
		cols = append(cols, r.col(plan.CandidateNationality, v, kText, func(rc *rowCtx) any { return rc.cd.Nationality }))
	}
	if v == 5 || v == 9 {
		cols = append(cols, r.col(plan.CandidateBirthDate, v, kDay, func(rc *rowCtx) any { return r.day(rc.cd.Birth) }))
	}
	if v%4 == 3 {
		cols = append(cols, r.col(plan.AccountManagerEmail, v, kText, func(rc *rowCtx) any { return rc.am.Email }))
	}
	if v%3 == 0 {
		cols = append(cols,
			r.col(plan.InvoiceNumber, v, kText, func(rc *rowCtx) any {
				if !rc.p.Invoiced {
					return nil
				}
				return rc.p.InvNumber
			}),
			r.col(plan.InvoiceIssuedAt, v, kDay, func(rc *rowCtx) any {
				if !rc.p.Invoiced {
					return nil
				}
				return r.day(rc.p.InvDate)
			}),
		)
	}

	switch {
	case sm.Wide:
		// pad with extras up to exactly 30 real columns
		for k := 0; len(cols) < wideRealCols; k++ {
			cols = append(cols, r.extraCols([]string{extraHeaders[k]})...)
		}
	case sm.SparsePO:
		po := colSpec{header: "PO", target: plan.Extra, sparseFrom: 1000, val: func(rc *rowCtx) any { return r.extraVal("PO", true) }}
		cols = append(cols, po)
		cols = append(cols, r.extraCols([]string{"Note"})...)
	default:
		var names []string
		seen := map[string]bool{}
		for k := 0; k <= v%3; k++ {
			n := extraHeaders[(v*2+k)%5]
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
		cols = append(cols, r.extraCols(names)...)
	}
	return cols
}

func (r *renderer) subscriptionCols(sm *SheetModel) []colSpec {
	sv := int(r.m.Level) * 3
	return append([]colSpec{
		r.col(plan.ClientName, sm.Idx, kText, func(rc *rowCtx) any { return r.clientName(rc.cl) }),
		r.col(plan.SubscriptionAmount, sv, kMoney, func(rc *rowCtx) any { return r.money(rc.sub.Amount, false) }),
		r.col(plan.SubscriptionRenewDay, sv, kText, func(rc *rowCtx) any { return rc.sub.Day }),
		r.col(plan.SubscriptionStartedAt, sv, kMonth, func(rc *rowCtx) any { return r.month(rc.sub.Started) }),
		r.col(plan.SubscriptionCancelled, sv, kMonth, func(rc *rowCtx) any { return r.month(rc.sub.Cancelled) }),
	}, r.extraCols([]string{"Note"})...)
}

func (r *renderer) registryCols(sm *SheetModel) []colSpec {
	v := sm.Idx
	return append([]colSpec{
		r.col(plan.ClientName, v, kText, func(rc *rowCtx) any { return r.clientName(rc.cl) }),
		r.col(plan.ClientFeePercentage, v, r.pctKind(), func(rc *rowCtx) any { return r.pct(rc.cl.FeePct) }),
		r.col(plan.ClientCourtesyEmails, v, kText, func(rc *rowCtx) any { return strings.Join(rc.cl.Emails, "; ") }),
		r.col(plan.ClientRequiresPO, v, kText, func(rc *rowCtx) any { return r.boolVal(rc.cl.RequiresPO) }),
	}, r.extraCols([]string{"Sede"})...)
}

// ---- sheet rendering ----

func (r *renderer) renderSheet(sm *SheetModel) (ExpSheet, error) {
	es := ExpSheet{Name: sm.Name, Role: string(plan.RoleSkip), Columns: map[string]string{}}
	m := r.m
	switch sm.Kind {
	case KindEmpty:
		return es, nil
	case KindNote:
		for i, l := range noteSheetLines {
			if l != "" {
				_ = r.f.SetCellValue(sm.Name, cell(0, i+1), l)
			}
		}
		return es, nil
	case KindPivot:
		return es, r.renderPivot(sm)
	}

	var cols []colSpec
	var rows []*rowCtx
	switch sm.Kind {
	case KindPlacements:
		cols = r.placementCols(sm)
		for i, ref := range sm.Rows {
			p := &m.Placements[ref.P]
			rows = append(rows, &rowCtx{idx: i, ref: ref, p: p, cl: &m.Clients[p.Client], cd: &m.Candidates[p.Cand], am: &m.AMs[p.AM]})
		}
	case KindSubscriptions:
		cols = r.subscriptionCols(sm)
		for i := range m.Subs {
			rows = append(rows, &rowCtx{idx: i, sub: &m.Subs[i], cl: &m.Clients[m.Subs[i].Client]})
		}
	case KindRegistry:
		cols = r.registryCols(sm)
		for i := range m.Clients {
			rows = append(rows, &rowCtx{idx: i, cl: &m.Clients[i]})
		}
	}

	r.rng.Shuffle(len(cols), func(i, j int) { cols[i], cols[j] = cols[j], cols[i] })
	if m.Level == Typical {
		for k := 0; k < 3; k++ {
			at := r.rng.IntN(len(cols)) // never last: a trailing pad would not exist in the file
			cols = append(cols, colSpec{})
			copy(cols[at+1:], cols[at:])
			cols[at] = colSpec{target: plan.Ignore}
		}
	}

	positions := make([]int, len(cols))
	for i := range positions {
		positions[i] = i
	}
	if sm.Wide {
		positions = r.widePositions(len(cols))
	}

	es.Role = string(plan.RoleRecords)
	es.HeaderRow = sm.TitleRows + 1
	titles := []string{"Report placement - uso interno", "Aggiornato al 30/09/2026", "Fonte: gestionale HR"}
	for i := 0; i < sm.TitleRows; i++ {
		_ = r.f.SetCellValue(sm.Name, cell(0, i+1), titles[i])
	}

	seen := map[string]bool{}
	for ci, c := range cols {
		pos := positions[ci]
		if c.header != "" {
			if seen[c.header] {
				return es, fmt.Errorf("duplicate header %q", c.header)
			}
			seen[c.header] = true
			es.Columns[c.header] = string(c.target)
			if err := r.f.SetCellValue(sm.Name, cell(pos, es.HeaderRow), c.header); err != nil {
				return es, err
			}
		}
	}
	// Row-major so random draws follow reading order.
	for _, rc := range rows {
		for ci, c := range cols {
			if c.val == nil || rc.idx < c.sparseFrom {
				continue
			}
			v := c.val(rc)
			if v == nil {
				continue
			}
			if err := r.f.SetCellValue(sm.Name, cell(positions[ci], es.HeaderRow+1+rc.idx), v); err != nil {
				return es, err
			}
		}
	}
	for ci, c := range cols {
		if c.kind == kText || c.val == nil {
			continue
		}
		name, _ := excelize.ColumnNumberToName(positions[ci] + 1)
		if err := r.f.SetColStyle(sm.Name, name, r.styles[c.kind]); err != nil {
			return es, err
		}
	}
	if sm.Wide {
		last, _ := excelize.ColumnNumberToName(wideCols)
		_ = r.f.SetColWidth(sm.Name, "A", last, 12)
	}
	return es, nil
}

// widePositions scatters n real columns over 1,000 slots; 3, 47, 212, 980 are fixed.
func (r *renderer) widePositions(n int) []int {
	used := map[int]bool{3: true, 47: true, 212: true, 980: true}
	pos := []int{3, 47, 212, 980}
	for len(pos) < n {
		p := r.rng.IntN(wideCols)
		if !used[p] {
			used[p] = true
			pos = append(pos, p)
		}
	}
	sort.Ints(pos)
	return pos
}

func (r *renderer) renderPivot(sm *SheetModel) error {
	head := []any{"Cliente"}
	for _, mn := range itMonths {
		head = append(head, mn[:3])
	}
	head = append(head, "Totale")
	for i, h := range head {
		_ = r.f.SetCellValue(sm.Name, cell(i, 1), h)
	}
	totals := map[int]*[12]float64{}
	for _, p := range r.m.Placements {
		if !p.Valid() {
			continue
		}
		t := totals[p.Client]
		if t == nil {
			t = &[12]float64{}
			totals[p.Client] = t
		}
		t[p.Signed.Month()-1] += p.FeeAmount
	}
	row := 2
	for ci := range r.m.Clients {
		t := totals[ci]
		if t == nil {
			continue
		}
		_ = r.f.SetCellValue(sm.Name, cell(0, row), r.m.Clients[ci].Name)
		sum := 0.0
		for k, v := range t {
			if v != 0 {
				_ = r.f.SetCellValue(sm.Name, cell(k+1, row), v)
			}
			sum += v
		}
		_ = r.f.SetCellValue(sm.Name, cell(13, row), sum)
		if row++; row > 25 {
			break
		}
	}
	return nil
}

func cell(col0, row int) string {
	n, _ := excelize.CoordinatesToCellName(col0+1, row)
	return n
}

// writeLarge writes large.xlsx with the stream writer: rows x 1,000 columns, 970 empty.
func writeLarge(path string, rows int) error {
	f := excelize.NewFile()
	defer f.Close()
	sw, err := f.NewStreamWriter("Sheet1")
	if err != nil {
		return err
	}
	rng := rand.New(rand.NewPCG(7, 7))
	used := map[int]bool{}
	pos := []int{3, 47, 212, 980}
	for _, p := range pos {
		used[p] = true
	}
	for len(pos) < wideRealCols {
		if p := rng.IntN(wideCols); !used[p] {
			used[p] = true
			pos = append(pos, p)
		}
	}
	sort.Ints(pos)
	row := make([]any, pos[len(pos)-1]+1)
	for i, p := range pos {
		row[p] = fmt.Sprintf("Colonna %d", i+1)
	}
	if err := sw.SetRow("A1", row); err != nil {
		return err
	}
	for r := 2; r <= rows; r++ {
		for i, p := range pos {
			if i%3 == 0 {
				row[p] = float64(r*(i+1)%100000) / 10
			} else {
				row[p] = "v" + strconv.Itoa(r+i)
			}
		}
		name, _ := excelize.CoordinatesToCellName(1, r)
		if err := sw.SetRow(name, row); err != nil {
			return err
		}
	}
	if err := sw.Flush(); err != nil {
		return err
	}
	return f.SaveAs(path)
}
