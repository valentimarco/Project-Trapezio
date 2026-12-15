package main

// Ground-truth model of a generated workbook.
//
// The expected JSON is derived from this model only, never from re-reading the
// rendered file. Counting rules (the "merge semantics" of the import pipeline):
//
//   - clients: distinct companies. Name variants ("ACME spa" / "Acme S.p.A." /
//     "acme") of one company count once.
//   - candidates: a candidate counts if it is identifiable from at least one of
//     its rows, or if some of its rows will produce an entity after name
//     resolution. A candidate whose ONLY rows are name_ambiguous cannot be
//     created (candidates.first_name / last_name are NOT NULL) and does not
//     count: the pipeline has nothing to write for it.
//   - placements: distinct natural keys (client + candidate + signed_at). The
//     same placement repeated on two sheets (worst) counts once. Placements that
//     will NOT be importable (end_before_start, name_ambiguous) are excluded.
//   - subscriptions: one per client; rows with renewal_day out of range are
//     excluded.
//   - issues: one count per distinct offending placement / subscription, with
//     every known code present, zeros included.
//     ral_missing counts placements whose RAL cell is blank; flagged rows carry
//     exactly one issue so counts never overlap.
//
// Skip sheets (Note, empty, pivot) have role "skip" and header_row 0.

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"time"
)

type Level int

const (
	Best Level = iota
	Typical
	Worst
)

var levels = []Level{Best, Typical, Worst}

func (l Level) String() string { return [...]string{"best", "typical", "worst"}[l] }

type Client struct {
	Base, Suffix string
	Name         string // canonical: "Base Suffix"
	FeePct       float64
	Emails       []string
	RequiresPO   bool
}

type Candidate struct {
	First, Last string // Last == "" -> one-token (ambiguous) name
	Nationality string
	MainRole    string
	Birth       time.Time
}

type AccountManager struct{ Name, Email string }

type Placement struct {
	Client, Cand, AM int
	Signed           time.Time
	Start, End       time.Time // End zero = no end date
	AltStart         time.Time // non-zero: start_date the repeated copy disagrees with
	RAL              float64
	FeePct           float64
	FeeAmount        float64
	Invoiced         bool
	InvNumber        string
	InvDate          time.Time

	RALMissing     bool
	EndBeforeStart bool
	Ambiguous      bool
}

// Valid reports whether the importer will accept the placement.
func (p Placement) Valid() bool { return !p.EndBeforeStart && !p.Ambiguous }

type Subscription struct {
	Client             int
	Amount             float64
	Day                int
	Started, Cancelled time.Time
}

func (s Subscription) Valid() bool { return s.Day >= 1 && s.Day <= 28 }

type SheetKind int

const (
	KindPlacements SheetKind = iota
	KindSubscriptions
	KindRegistry
	KindPivot
	KindNote
	KindEmpty
)

type RowRef struct {
	P   int
	Alt bool // render the disagreeing AltStart
}

type SheetModel struct {
	Idx          int
	Name         string
	Kind         SheetKind
	Rows         []RowRef
	PairNames    bool
	PairVariant  int
	SurnameFirst bool
	TitleRows    int
	Wide         bool // 1,000 columns, 30 real
	SparsePO     bool // PO column empty for the first 1,000 rows
}

type Model struct {
	Level      Level
	Seed       uint64
	Clients    []Client
	Candidates []Candidate
	AMs        []AccountManager
	Placements []Placement
	Subs       []Subscription
	Sheets     []*SheetModel
}

func (m *Model) naturalKey(p Placement) string {
	return fmt.Sprintf("%d|%d|%s", p.Client, p.Cand, p.Signed.Format("2006-01"))
}

func month(y, mo int) time.Time { return time.Date(y, time.Month(mo), 1, 0, 0, 0, 0, time.UTC) }

func addMonths(t time.Time, n int) time.Time { return t.AddDate(0, n, 0) }

func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

type levelParams struct {
	sheetRows              map[int]int // own placements per placement sheet index
	clients, ams           int
	subs                   int
	ralMissingPct          int // per mille of placements
	ambiguous, endBefore   int
	badRenewal             int
	repeats, repeatDiffers int
}

