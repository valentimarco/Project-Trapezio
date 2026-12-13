package pipeline_test

// Regression for the applyMatches join bug found live on a re-import: the
// entity UPDATE joined candidates/clients/account_managers on the IMPORT
// MATCH's id instead of the match's matched_id, so fills and take_file
// conflicts on linked matches never reached the entity while applied_at was
// stamped anyway (the idempotency shield then hid it forever).

import (
	"fmt"
	"gyver/internal/pipeline"
	"testing"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"

	"gyver/internal/db/dbtest"
)

// A linked candidate whose fill targets a NULL entity field must be applied,
// and a take_file conflict must overwrite the entity value. Decisions come
// BEFORE the diff (the real flow): the diff merges the row values into the
// match's attributes and computes the db_vs_file conflicts.
func TestCommit_LinkedFillAndTakeFileApplied(t *testing.T) {
	d := dbtest.New(t)
	client := commitinsertClient(t, d, "Acme", "15", nil)
	// The linked candidate exists with NULL birth_date and a nationality the
	// file disagrees with.
	var cand uuid.UUID
	if err := d.X.NewQuery(`INSERT INTO candidates (first_name, last_name, nationality)
		VALUES ('Mario', 'Rossi', 'Tedesca') RETURNING id`).
		WithContext(bg).Row(&cand); err != nil {
		t.Fatal(err)
	}
	am := commitinsertAccountManager(t, d, "Rossi")
	commitinsertPlacement(t, d, client, cand, am, map[string]any{
		"signed": "2026-04-01", "start": "2026-05-01", "end": nil, "ral": nil, "fee": "15",
	})

	// Resolve → decide (the user links the pending candidate) → diff → commit.
	id := commitinsertImport(t, d, "resolving")
	sheet := commitinsertSheet(t, d, id, 0)
	chunk := commitinsertChunk(t, d, id, sheet)
	row := map[string]any{
		"client.name": "Acme", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
		"candidate.birth_date": "1980-05-05", "candidate.nationality": "Italiana",
		"account_manager.name": "Rossi", "placement.signed_at": "2026-04-01",
		"placement.start_date": "2026-05-01", "placement.ral": "35000.5", "placement.fee_percentage": "15",
	}
	commitstageRow(t, d, id, sheet, chunk, 1, row)
	commitrunResolve(t, d, id)
	if got := commitstatusOf(t, d, id); got != "awaiting_matches" {
		t.Fatalf("status after resolve = %q, want awaiting_matches", got)
	}
	// The user links the candidate (resolve kept it pending: the entity's
	// birth_date is NULL while the file has one — the one-side-alone rule).
	if _, err := d.X.NewQuery(`UPDATE import_matches SET decision = 'link', matched_id = {:c}::uuid, decided_at = now()
		WHERE import_job_id = {:job}::uuid AND entity = 'candidate'`).
		Bind(dbx.Params{"c": cand, "job": id}).WithContext(bg).Execute(); err != nil {
		t.Fatal(err)
	}
	commitsetStatus(t, d, id, "diffing")
	commitrunDiff(t, d, id, "all")
	if got := commitstatusOf(t, d, id); got != "awaiting_commit" {
		t.Fatalf("status after diff = %q, want awaiting_commit", got)
	}

	// The diff must have computed the conflict and the fill.
	var fill bool
	var conflictN int
	if err := d.X.NewQuery(`SELECT attributes ? 'birth_date',
			(SELECT count(*) FROM import_conflicts c WHERE c.import_match_id = m.id AND c.kind = 'db_vs_file' AND c.decision = 'take_file')
		FROM import_matches m WHERE import_job_id = {:job}::uuid AND entity = 'candidate'`).
		Bind(dbx.Params{"job": id}).WithContext(bg).Row(&fill, &conflictN); err != nil {
		t.Fatal(err)
	}
	if !fill || conflictN != 1 {
		t.Fatalf("fill=%v conflicts=%d, want the birth_date fill and one take_file conflict", fill, conflictN)
	}

	commitsetStatus(t, d, id, "commit_queued")
	deps, rec, _ := commitDeps(d, nil, false)
	if err := pipeline.RunCommit(bg, deps, pipeline.CommitArgs{ImportJobID: id}); err != nil {
		t.Fatalf("pipeline.RunCommit: %v", err)
	}
	if len(rec.scopes) != 0 {
		t.Fatalf("re-diff scopes = %v, want none", rec.scopes)
	}

	var birth, nat any
	if err := d.X.NewQuery(`SELECT birth_date::text, nationality FROM candidates WHERE id = {:c}::uuid`).
		Bind(dbx.Params{"c": cand}).WithContext(bg).Row(&birth, &nat); err != nil {
		t.Fatal(err)
	}
	if birth == nil || fmt.Sprintf("%v", birth) != "1980-05-05" {
		t.Fatalf("birth_date = %v, want 1980-05-05 (the fill must reach the linked entity)", birth)
	}
	if fmt.Sprintf("%v", nat) != "Italiana" {
		t.Fatalf("nationality = %v, want Italiana (take_file must reach the linked entity)", nat)
	}
}

var _ = dbx.Params{}
