// Tests of the resolve stage (design doc, Stage 4): one import_matches row per
// distinct normalized key of the ready staged rows, trigram suggestions in one
// statement per entity, in-file suggestions, the pre-selection rules (exact
// name, candidate birth dates, account-manager email, create on no
// suggestions), the client fee prefill, and the handoff to awaiting_matches.
package pipeline

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
)

func insertImport(t *testing.T, d *db.DB, status string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_jobs
		(id, upload_id, storage_key, file_name, file_ext, file_size, status)
		VALUES ({:id}::uuid, {:up}, {:key}, 't.xlsx', 'xlsx', 10, {:status}::import_status)`).
		Bind(dbx.Params{"id": id, "up": uuid.NewString(),
			"key": "imports/" + id.String() + "/source.xlsx", "status": status}).
		WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertSheet(t *testing.T, d *db.DB, jobID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_sheets
		(id, import_job_id, sheet_index, sheet_name, role, plan, plan_source)
		VALUES ({:id}::uuid, {:job}::uuid, 0, 'Data', 'records', '{}', 'llm')`).
		Bind(dbx.Params{"id": id, "job": jobID}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertChunk(t *testing.T, d *db.DB, jobID, sheetID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := d.X.NewQuery(`INSERT INTO import_chunks
		(id, import_job_id, import_sheet_id, chunk_index, first_row, last_row, storage_key)
		VALUES ({:id}::uuid, {:job}::uuid, {:sheet}::uuid, 0, 1, 1, 'k')`).
		Bind(dbx.Params{"id": id, "job": jobID, "sheet": sheetID}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	return id
}

// stageRow writes one staged_rows row directly: resolve reads the parsed data
// the chunk stage left behind, it never sees the source file.
func stageRow(t *testing.T, d *db.DB, jobID uuid.UUID, sheetID uuid.UUID, chunkID uuid.UUID, status string, rowNumber int, data map[string]any) {
	t.Helper()
	if _, err := d.X.NewQuery(`INSERT INTO staged_rows
		(import_sheet_id, row_number, import_job_id, chunk_id, row_hash, status, data)
		VALUES ({:sheet}::uuid, {:rn}, {:job}::uuid, {:chunk}::uuid, ''::bytea,
			{:status}::staged_row_status, {:data}::jsonb)`).
		Bind(dbx.Params{"sheet": sheetID, "rn": rowNumber, "job": jobID,
			"chunk": chunkID, "status": status, "data": db.JSONB[map[string]any]{V: data}}).
		WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
}

func insertClient(t *testing.T, d *db.DB, name, fee string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := d.X.NewQuery(`INSERT INTO clients (name, fee_percentage)
		VALUES ({:name}, {:fee}::numeric) RETURNING id`).
		Bind(dbx.Params{"name": name, "fee": fee}).WithContext(bg).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertCandidate(t *testing.T, d *db.DB, first, last string, birth *string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := d.X.NewQuery(`INSERT INTO candidates (first_name, last_name, birth_date)
		VALUES ({:first}, {:last}, {:birth}::date) RETURNING id`).
		Bind(dbx.Params{"first": first, "last": last, "birth": birth}).WithContext(bg).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertAccountManager(t *testing.T, d *db.DB, name, email string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := d.X.NewQuery(`INSERT INTO account_managers (name, email)
		VALUES ({:name}, {:email}) RETURNING id`).
		Bind(dbx.Params{"name": name, "email": email}).WithContext(bg).Row(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// matchRow is one import_matches row as read back by the tests.
type matchRow struct {
	ID            uuid.UUID                  `db:"id"`
	Entity        string                     `db:"entity"`
	SourceKey     string                     `db:"source_key"`
	SourceDisplay string                     `db:"source_display"`
	Variants      []string                   `db:"variants"`
	RowCount      int                        `db:"row_count"`
	Suggestions   db.JSONB[[]map[string]any] `db:"suggestions"`
	Decision      string                     `db:"decision"`
	MatchedID     *uuid.UUID                 `db:"matched_id"`
	Attributes    db.JSONB[map[string]any]   `db:"attributes"`
}

func matches(t *testing.T, d *db.DB, jobID uuid.UUID) []matchRow {
	t.Helper()
	var out []matchRow
	if err := d.X.NewQuery(`SELECT id, entity::text AS entity, source_key, source_display, variants,
		row_count, suggestions, decision::text AS decision, matched_id, attributes
		FROM import_matches WHERE import_job_id = {:job}::uuid ORDER BY entity, source_key`).
		Bind(dbx.Params{"job": jobID}).WithContext(bg).All(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func matchOf(t *testing.T, d *db.DB, jobID uuid.UUID, entity, key string) matchRow {
	t.Helper()
	for _, m := range matches(t, d, jobID) {
		if m.Entity == entity && m.SourceKey == key {
			return m
		}
	}
	t.Fatalf("no %s match with key %q", entity, key)
	return matchRow{}
}

func importStatus(t *testing.T, d *db.DB, id uuid.UUID) string {
	t.Helper()
	var status string
	if err := d.X.NewQuery(`SELECT status::text FROM import_jobs WHERE id = {:id}::uuid`).
		Bind(dbx.Params{"id": id}).WithContext(bg).Row(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func notificationCount(t *testing.T, d *db.DB, jobID uuid.UUID, kind string) int {
	t.Helper()
	var n int
	if err := d.X.NewQuery(`SELECT count(*) FROM notifications
		WHERE import_job_id = {:job}::uuid AND kind::text = {:kind}`).
		Bind(dbx.Params{"job": jobID, "kind": kind}).WithContext(bg).Row(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// suggestionIDs extracts the non-null "id" values of a suggestions array.
func suggestionIDs(m matchRow) []string {
	var out []string
	for _, s := range m.Suggestions.V {
		if id, ok := s["id"].(string); ok && id != "" {
			out = append(out, id)
		}
	}
	return out
}

// setup prepares an import with one sheet and one chunk, all rows still to be
// staged by the test.
func setup(t *testing.T, d *db.DB, status string) (jobID, sheetID, chunkID uuid.UUID) {
	t.Helper()
	jobID = insertImport(t, d, status)
	sheetID = insertSheet(t, d, jobID)
	chunkID = insertChunk(t, d, jobID, sheetID)
	return jobID, sheetID, chunkID
}

// TestResolve_NameVariantsOneMatch: "ACME spa", "Acme S.p.A." and "acme"
// normalize to one key, so they are one client match with 3 variants — and
// with no existing client and no other key, the decision is create.
func TestResolve_NameVariantsOneMatch(t *testing.T) {
	d := dbtest.New(t)
	jobID, sheetID, chunkID := setup(t, d, "resolving")
	spellings := []string{"ACME spa", "Acme S.p.A.", "acme"}
	for i, s := range spellings {
		stageRow(t, d, jobID, sheetID, chunkID, "valid", i+2, map[string]any{"client.name": s})
	}

	if err := RunResolve(bg, deps(d), jobID); err != nil {
		t.Fatalf("RunResolve: %v", err)
	}

	ms := matches(t, d, jobID)
	if len(ms) != 1 {
		t.Fatalf("matches = %d, want 1", len(ms))
	}
	m := ms[0]
	if m.Entity != "client" {
		t.Fatalf("entity = %q, want client", m.Entity)
	}
	if len(m.Variants) != 3 {
		t.Fatalf("variants = %v, want the 3 spellings", m.Variants)
	}
	for _, s := range spellings {
		found := false
		for _, v := range m.Variants {
			found = found || v == s
		}
		if !found {
			t.Fatalf("variants %v miss spelling %q", m.Variants, s)
		}
	}
	if m.RowCount != 3 {
		t.Fatalf("row_count = %d, want 3", m.RowCount)
	}
	// The display is one of the raw spellings (the most frequent; all tie here).
	if m.SourceDisplay != "ACME spa" && m.SourceDisplay != "Acme S.p.A." && m.SourceDisplay != "acme" {
		t.Fatalf("source_display = %q, want one of the raw spellings", m.SourceDisplay)
	}
	if m.Decision != "create" {
		t.Fatalf("decision = %q, want create", m.Decision)
	}
	if m.MatchedID != nil {
		t.Fatalf("matched_id = %s, want NULL on create", m.MatchedID)
	}
	if len(m.Suggestions.V) != 0 {
		t.Fatalf("suggestions = %v, want none", m.Suggestions.V)
	}
	if got := importStatus(t, d, jobID); got != "awaiting_matches" {
		t.Fatalf("status = %q, want awaiting_matches", got)
	}
	if n := notificationCount(t, d, jobID, "matches_ready"); n != 1 {
		t.Fatalf("matches_ready notifications = %d, want 1", n)
	}
}

// TestResolve_ExistingClientPreselectsLink: an existing client whose normalized
// name equals the key pre-selects link with that client as matched_id.
func TestResolve_ExistingClientPreselectsLink(t *testing.T) {
	d := dbtest.New(t)
	jobID, sheetID, chunkID := setup(t, d, "resolving")
	clientID := insertClient(t, d, "Acme S.p.A.", "15.00")
	stageRow(t, d, jobID, sheetID, chunkID, "valid", 2, map[string]any{"client.name": "ACME spa"})

	if err := RunResolve(bg, deps(d), jobID); err != nil {
		t.Fatalf("RunResolve: %v", err)
	}

	m := matchOf(t, d, jobID, "client", "acme")
	if m.Decision != "link" {
		t.Fatalf("decision = %q, want link", m.Decision)
	}
	if m.MatchedID == nil || *m.MatchedID != clientID {
		t.Fatalf("matched_id = %v, want the client %s", m.MatchedID, clientID)
	}
	ids := suggestionIDs(m)
	if len(ids) != 1 || ids[0] != clientID.String() {
		t.Fatalf("suggestion ids = %v, want [%s]", ids, clientID)
	}
	if score := m.Suggestions.V[0]["score"].(float64); score != 1 {
		t.Fatalf("top suggestion score = %v, want 1", score)
	}
}

// TestResolve_SwappedNameOrder: "Fabbri Andrea" and "Andrea Fabbri" are one
// candidate — one match in the file, linked to the existing "Andrea Fabbri"
// (a real run created both spellings as separate candidates).
func TestResolve_SwappedNameOrder(t *testing.T) {
	d := dbtest.New(t)
	jobID, sheetID, chunkID := setup(t, d, "resolving")
	existing := insertCandidate(t, d, "Andrea", "Fabbri", nil)
	stageRow(t, d, jobID, sheetID, chunkID, "valid", 2, map[string]any{
		"client.name": "ACME spa", "candidate.first_name": "Andrea", "candidate.last_name": "Fabbri"})
	stageRow(t, d, jobID, sheetID, chunkID, "valid", 3, map[string]any{
		"client.name": "ACME spa", "candidate.first_name": "Fabbri", "candidate.last_name": "Andrea"})

	if err := RunResolve(bg, deps(d), jobID); err != nil {
		t.Fatalf("RunResolve: %v", err)
	}

	var cands []matchRow
	for _, m := range matches(t, d, jobID) {
		if m.Entity == "candidate" {
			cands = append(cands, m)
		}
	}
	if len(cands) != 1 {
		t.Fatalf("candidate matches = %d, want 1", len(cands))
	}
	if m := cands[0]; m.Decision != "link" || m.MatchedID == nil || *m.MatchedID != existing {
		t.Fatalf("decision = %q matched_id = %v, want link to %s", m.Decision, m.MatchedID, existing)
	}
	if cands[0].RowCount != 2 {
		t.Fatalf("row_count = %d, want 2", cands[0].RowCount)
	}
}

// TestResolve_CandidateBirthDate: an exact candidate name pre-selects link only
// when the birth dates are equal or both missing; otherwise the match stays
// pending with the existing candidate as the top suggestion.
func TestResolve_CandidateBirthDate(t *testing.T) {
	cases := []struct {
		name      string
		dbBirth   *string
		fileBirth string // "" = the row carries no birth date
		want      string
	}{
		{"different", strp("1990-01-01"), "1985-05-05", "pending"},
		{"equal", strp("1990-01-01"), "1990-01-01", "link"},
		{"one side only (db)", strp("1990-01-01"), "", "pending"},
		{"one side only (file)", nil, "1985-05-05", "pending"},
		{"both missing", nil, "", "link"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := dbtest.New(t)
			jobID, sheetID, chunkID := setup(t, d, "resolving")
			candidateID := insertCandidate(t, d, "Mario", "Rossi", tc.dbBirth)
			data := map[string]any{
				"client.name":          "ACME spa",
				"candidate.first_name": "Mario",
				"candidate.last_name":  "Rossi",
			}
			if tc.fileBirth != "" {
				data["candidate.birth_date"] = tc.fileBirth
			}
			stageRow(t, d, jobID, sheetID, chunkID, "valid", 2, data)

			if err := RunResolve(bg, deps(d), jobID); err != nil {
				t.Fatalf("RunResolve: %v", err)
			}

			m := matchOf(t, d, jobID, "candidate", "mario rossi")
			if m.Decision != tc.want {
				t.Fatalf("decision = %q, want %q", m.Decision, tc.want)
			}
			switch tc.want {
			case "pending":
				if m.MatchedID != nil {
					t.Fatalf("matched_id = %s, want NULL while pending", m.MatchedID)
				}
				ids := suggestionIDs(m)
				if len(ids) == 0 || ids[0] != candidateID.String() {
					t.Fatalf("suggestion ids = %v, want the existing candidate %s on top", ids, candidateID)
				}
			case "link":
				if m.MatchedID == nil || *m.MatchedID != candidateID {
					t.Fatalf("matched_id = %v, want the candidate %s", m.MatchedID, candidateID)
				}
			}
		})
	}
}

// The candidate fixture of the performance tests: firstFA/firstFB are two
// disjoint pools of 100 first names each, lastFA/lastFB two disjoint pools of
// 200 surnames each. 5,000 existing candidates over distinct combinations
// (distinct names — hex/md5 names are a trap here: hex strings share trigrams
// so heavily that every GIN probe rechecks hundreds of rows, nothing like real
// names); every 4th staged key names an existing candidate exactly, the other
// 1,500 keys come from the disjoint pool and fuzzy-match little.
const (
	firstFARaw = "Mario,Luigi,Andrea,Marco,Giovanni,Pietro,Paolo,Luca,Giorgio,Anna,Maria,Sara,Chiara,Laura,Elena,Franco,Roberto,Aldo,Silvio,Carlo,Domenico,Gianni,Vincenzo,Salvatore,Francesco,Antonio,Giuseppe,Alessandro,Matteo,Federico,Stefano,Riccardo,Davide,Simone,Fabio,Mauro,Sergio,Angelo,Dario,Bruno,Enzo,Nino,Sandro,Gino,Renato,Italo,Orlando,Emilio,Gustavo,Arturo,Alberto,Ettore,Oreste,Teodoro,Valerio,Cesare,Umberto,Tobia,Daniele,Emanuele,Raffaele,Leone,Gabriele,Adamo,Ignazio,Fulvio,Anselmo,Armando,Corrado,Elia,Felice,Modesto,Amadio,Quirino,Gaspare,Pasquale,Sante,Camillo,Ercole,Fiorello,Adriano,Rocco,Sebastiano,Tullio,Aurelio,Claudio,Remo,Ottavio,Pierluigi,Gianluca,Gianmarco,Massimiliano,Ferdinando,Costanzo,Basilio,Agostino,Eusebio,Telemaco,Libero,Quarto,Pio"
	lastFARaw  = "Rossi,Russo,Ferrari,Esposito,Bianchi,Romano,Colombo,Ricci,Marino,Greco,Gallo,Conti,Costa,Giordano,Mancini,Rizzo,Lombardi,Moretti,Barbieri,Ferrara,Fontana,Serra,Benaglia,Lorusso,Grassi,Mancuso,Pagano,Villa,Gentile,Capelli,Valente,Testa,Benedetti,Pellegrini,Lombardo,Fiore,Marconi,Rinaldi,Barone,Piana,Sanna,Carta,Meloni,Riva,Orsini,Palumbo,Donati,Milani,Longo,Perri,Grimaldi,Farina,Sartori,Coppola,Carbone,Vitale,Pellegrino,Gatti,Pellizzari,Caddeo,Vanni,Ughetti,Casalone,Negri,Cattaneo,Ronchi,Grosso,Turchi,Biancotti,Fumagalli,Sironi,Gnudi,Vaccari,Galletti,Beccaria,Morosini,Speziali,Speroni,Zanetti,Bonetti,Faini,Gambini,Casari,Todeschi,Martinelli,Bosi,Pezzoli,Cavazza,Roversi,Micheloni,Bittante,Pascolo,Driutti,Farrugia,Vella,Cassar,Micallef,Zammit,Bellini,Pastore,Caruso,Morelli"
	firstFBRaw = "Achille,Argo,Battista,Caio,Cipriano,Damiano,Ennio,Fabrizio,Gerardo,Iacopo,Karim,Lauro,Mirko,Nestore,Osiride,Quinto,Raul,Siro,Tarquinio,Ulisse,Vespasiano,Walter,Xanto,Yago,Zeno,Abelardo,Bonaventura,Cassio,Dionigi,Eufronio,Fausto,Geronimo,Ivo,Lamberto,Nicandro,Omero,Ponizio,Romolo,Sabino,Tizio,Ubaldo,Valentiniano,Xavier,Zaccaria,Ausonio,Berengario,Ciliberto,Dionisio,Erasmo,Fulberto,Gerolamo,Ilario,Laurentino,Nabor,Orazio,Quasimodo,Silvestro,Tranquillo,Ugo,Vincenzina,Xenia,Yolanda,Amilcare,Bortolo,Candido,Egidio,Fiorindo,Geremia,Ildebrando,Micheletto,Natalino,Oliviero,Pancrazio,Radames,Terenzio,Uberto,Vito,Wilma,Zita,Alvise,Bernardo,Cosimo,Diodato,Elio,Fioravanti,Giacobbe,Ilvo,Lazzaro,Mordano,Nazario,Ruggero,Santo,Titolino,Vivaldo,Zosimo,Averardo,Baldo,Cesio,Anselmo,Bertrando,Corio,Manfredi"
	lastFBRaw  = "Trapani,Messina,Catania,Palermo,Genova,Torino,Bologna,Verona,Venezia,Brescia,Prato,Taranto,Modena,Parma,Piacenza,Rimini,Udine,Cuneo,Asti,Mantova,Trento,Bolzano,Padova,Trieste,Foggia,Cosenza,Catanzaro,Bari,Lecce,Ancona,Perugia,Arezzo,Siena,Pisa,Livorno,Lucca,Grosseto,Viterbo,Rieti,Terni,Latina,Frosinone,Chieti,Campobasso,Avellino,Benevento,Caserta,Salerno,Aosta,Savona,Imperia,Sanremo,Albenga,Finalborgo,Noli,Pietra,Voltri,Rapallo,Chiavari,Tigullio,Levante,Sestri,Moneglia,Framura,Bonassola,Deiva,Brugnato,Spezia,Sarzana,Carrara,Piombino,Follonica,Scarlino,Manciano,Sorano,Pitigliano,Orvieto,Amelia,Narni,Otricoli,Civita,Tarquinia,Montalto,Fiumicino,Ostia,Pomezia,Ardea,Anzio,Nettuno,Terracina,Sperlonga,Gaeta,Formia,Minturno,Mondragone,Volturno,Soverato,Crotone,Vibo,Caulonia,Stilo,Bova"
)

// pool dedupes a raw name list and returns the first n distinct names, so the
// fixture arrays have exact sizes and the index math below is collision-free.
func pool(raw string, n int) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range strings.Split(raw, ",") {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if len(out) == n {
			return out
		}
	}
	panic("pool too small: " + raw)
}

func poolSQL(items []string) string {
	return "(SELECT string_to_array('" + strings.Join(items, ",") + "', ',') AS w)"
}

var (
	fixtureFA = pool(firstFARaw, 100)
	fixtureLA = pool(lastFARaw, 100)
	fixtureFB = pool(firstFBRaw, 100)
	fixtureLB = pool(lastFBRaw, 100)
)

func candidateFixtureSQL() string {
	return `INSERT INTO candidates (first_name, last_name, birth_date)
	SELECT fa.w[1 + (g % 100)],
	       la.w[1 + ((g / 100) % 100)],
	       '1990-01-01'::date + (g % 300)
	FROM generate_series(1, 5000) g, ` +
		poolSQL(fixtureFA) + ` fa, ` + poolSQL(fixtureLA) + ` la`
}

func stagedCandidateFixtureSQL() string {
	return `INSERT INTO staged_rows (import_sheet_id, row_number, import_job_id, chunk_id, row_hash, status, data)
	SELECT $1::uuid, g, $2::uuid, $3::uuid, ''::bytea, 'valid',
	CASE WHEN g % 4 = 0
		THEN jsonb_build_object(
			'candidate.first_name', fa.w[1 + ((g/4) % 100)],
			'candidate.last_name', la.w[1 + ((g/400) % 100)],
			'candidate.birth_date', '1990-01-01'::date + ((g/4) % 300))
		ELSE jsonb_build_object(
			'candidate.first_name', fb.w[1 + (g % 100)],
			'candidate.last_name', lb.w[1 + ((g/100) % 100)])
	END
	FROM generate_series(1, 2000) g, ` +
		poolSQL(fixtureFA) + ` fa, ` + poolSQL(fixtureLA) + ` la, ` +
		poolSQL(fixtureFB) + ` fb, ` + poolSQL(fixtureLB) + ` lb`
}

// TestResolve_SuggestionsSingleStatement: 2,000 distinct candidate keys resolve
// within 5 s (one statement per entity, trigram index served) and every match
// carries at most 5 suggestions.
func TestResolve_SuggestionsSingleStatement(t *testing.T) {
	d := dbtest.New(t)
	jobID, sheetID, chunkID := setup(t, d, "resolving")

	bulkInsert(t, d, candidateFixtureSQL())
	// The fixture's bulk insert leaves a full GIN pending list; its first-scan
	// merge would land in the first probes. Live business tables are kept
	// clean by autovacuum, so mirror that before timing resolve.
	bulkInsert(t, d, `SELECT gin_clean_pending_list('candidates_name_trgm_idx')`)
	bulkInsert(t, d, stagedCandidateFixtureSQL(), sheetID, jobID, chunkID)

	start := time.Now()
	if err := RunResolve(bg, deps(d), jobID); err != nil {
		t.Fatalf("RunResolve: %v", err)
	}
	took := time.Since(start)
	if took > 5*time.Second {
		t.Fatalf("resolve of 2000 keys took %s, want < 5s", took)
	}

	var stats struct {
		Exact     int `db:"exact"`
		Over      int `db:"over"`
		LinkNoSug int `db:"link_no_sug"`
	}
	if err := d.X.NewQuery(`SELECT
		count(*) FILTER (WHERE decision::text = 'link') AS exact,
		count(*) FILTER (WHERE jsonb_array_length(suggestions) > 5) AS over,
		count(*) FILTER (WHERE decision::text = 'link' AND jsonb_array_length(suggestions) = 0) AS link_no_sug
		FROM import_matches WHERE import_job_id = {:job}::uuid`).
		Bind(dbx.Params{"job": jobID}).WithContext(bg).One(&stats); err != nil {
		t.Fatal(err)
	}
	if stats.Exact != 500 {
		t.Fatalf("link matches = %d, want the 500 exact ones", stats.Exact)
	}
	if stats.Over != 0 {
		t.Fatalf("%d matches with more than 5 suggestions, want none", stats.Over)
	}
	if stats.LinkNoSug != 0 {
		t.Fatalf("%d link matches without suggestions, want 0", stats.LinkNoSug)
	}
	if got := importStatus(t, d, jobID); got != "awaiting_matches" {
		t.Fatalf("status = %q, want awaiting_matches", got)
	}
}

// TestResolve_FeePrefill: a create client's attributes.fee_percentage is the
// most frequent client.fee_percentage of its rows, else the most frequent
// placement.fee_percentage, always as a two-decimal string; absent otherwise.
func TestResolve_FeePrefill(t *testing.T) {
	t.Run("client column", func(t *testing.T) {
		d := dbtest.New(t)
		jobID, sheetID, chunkID := setup(t, d, "resolving")
		stageRow(t, d, jobID, sheetID, chunkID, "valid", 2,
			map[string]any{"client.name": "Rossi spa", "client.fee_percentage": "18"})
		stageRow(t, d, jobID, sheetID, chunkID, "valid", 3,
			map[string]any{"client.name": "Rossi spa", "client.fee_percentage": "18"})
		stageRow(t, d, jobID, sheetID, chunkID, "valid", 4,
			map[string]any{"client.name": "Rossi spa", "client.fee_percentage": "15"})

		if err := RunResolve(bg, deps(d), jobID); err != nil {
			t.Fatalf("RunResolve: %v", err)
		}

		m := matchOf(t, d, jobID, "client", "rossi")
		if m.Decision != "create" {
			t.Fatalf("decision = %q, want create", m.Decision)
		}
		if got, _ := m.Attributes.V["fee_percentage"].(string); got != "18.00" {
			t.Fatalf("fee_percentage prefill = %v, want 18.00", m.Attributes.V["fee_percentage"])
		}
	})

	t.Run("placement fallback", func(t *testing.T) {
		d := dbtest.New(t)
		jobID, sheetID, chunkID := setup(t, d, "resolving")
		stageRow(t, d, jobID, sheetID, chunkID, "valid", 2,
			map[string]any{"client.name": "Rossi spa", "placement.fee_percentage": "12"})
		stageRow(t, d, jobID, sheetID, chunkID, "valid", 3,
			map[string]any{"client.name": "Rossi spa", "placement.fee_percentage": "12"})
		stageRow(t, d, jobID, sheetID, chunkID, "valid", 4,
			map[string]any{"client.name": "Rossi spa", "placement.fee_percentage": "9"})

		if err := RunResolve(bg, deps(d), jobID); err != nil {
			t.Fatalf("RunResolve: %v", err)
		}

		m := matchOf(t, d, jobID, "client", "rossi")
		if got, _ := m.Attributes.V["fee_percentage"].(string); got != "12.00" {
			t.Fatalf("fee_percentage prefill = %v, want 12.00", m.Attributes.V["fee_percentage"])
		}
	})

	t.Run("no fee anywhere", func(t *testing.T) {
		d := dbtest.New(t)
		jobID, sheetID, chunkID := setup(t, d, "resolving")
		stageRow(t, d, jobID, sheetID, chunkID, "valid", 2, map[string]any{"client.name": "Rossi spa"})

		if err := RunResolve(bg, deps(d), jobID); err != nil {
			t.Fatalf("RunResolve: %v", err)
		}

		m := matchOf(t, d, jobID, "client", "rossi")
		if _, ok := m.Attributes.V["fee_percentage"]; ok {
			t.Fatalf("fee_percentage prefill = %v, want absent", m.Attributes.V["fee_percentage"])
		}
	})
}

// TestResolve_InFileSuggestions: two different keys of the same import that are
// similar ("Acme" / "Acme Italia") point at each other as in-file suggestions
// and stay pending — the system never merges on similarity alone.
func TestResolve_InFileSuggestions(t *testing.T) {
	d := dbtest.New(t)
	jobID, sheetID, chunkID := setup(t, d, "resolving")
	stageRow(t, d, jobID, sheetID, chunkID, "valid", 2, map[string]any{"client.name": "Acme"})
	stageRow(t, d, jobID, sheetID, chunkID, "valid", 3, map[string]any{"client.name": "Acme Italia"})

	if err := RunResolve(bg, deps(d), jobID); err != nil {
		t.Fatalf("RunResolve: %v", err)
	}

	first := matchOf(t, d, jobID, "client", "acme")
	second := matchOf(t, d, jobID, "client", "acme italia")
	for _, c := range []struct {
		m       matchRow
		other   matchRow
		display string
	}{
		{first, second, "Acme Italia"},
		{second, first, "Acme"},
	} {
		if c.m.Decision != "pending" {
			t.Fatalf("decision of %q = %q, want pending", c.m.SourceKey, c.m.Decision)
		}
		var infile map[string]any
		for _, s := range c.m.Suggestions.V {
			if s["in_file_match_id"] == c.other.ID.String() {
				infile = s
			}
		}
		if infile == nil {
			t.Fatalf("suggestions of %q = %v, want an in-file suggestion of %q",
				c.m.SourceKey, c.m.Suggestions.V, c.other.SourceKey)
		}
		if id, ok := infile["id"].(string); ok && id != "" {
			t.Fatalf("in-file suggestion id = %q, want null", id)
		}
		if infile["name"] != c.display {
			t.Fatalf("in-file suggestion name = %v, want %q", infile["name"], c.display)
		}
		if score, ok := infile["score"].(float64); !ok || score < 0.3 {
			t.Fatalf("in-file suggestion score = %v, want >= 0.3", infile["score"])
		}
	}
}

// TestResolve_AccountManagerEmailLink: the email rule wins over the name rule —
// the file names Marco Rossi but carries Paolo Bianchi's email, and the match
// links to Paolo Bianchi.
func TestResolve_AccountManagerEmailLink(t *testing.T) {
	d := dbtest.New(t)
	jobID, sheetID, chunkID := setup(t, d, "resolving")
	paolo := insertAccountManager(t, d, "Paolo Bianchi", "paolo@example.it")
	marco := insertAccountManager(t, d, "Marco Rossi", "marco@example.it")
	stageRow(t, d, jobID, sheetID, chunkID, "valid", 2, map[string]any{
		"account_manager.name":  "Marco Rossi",
		"account_manager.email": []string{"Paolo@Example.it"},
	})

	if err := RunResolve(bg, deps(d), jobID); err != nil {
		t.Fatalf("RunResolve: %v", err)
	}

	m := matchOf(t, d, jobID, "account_manager", "marco rossi")
	if m.Decision != "link" {
		t.Fatalf("decision = %q, want link", m.Decision)
	}
	if m.MatchedID == nil || *m.MatchedID != paolo {
		t.Fatalf("matched_id = %v, want Paolo Bianchi %s (email wins over the name %s)",
			m.MatchedID, paolo, marco)
	}
}

// TestResolve_IgnoresErrorAndSkippedRows: only valid and needs_review rows
// contribute keys.
func TestResolve_IgnoresErrorAndSkippedRows(t *testing.T) {
	d := dbtest.New(t)
	jobID, sheetID, chunkID := setup(t, d, "resolving")
	stageRow(t, d, jobID, sheetID, chunkID, "valid", 2, map[string]any{"client.name": "Real spa"})
	stageRow(t, d, jobID, sheetID, chunkID, "needs_review", 3, map[string]any{"client.name": "Wobbly spa"})
	stageRow(t, d, jobID, sheetID, chunkID, "error", 4, map[string]any{"client.name": "Ghost spa"})
	stageRow(t, d, jobID, sheetID, chunkID, "skipped", 5, map[string]any{"client.name": "Phantom spa"})

	if err := RunResolve(bg, deps(d), jobID); err != nil {
		t.Fatalf("RunResolve: %v", err)
	}

	ms := matches(t, d, jobID)
	if len(ms) != 2 {
		t.Fatalf("matches = %d (%v), want the 2 ready keys only", len(ms), ms)
	}
	matchOf(t, d, jobID, "client", "real")
	matchOf(t, d, jobID, "client", "wobbly")
}

// TestResolve_IncompleteCandidateStaysWithClient: a row without a last name
// contributes to no candidate match, but still belongs to its client match.
func TestResolve_IncompleteCandidateStaysWithClient(t *testing.T) {
	d := dbtest.New(t)
	jobID, sheetID, chunkID := setup(t, d, "resolving")
	stageRow(t, d, jobID, sheetID, chunkID, "valid", 2, map[string]any{
		"client.name":          "ACME spa",
		"candidate.first_name": "Mario",
	})
	stageRow(t, d, jobID, sheetID, chunkID, "valid", 3, map[string]any{
		"client.name":          "ACME spa",
		"candidate.first_name": "Mario",
		"candidate.last_name":  "Rossi",
	})

	if err := RunResolve(bg, deps(d), jobID); err != nil {
		t.Fatalf("RunResolve: %v", err)
	}

	client := matchOf(t, d, jobID, "client", "acme")
	if client.RowCount != 2 {
		t.Fatalf("client row_count = %d, want 2", client.RowCount)
	}
	candidate := matchOf(t, d, jobID, "candidate", "mario rossi")
	if candidate.RowCount != 1 {
		t.Fatalf("candidate row_count = %d, want 1", candidate.RowCount)
	}
}

// TestResolve_WrongStateExitsClean: resolve only runs on a resolving import.
func TestResolve_WrongStateExitsClean(t *testing.T) {
	d := dbtest.New(t)
	jobID, _, _ := setup(t, d, "awaiting_matches")

	if err := RunResolve(bg, deps(d), jobID); err != nil {
		t.Fatalf("RunResolve: %v", err)
	}
	if ms := matches(t, d, jobID); len(ms) != 0 {
		t.Fatalf("matches = %d, want none", len(ms))
	}
	if n := notificationCount(t, d, jobID, "matches_ready"); n != 0 {
		t.Fatalf("matches_ready notifications = %d, want none", n)
	}
}

// TestResolve_SuggestionsUseTrigramIndexes: the actual per-entity statements
// are served by the trigram and exact-name expression indexes (EXPLAIN
// evidence, not assumption).
func TestResolve_SuggestionsUseTrigramIndexes(t *testing.T) {
	d := dbtest.New(t)
	jobID, _, _ := setup(t, d, "resolving")
	bulkInsert(t, d, candidateFixtureSQL())
	bulkInsert(t, d, `SELECT gin_clean_pending_list('candidates_name_trgm_idx')`)
	// One match so the statements have their input.
	if _, err := d.X.NewQuery(`INSERT INTO import_matches
		(import_job_id, entity, source_key, source_display, variants, row_count)
		VALUES ({:job}::uuid, 'candidate', 'mario rossi', 'Mario Rossi', ARRAY['Mario Rossi'], 1)`).
		Bind(dbx.Params{"job": jobID}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}

	plan := explainCandidatesUpdate(t, d, jobID)
	for _, want := range []string{"candidates_name_trgm_idx", "candidates_name_norm_idx"} {
		if !strings.Contains(plan, want) {
			t.Fatalf("candidates suggestions plan not served by %s:\n%s", want, plan)
		}
	}
}

func strp(s string) *string { return &s }

func deps(d *db.DB) ResolveDeps {
	return ResolveDeps{DB: d}
}

func bulkInsert(t *testing.T, d *db.DB, sql string, args ...any) {
	t.Helper()
	if _, err := d.SQL.ExecContext(bg, sql, args...); err != nil {
		t.Fatal(err)
	}
}

// explainCandidatesUpdate EXPLAINs the resolve stage's actual candidates
// statement (with the temp distinct-keys and modals tables it depends on) and
// returns the plan text.
func explainCandidatesUpdate(t *testing.T, d *db.DB, jobID uuid.UUID) string {
	t.Helper()
	var plan string
	err := d.WithTx(bg, func(tx *db.Tx) error {
		if _, err := tx.SQL.ExecContext(bg, `SET LOCAL pg_trgm.similarity_threshold = 0.3`); err != nil {
			return err
		}
		if _, err := tx.SQL.ExecContext(bg, createKeysTableSQL, jobID); err != nil {
			return err
		}
		for _, s := range []string{
			`CREATE INDEX resolve_keys_trgm_idx ON resolve_keys USING gin (source_key gin_trgm_ops)`,
			`ANALYZE resolve_keys`,
			createModalsTableSQL,
		} {
			if _, err := tx.SQL.ExecContext(bg, s); err != nil {
				return err
			}
		}
		if _, err := tx.X.NewQuery(modalCandidatesSQL).
			Bind(dbx.Params{"job": jobID}).WithContext(bg).Execute(); err != nil {
			return err
		}
		for _, s := range []string{
			`CREATE UNIQUE INDEX resolve_modals_key_idx ON resolve_modals (entity, key)`,
			`ANALYZE resolve_modals`,
		} {
			if _, err := tx.SQL.ExecContext(bg, s); err != nil {
				return err
			}
		}
		stmt := strings.ReplaceAll(updateCandidatesSQL, "{:job}", fmt.Sprintf("'%s'", jobID))
		var b []byte
		if err := tx.SQL.QueryRowContext(bg, `EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) `+stmt).Scan(&b); err != nil {
			return err
		}
		plan = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}