func paramsFor(l Level, rng *rand.Rand) levelParams {
	switch l {
	case Worst:
		return levelParams{
			sheetRows: map[int]int{0: 80, 1: 60, 2: 1600, 3: 60, 5: 70},
			clients:   180, ams: 15, subs: 60, ralMissingPct: 30,
			ambiguous: 4, endBefore: 3, badRenewal: 2, repeats: 10, repeatDiffers: 4,
		}
	case Typical:
		rows := map[int]int{}
		for _, i := range []int{0, 1, 2, 3, 4, 5, 6, 9} {
			rows[i] = 50 + rng.IntN(51)
		}
		return levelParams{sheetRows: rows, clients: 50, ams: 8, subs: 40, ralMissingPct: 50}
	default:
		rows := map[int]int{}
		for _, i := range []int{0, 1, 2, 3, 4, 5, 6, 9} {
			rows[i] = 50 + rng.IntN(31)
		}
		return levelParams{sheetRows: rows, clients: 40, ams: 6, subs: 40}
	}
}

// coverAssign gives each of total placements an entity in [0,pool), making sure
// every entity is used at least once. fixed overrides specific positions.
func coverAssign(rng *rand.Rand, total, pool int, fixed map[int]int) []int {
	out := make([]int, total)
	perm := rng.Perm(pool)
	k := 0
	for i := range out {
		if v, ok := fixed[i]; ok {
			out[i] = v
			continue
		}
		if k < len(perm) {
			out[i] = perm[k]
			k++
		} else {
			out[i] = rng.IntN(pool)
		}
	}
	return out
}

