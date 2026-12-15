package pipeline_test

// The commit side of the diff-stage name conflicts: a take_file renames the
// linked entity, keep_db leaves it, a create stores the chosen spelling, and
// a rename made after the diff is caught by the expected snapshot.

import (
	"testing"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
	"gyver/internal/pipeline"
)

// namesFixture stages three rows: a linked client written in lowercase, a
// linked candidate whose stored split is swapped, a linked account manager
// stored in lowercase, and a new client written two ways. It runs resolve
// and the diff and returns the import with the linked entities' ids.
func namesFixture(t *testing.T, d *db.DB) (id, moretti, cand, am uuid.UUID) {
	t.Helper()
	moretti = commitinsertClient(t, d, "Moretti Energia S.n.c.", "15", nil)
	if err := d.X.NewQuery(`INSERT INTO candidates (first_name, last_name)
		VALUES ('Fabbri', 'Andrea') RETURNING id`).WithContext(bg).Row(&cand); err != nil {
		t.Fatal(err)
	}
	am = commitinsertAccountManager(t, d, "silvia guidi")

	id = commitinsertImport(t, d, "resolving")
	sheet := commitinsertSheet(t, d, id, 0)
	chunk := commitinsertChunk(t, d, id, sheet)
	for i, r := range []struct{ client, signed string }{
		{"moretti energia", "2026-04-01"},
		{"Nova S.r.l.", "2026-05-01"},
		{"NOVA srl", "2026-06-01"},
	} {
		commitstageRow(t, d, id, sheet, chunk, i+1, map[string]any{
			"client.name": r.client, "candidate.first_name": "Andrea", "candidate.last_name": "Fabbri",
			"account_manager.name": "Silvia Guidi", "placement.signed_at": r.signed,
			"placement.start_date": r.signed, "placement.fee_percentage": "15",
		})
	}
	commitrunResolve(t, d, id)
	if _, err := d.X.NewQuery(`UPDATE import_matches SET decision = 'create', decided_at = now()
		WHERE import_job_id = {:job}::uuid AND decision = 'pending'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.X.NewQuery(`UPDATE import_matches
		SET attributes = attributes || '{"main_role":"Engineer"}'::jsonb
		WHERE import_job_id = {:job}::uuid AND entity = 'candidate' AND decision = 'create'
		  AND NOT (attributes ? 'main_role')`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	commitsetStatus(t, d, id, "diffing")
	commitrunDiff(t, d, id, "all")
	if got := commitstatusOf(t, d, id); got != "awaiting_commit" {
		t.Fatalf("status after diff = %q, want awaiting_commit", got)
	}
	return id, moretti, cand, am
}

func nameConflicts(t *testing.T, d *db.DB, id uuid.UUID) map[string]int {
	t.Helper()
	var rows []struct {
		Field string `db:"field"`
	}
	if err := d.X.NewQuery(`SELECT field FROM import_conflicts
		WHERE import_job_id = {:job}::uuid AND kind = 'db_vs_file' AND field LIKE '%.name'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).All(&rows); err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, r := range rows {
		out[r.Field]++
	}
	return out
}

func TestCommit_NameDecisions(t *testing.T) {
	d := dbtest.New(t)
	id, moretti, cand, am := namesFixture(t, d)

	if got := nameConflicts(t, d, id); got["client.name"] != 1 || got["candidate.name"] != 1 ||
		got["account_manager.name"] != 1 {
		t.Fatalf("db_vs_file name conflicts = %v, want one per linked entity", got)
	}
	// The user keeps the stored account-manager name, and picks the new
	// client's other spelling.
	if _, err := d.X.NewQuery(`UPDATE import_conflicts SET decision = 'keep_db', decided_at = now()
		WHERE import_job_id = {:job}::uuid AND field = 'account_manager.name'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	// (The spelling resolve did NOT show as source_display, so the test
	// tells the chosen spelling from the display.)
	var picked string
	if err := d.X.NewQuery(`UPDATE import_matches
		SET attributes = attributes || jsonb_build_object('name',
			CASE WHEN source_display = 'Nova S.r.l.' THEN 'NOVA srl' ELSE 'Nova S.r.l.' END)
		WHERE import_job_id = {:job}::uuid AND entity = 'client' AND source_key = 'nova'
		RETURNING attributes->>'name'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Row(&picked); err != nil {
		t.Fatal(err)
	}

	commitsetStatus(t, d, id, "commit_queued")
	deps, rec, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if len(rec.scopes) != 0 {
		t.Fatalf("re-diff scopes = %v, want none", rec.scopes)
	}

	var client, first, last, amName, nova string
	if err := d.X.NewQuery(`SELECT
			(SELECT name FROM clients WHERE id = {:c}::uuid),
			(SELECT first_name FROM candidates WHERE id = {:k}::uuid),
			(SELECT last_name FROM candidates WHERE id = {:k}::uuid),
			(SELECT name FROM account_managers WHERE id = {:a}::uuid),
			(SELECT name FROM clients WHERE norm_company(name) = 'nova')`).
		Bind(dbx.Params{"c": moretti, "k": cand, "a": am}).WithContext(bg).
		Row(&client, &first, &last, &amName, &nova); err != nil {
		t.Fatal(err)
	}
	if client != "moretti energia" {
		t.Errorf("client name = %q, want the file's spelling (take_file)", client)
	}
	if first != "Andrea" || last != "Fabbri" {
		t.Errorf("candidate = %s / %s, want Andrea / Fabbri (take_file)", first, last)
	}
	if amName != "silvia guidi" {
		t.Errorf("account manager name = %q, want the stored one (keep_db)", amName)
	}
	if nova != picked {
		t.Errorf("new client name = %q, want the chosen spelling %q", nova, picked)
	}
}

// A rename after the diff makes the match stale: the commit hands it to the
// re-diff instead of overwriting a name the user never saw.
func TestCommit_NameChangedAfterDiffIsStale(t *testing.T) {
	d := dbtest.New(t)
	id, moretti, _, _ := namesFixture(t, d)
	if _, err := d.X.NewQuery(`UPDATE clients SET name = 'Moretti Energia Srl' WHERE id = {:c}::uuid`).
		Bind(dbx.Params{"c": moretti}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}

	commitsetStatus(t, d, id, "commit_queued")
	deps, rec, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if len(rec.scopes) != 1 || rec.scopes[0] != "stale" {
		t.Fatalf("re-diff scopes = %v, want [stale]", rec.scopes)
	}
	var name string
	if err := d.X.NewQuery(`SELECT name FROM clients WHERE id = {:c}::uuid`).
		Bind(dbx.Params{"c": moretti}).WithContext(bg).Row(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Moretti Energia Srl" {
		t.Fatalf("client name = %q, want the concurrent rename kept", name)
	}
}
