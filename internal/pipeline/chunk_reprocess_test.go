// The row re-processing used by review step 2's PATCH handler: same parse →
// defaults → validate code as the process-chunk stage, patches replacing
// their cell (an empty patch clears it), and the same hash rule.
package pipeline

import (
	"crypto/sha256"
	"encoding/json"
	"testing"

	"gyver/internal/pipeline/plan"
)

var reprocessPlan = plan.Sheet{
	Name: "Dati", Role: plan.RoleRecords, HeaderRow: 1,
	Columns: []plan.Column{
		{Index: 0, Header: "Cliente", Target: plan.ClientName, Parser: plan.ParserText},
		{Index: 1, Header: "RAL", Target: plan.PlacementRAL, Parser: plan.ParserMoney},
	},
	Defaults: map[plan.Target]string{},
}

// TestReprocess_PatchParsesAndValidates: a money patch parses into the
// canonical string, an unparseable patch records the issue and leaves the
// target unset, and the hash follows the data.
func TestReprocess_PatchParsesAndValidates(t *testing.T) {
	r := Reprocess(reprocessPlan, map[string]any{"client.name": "Acme"}, nil,
		map[string]string{"placement.ral": "30000"})
	if r.Data["placement.ral"] != "30000" {
		t.Fatalf("data = %v, want the parsed RAL", r.Data)
	}
	// RAL set, client set, no issues → valid.
	if len(r.Issues) != 0 {
		t.Fatalf("issues = %v, want none", r.Issues)
	}
	if r.Status != statusValid {
		t.Fatalf("status = %q, want valid", r.Status)
	}
	b, _ := json.Marshal(r.Data)
	want := sha256.Sum256(b)
	if string(r.Hash) != string(want[:]) {
		t.Fatalf("hash does not follow the data")
	}

	// An unparseable patch records the issue and leaves the target unset.
	r = Reprocess(reprocessPlan, map[string]any{"client.name": "Acme"}, nil,
		map[string]string{"placement.ral": "abc"})
	found := false
	for _, i := range r.Issues {
		if i.Code == "unparseable" && i.Field == string(plan.PlacementRAL) {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %v, want unparseable on placement.ral", r.Issues)
	}
	if _, ok := r.Data["placement.ral"]; ok {
		t.Fatalf("data holds a value for an unparseable patch: %v", r.Data)
	}
	if r.Status != statusNeedsReview {
		t.Fatalf("status = %q, want needs_review", r.Status)
	}

	// An empty patch clears the target (an empty cell never becomes a key)
	// and ral_missing comes back.
	r = Reprocess(reprocessPlan, map[string]any{"client.name": "Acme", "placement.ral": "30000"}, nil,
		map[string]string{"placement.ral": ""})
	if _, ok := r.Data["placement.ral"]; ok {
		t.Fatalf("empty patch did not clear the value: %v", r.Data)
	}
	if len(r.Issues) != 1 || r.Issues[0].Code != "ral_missing" {
		t.Fatalf("issues = %v, want ral_missing", r.Issues)
	}

	// Unknown patch keys are ignored.
	r = Reprocess(reprocessPlan, map[string]any{"client.name": "Acme", "placement.ral": "30000"}, nil,
		map[string]string{"ghost.column": "x"})
	if len(r.Issues) != 0 || r.Status != statusValid {
		t.Fatalf("unknown patch key changed the row: %v %q", r.Issues, r.Status)
	}
}

// TestReprocess_FullNameSplits: a candidate.full_name patch replaces both
// halves of the stored name.
func TestReprocess_FullNameSplits(t *testing.T) {
	p := plan.Sheet{
		Name: "Dati", Role: plan.RoleRecords, HeaderRow: 1,
		Columns: []plan.Column{
			{Index: 0, Header: "Cliente", Target: plan.ClientName, Parser: plan.ParserText},
			{Index: 1, Header: "Candidato", Target: plan.CandidateFullName, Parser: plan.ParserFullName},
		},
		Defaults: map[plan.Target]string{},
	}
	r := Reprocess(p, map[string]any{
		"client.name": "Acme", "candidate.first_name": "Mario", "candidate.last_name": "Rossi",
	}, nil, map[string]string{"candidate.full_name": "Luca   Bianchi"})
	if r.Data["candidate.first_name"] != "Luca" || r.Data["candidate.last_name"] != "Bianchi" {
		t.Fatalf("data = %v, want the split new name", r.Data)
	}
}