func buildModel(level Level, seed uint64) *Model {
	s := seed + uint64(level)*7919
	rng := rand.New(rand.NewPCG(s, s))
	pr := paramsFor(level, rng)
	m := &Model{Level: level, Seed: seed}

	// Sheet skeleton: 0-6 placements, 7 subscriptions, 8 registry, 9 placements/pivot.
	for i := 0; i < 10; i++ {
		sh := &SheetModel{Idx: i, Name: sheetNamesPlacement[i], Kind: KindPlacements}
		switch i {
		case 7:
			sh.Kind = KindSubscriptions
		case 8:
			sh.Kind = KindRegistry
		}
		m.Sheets = append(m.Sheets, sh)
	}
	m.Sheets[9].PairNames, m.Sheets[9].PairVariant = true, 9
	if level == Worst {
		m.Sheets[4].Kind, m.Sheets[4].Name = KindNote, "Note"
		m.Sheets[6].Kind, m.Sheets[6].Name = KindEmpty, "Vuoto"
		m.Sheets[9].Kind, m.Sheets[9].Name, m.Sheets[9].PairNames = KindPivot, "Riepilogo", false
		m.Sheets[5].PairNames, m.Sheets[5].PairVariant = true, 8
		m.Sheets[1].Wide = true
		m.Sheets[1].SurnameFirst = true
		m.Sheets[2].SurnameFirst = true
		m.Sheets[2].TitleRows = 3
		m.Sheets[2].SparsePO = true
	}
	if level == Typical {
		for _, i := range []int{0, 2, 4, 6, 8} {
			m.Sheets[i].TitleRows = 1 + (i/2)%2
		}
	}

	// Placement counts and global index bases per sheet.
	base := map[int]int{}
	total := 0
	for i := 0; i < 10; i++ {
		if m.Sheets[i].Kind != KindPlacements {
			continue
		}
		base[i] = total
		total += pr.sheetRows[i]
	}

	// Entities.
	m.AMs = makeAMs(rng, pr.ams)
	m.Clients = makeClients(rng, pr.clients, level)
	normalCands := (total*9 + 9) / 10
	m.Candidates = makeCandidates(rng, normalCands)
	fixedCand := map[int]int{}
	ambiguousAt := map[int]bool{}
	endBeforeAt := map[int]bool{}
	if level == Worst {
		used := map[string]bool{}
		for k := 0; k < pr.ambiguous; k++ {
			name := firstNames[(k*17+3)%len(firstNames)]
			for used[name] {
				name += "x"
			}
			used[name] = true
			m.Candidates = append(m.Candidates, Candidate{First: name, Nationality: "Italiana", MainRole: roles[k], Birth: time.Date(1990, 1, 10+k, 0, 0, 0, 0, time.UTC)})
			at := base[2] + 100 + k
			fixedCand[at] = normalCands + k
			ambiguousAt[at] = true
		}
		for k := 0; k < pr.endBefore; k++ {
			endBeforeAt[base[2]+300+k*7] = true
		}
	}
	candOf := coverAssign(rng, total, normalCands, fixedCand)
	clientOf := coverAssign(rng, total, len(m.Clients), nil)
	amOf := coverAssign(rng, total, len(m.AMs), nil)

	// Placements, in sheet order.
	keys := map[string]bool{}
	m.Placements = make([]Placement, total)
	for i := range m.Placements {
		p := &m.Placements[i]
		p.Client, p.Cand, p.AM = clientOf[i], candOf[i], amOf[i]
		cl := m.Clients[p.Client]
		p.Signed = month(2024, 1+rng.IntN(33)) // normalises into 2024-2026
		for keys[m.naturalKey(*p)] {
			p.Signed = addMonths(p.Signed, 1)
		}
		keys[m.naturalKey(*p)] = true
		p.Start = addMonths(p.Signed, 1+rng.IntN(2))
		if level == Best || rng.IntN(10) < 7 {
			p.End = addMonths(p.Start, 6+rng.IntN(19))
		}
		p.RAL = float64(56+rng.IntN(80)) * 500 // 28.000 .. 67.500
		if level != Best {
			// Quarter-cent RALs: exact binary fractions, so rendering and the
			// fee arithmetic stay exact.
			switch rng.IntN(4) {
			case 0:
				p.RAL += 0.25
			case 1:
				p.RAL += 0.5
			case 2:
				p.RAL += 0.75
			}
		}
		p.FeePct = cl.FeePct
		p.FeeAmount = math.Round(p.RAL*float64(p.FeePct)/100*100) / 100
		if rng.IntN(10) < 6 {
			p.Invoiced = true
			p.InvNumber = fmt.Sprintf("FT-%d/%04d", p.Start.Year(), 1+rng.IntN(9000))
			p.InvDate = time.Date(p.Start.Year(), p.Start.Month(), 1+rng.IntN(27), 0, 0, 0, 0, time.UTC)
		}
		switch {
		case ambiguousAt[i]:
			p.Ambiguous = true
		case endBeforeAt[i]:
			p.EndBeforeStart = true
			p.End = addMonths(p.Start, -(1 + rng.IntN(3)))
		}
	}

	// Rows per sheet; repeats (worst): placements 5..14 of sheet 0 reappear on sheet 3.
	repeat := map[int]bool{}
	for i := 0; i < 10; i++ {
		sh := m.Sheets[i]
		if sh.Kind != KindPlacements {
			continue
		}
		for k := 0; k < pr.sheetRows[i]; k++ {
			sh.Rows = append(sh.Rows, RowRef{P: base[i] + k})
		}
	}
	if level == Worst {
		for k := 0; k < pr.repeats; k++ {
			pi := base[0] + 5 + k
			repeat[pi] = true
			ref := RowRef{P: pi}
			if k < pr.repeatDiffers {
				m.Placements[pi].AltStart = addMonths(m.Placements[pi].Start, 1)
				ref.Alt = true
			}
			m.Sheets[3].Rows = append(m.Sheets[3].Rows, ref)
		}
	}

	// ral_missing on rows that carry no other flag and are not repeated.
	for i := range m.Placements {
		p := &m.Placements[i]
		if pr.ralMissingPct > 0 && p.Valid() && !repeat[i] && rng.IntN(1000) < pr.ralMissingPct {
			p.RALMissing = true
		}
	}

	// Subscriptions: one per client.
	perm := rng.Perm(len(m.Clients))
	for k := 0; k < pr.subs && k < len(perm); k++ {
		st := month(2023, 1+rng.IntN(36))
		sub := Subscription{Client: perm[k], Amount: float64(4+rng.IntN(37)) * 50, Day: 1 + rng.IntN(28), Started: st}
		if level != Best {
			switch rng.IntN(4) {
			case 0:
				sub.Amount += 0.25
			case 1:
				sub.Amount += 0.5
			case 2:
				sub.Amount += 0.75
			}
		}
		if rng.IntN(5) == 0 {
			sub.Cancelled = addMonths(st, 3+rng.IntN(12))
		}
		m.Subs = append(m.Subs, sub)
	}
	for k := 0; k < pr.badRenewal; k++ {
		m.Subs[k*5].Day = 31
	}
	return m
}

func makeAMs(rng *rand.Rand, n int) []AccountManager {
	used := map[string]bool{}
	var out []AccountManager
	for len(out) < n {
		f, l := firstNames[rng.IntN(len(firstNames))], lastNames[rng.IntN(len(lastNames))]
		if used[f+l] {
			continue
		}
		used[f+l] = true
		out = append(out, AccountManager{Name: f + " " + l, Email: slug(f) + "." + slug(l) + "@talentbridge.it"})
	}
	return out
}

// fractionalFees extends the whole-number fee percentages with fractional ones
// ("12,5%"), so the percent parser is exercised on comma decimals in typical
// and worst workbooks. Best stays whole.
var (
	wholeFees      = []float64{10, 12, 15, 18, 20, 22, 25}
	fractionalFees = []float64{10, 12, 12.5, 15, 15.5, 18, 20, 22.5, 25}
)

func makeClients(rng *rand.Rand, n int, level Level) []Client {
	used := map[string]bool{}
	fees := wholeFees
	if level != Best {
		fees = fractionalFees
	}
	var out []Client
	for len(out) < n {
		base := companyBases[rng.IntN(len(companyBases))] + " " + companySectors[rng.IntN(len(companySectors))]
		if used[strings.ToLower(base)] {
			continue
		}
		used[strings.ToLower(base)] = true
		suf := companySuffixes[rng.IntN(len(companySuffixes))]
		domain := slug(base) + ".it"
		c := Client{Base: base, Suffix: suf, Name: base + " " + suf, FeePct: fees[rng.IntN(len(fees))], RequiresPO: rng.IntN(3) == 0}
		c.Emails = []string{"amministrazione@" + domain}
		if rng.IntN(2) == 0 {
			c.Emails = append(c.Emails, "hr@"+domain)
		}
		out = append(out, c)
	}
	return out
}

func makeCandidates(rng *rand.Rand, n int) []Candidate {
	used := map[string]bool{}
	var out []Candidate
	for len(out) < n {
		f, l := firstNames[rng.IntN(len(firstNames))], lastNames[rng.IntN(len(lastNames))]
		if used[f+"|"+l] {
			continue
		}
		used[f+"|"+l] = true
		out = append(out, Candidate{
			First: f, Last: l,
			Nationality: nationalities[rng.IntN(len(nationalities))],
			MainRole:    roles[rng.IntN(len(roles))],
			Birth:       time.Date(1975+rng.IntN(26), time.Month(1+rng.IntN(12)), 1+rng.IntN(28), 0, 0, 0, 0, time.UTC),
		})
	}
	return out
}

// Entities / Issues derive the expected counts from the model.

type Entities struct {
	Clients         int `json:"clients"`
	Candidates      int `json:"candidates"`
	AccountManagers int `json:"account_managers"`
	Placements      int `json:"placements"`
	Subscriptions   int `json:"subscriptions"`
}

func (m *Model) entities() Entities {
	keys := map[string]bool{}
	// A candidate counts when at least one of its rows is not name_ambiguous:
	// such a row identifies the candidate (or will produce an entity after
	// name resolution). Rows flagged name_ambiguous cannot create their
	// candidate (first_name / last_name NOT NULL).
	candIdentifiable := map[int]bool{}
	for _, sh := range m.Sheets {
		for _, r := range sh.Rows {
			p := m.Placements[r.P]
			if p.Valid() {
				keys[m.naturalKey(p)] = true
			}
			if !p.Ambiguous {
				candIdentifiable[p.Cand] = true
			}
		}
	}
	cands := 0
	for i := range m.Candidates {
		if candIdentifiable[i] {
			cands++
		}
	}
	subs := 0
	for _, s := range m.Subs {
		if s.Valid() {
			subs++
		}
	}
	return Entities{len(m.Clients), cands, len(m.AMs), len(keys), subs}
}

// allIssueCodes is the full set of issue codes the pipeline can report. Every
// expected JSON lists all of them, zeros included, so an assertion on the JSON
// is never vacuous.
var allIssueCodes = []string{
	"ral_missing",
	"end_before_start",
	"renewal_day_out_of_range",
	"name_ambiguous",
	"subscription_incomplete",
	"fee_mismatch",
	"invoiced_amount_unknown",
	"date_unparseable",
}

// issues returns every issue code with its count, zero included, so each
// expected JSON states the full contract.
func (m *Model) issues() map[string]int {
	out := make(map[string]int, len(allIssueCodes))
	for _, c := range allIssueCodes {
		out[c] = 0
	}
	for _, p := range m.Placements {
		if p.RALMissing {
			out["ral_missing"]++
		}
		if p.EndBeforeStart {
			out["end_before_start"]++
		}
		if p.Ambiguous {
			out["name_ambiguous"]++
		}
	}
	for _, s := range m.Subs {
		if !s.Valid() {
			out["renewal_day_out_of_range"]++
		}
	}
	return out
}
