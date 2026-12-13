package plan_test

import (
	"reflect"
	"strings"
	"testing"

	"gyver/internal/pipeline/parse"
	"gyver/internal/pipeline/plan"
)

func TestLLMSchema_TargetEnum(t *testing.T) {
	s := plan.LLMSchema()
	defs, ok := s["$defs"].(map[string]any)
	if !ok {
		t.Fatalf("schema has no $defs: %#v", s)
	}
	targetDef, ok := defs["plan.Target"].(map[string]any)
	if !ok {
		t.Fatalf("schema has no plan.Target definition: %#v", defs)
	}
	rawEnum, ok := targetDef["enum"].([]any)
	if !ok {
		t.Fatalf("plan.Target has no enum: %#v", targetDef)
	}
	got := make([]plan.Target, 0, len(rawEnum))
	for _, e := range rawEnum {
		v, ok := e.(string)
		if !ok {
			t.Fatalf("enum entry %#v is not a string", e)
		}
		got = append(got, plan.Target(v))
	}
	if !reflect.DeepEqual(got, plan.AllTargets()) {
		t.Errorf("target enum mismatch:\n got %v\nwant %v", got, plan.AllTargets())
	}

	parserDef, ok := defs["plan.Parser"].(map[string]any)
	if !ok {
		t.Fatalf("schema has no plan.Parser definition: %#v", defs)
	}
	parserEnum, ok := parserDef["enum"].([]any)
	if !ok || len(parserEnum) != 8 {
		t.Errorf("plan.Parser enum missing or wrong size: %#v", parserDef["enum"])
	}

	roleDef, ok := defs["plan.SheetRole"].(map[string]any)
	if !ok {
		t.Fatalf("schema has no plan.SheetRole definition: %#v", defs)
	}
	roleEnum, ok := roleDef["enum"].([]any)
	if !ok || len(roleEnum) != 3 {
		t.Errorf("plan.SheetRole enum missing or wrong size: %#v", roleDef["enum"])
	}
}

func TestLLMSchema_StrictAndNoDefaults(t *testing.T) {
	s := plan.LLMSchema()

	props, ok := s["properties"].(map[string]any)
	if !ok {
		t.Fatalf("root schema has no properties: %#v", s)
	}
	if _, has := props["defaults"]; has {
		t.Errorf("LLM schema must not contain a defaults property")
	}
	required, ok := s["required"].([]any)
	if !ok || len(required) != len(props) {
		t.Fatalf("root schema not strict: required = %#v, properties = %d", s["required"], len(props))
	}
	reqSet := map[string]bool{}
	for _, r := range required {
		reqSet[r.(string)] = true
	}
	for name := range props {
		if !reqSet[name] {
			t.Errorf("property %q missing from required", name)
		}
	}
	if ap, ok := s["additionalProperties"]; !ok || ap != false {
		t.Errorf("root additionalProperties = %#v, want false", s["additionalProperties"])
	}

	// Every object definition must be strict too.
	walk(t, s, "root")
}

func walk(t *testing.T, node any, path string) {
	t.Helper()
	switch n := node.(type) {
	case map[string]any:
		typ, _ := n["type"].(string)
		if typ == "object" {
			if props, ok := n["properties"].(map[string]any); ok {
				req, _ := n["required"].([]any)
				if len(req) != len(props) {
					t.Errorf("%s: %d required for %d properties", path, len(req), len(props))
				}
				if ap, ok := n["additionalProperties"]; !ok || ap != false {
					t.Errorf("%s: additionalProperties = %#v, want false", path, ap)
				}
				for k, v := range props {
					walk(t, v, path+"."+k)
				}
			}
		}
		if items, ok := n["items"]; ok {
			walk(t, items, path+".items")
		}
		if defs, ok := n["$defs"].(map[string]any); ok {
			for k, v := range defs {
				walk(t, v, path+".$defs."+k)
			}
		}
	case []any:
		for _, v := range n {
			walk(t, v, path+"[]")
		}
	}
}

func TestValidatePlan_BadIndexAndDuplicateTarget(t *testing.T) {
	s := &plan.Sheet{
		Role: plan.RoleRecords,
		Columns: []plan.Column{
			{Index: 99, Header: "Ghost", Target: plan.PlacementRAL, Parser: plan.ParserMoney, Confidence: 0.9},
			{Index: 0, Header: "RAL", Target: plan.PlacementRAL, Parser: plan.ParserMoney, Confidence: 0.9},
			{Index: 1, Header: "RAL due", Target: plan.PlacementRAL, Parser: plan.ParserMoney, Confidence: 0.4},
		},
	}
	warnings := plan.Validate(s, 2)
	if len(warnings) != 2 {
		t.Fatalf("got %d warnings (%v), want 2", len(warnings), warnings)
	}
	if len(s.Columns) != 2 {
		t.Fatalf("got %d columns after validate, want 2", len(s.Columns))
	}
	if s.Columns[0].Index != 0 || s.Columns[0].Target != plan.PlacementRAL {
		t.Errorf("column 0 = %+v, want index 0 with target placement.ral", s.Columns[0])
	}
	if s.Columns[1].Index != 1 || s.Columns[1].Target != plan.Ignore {
		t.Errorf("column 1 = %+v, want index 1 demoted to ignore", s.Columns[1])
	}
}

func TestValidatePlan_ExtraIgnoreNeverDemoted(t *testing.T) {
	s := &plan.Sheet{
		Role: plan.RoleRecords,
		Columns: []plan.Column{
			{Index: 0, Header: "A", Target: plan.Extra, Parser: plan.ParserText, Confidence: 0.5},
			{Index: 1, Header: "B", Target: plan.Extra, Parser: plan.ParserText, Confidence: 0.2},
			{Index: 2, Header: "C", Target: plan.Ignore, Parser: plan.ParserText, Confidence: 0.2},
			{Index: 3, Header: "D", Target: plan.Ignore, Parser: plan.ParserText, Confidence: 0.9},
		},
	}
	warnings := plan.Validate(s, 4)
	if len(warnings) != 0 {
		t.Fatalf("got warnings %v, want none", warnings)
	}
	for i, want := range []plan.Target{plan.Extra, plan.Extra, plan.Ignore, plan.Ignore} {
		if s.Columns[i].Target != want {
			t.Errorf("column %d target = %q, want %q", i, s.Columns[i].Target, want)
		}
	}
}

func TestConfirmCheck_PerEntity(t *testing.T) {
	// subscription needs only a client.
	s1 := plan.Sheet{
		Role:      plan.RoleRecords,
		HeaderRow: 1,
		Columns: []plan.Column{
			{Index: 0, Header: "Importo", Target: plan.SubscriptionAmount, Parser: plan.ParserMoney},
			{Index: 1, Header: "Azienda", Target: plan.ClientName, Parser: plan.ParserText},
		},
	}
	fatal, _ := plan.ConfirmCheck([]plan.Sheet{s1})
	if len(fatal) != 0 {
		t.Errorf("subscription + client: got fatal %v, want none", fatal)
	}

	// placement needs a candidate too.
	s2 := plan.Sheet{
		Name:      "Foglio1",
		Role:      plan.RoleRecords,
		HeaderRow: 1,
		Columns: []plan.Column{
			{Index: 0, Header: "RAL", Target: plan.PlacementRAL, Parser: plan.ParserMoney},
			{Index: 1, Header: "Azienda", Target: plan.ClientName, Parser: plan.ParserText},
		},
	}
	fatal, _ = plan.ConfirmCheck([]plan.Sheet{s2})
	if len(fatal) != 1 {
		t.Fatalf("placement + client: got %d fatal (%v), want 1", len(fatal), fatal)
	}
	if !strings.Contains(fatal[0], "candidate") || !strings.Contains(fatal[0], `sheet "Foglio1"`) {
		t.Errorf("fatal message = %q, want sheet name and candidate identity", fatal[0])
	}

	// a default for the candidate satisfies the rule.
	s2.Defaults = map[plan.Target]string{plan.CandidateFullName: "Rossi"}
	fatal, _ = plan.ConfirmCheck([]plan.Sheet{s2})
	if len(fatal) != 0 {
		t.Errorf("placement + client + candidate default: got fatal %v, want none", fatal)
	}

	// first_name + last_name also satisfy candidate identity.
	s2.Defaults = nil
	s2.Columns = append(s2.Columns,
		plan.Column{Index: 2, Header: "Nome", Target: plan.CandidateFirstName, Parser: plan.ParserText},
		plan.Column{Index: 3, Header: "Cognome", Target: plan.CandidateLastName, Parser: plan.ParserText})
	fatal, _ = plan.ConfirmCheck([]plan.Sheet{s2})
	if len(fatal) != 0 {
		t.Errorf("placement with first+last name: got fatal %v, want none", fatal)
	}

	// subscription without a client is fatal.
	s3 := plan.Sheet{
		Role:      plan.RoleRecords,
		HeaderRow: 1,
		Columns:   []plan.Column{{Index: 0, Header: "Importo", Target: plan.SubscriptionAmount, Parser: plan.ParserMoney}},
	}
	fatal, _ = plan.ConfirmCheck([]plan.Sheet{s3})
	if len(fatal) != 1 || !strings.Contains(fatal[0], "client") {
		t.Errorf("subscription without client: got %v, want one fatal mentioning client", fatal)
	}

	// client fields alone need client.name.
	s4 := plan.Sheet{
		Role:      plan.RoleRecords,
		HeaderRow: 1,
		Columns:   []plan.Column{{Index: 0, Header: "Fee", Target: plan.ClientFeePercentage, Parser: plan.ParserPercent}},
	}
	fatal, _ = plan.ConfirmCheck([]plan.Sheet{s4})
	if len(fatal) != 1 || !strings.Contains(fatal[0], "client") {
		t.Errorf("client fields without client.name: got %v, want one fatal mentioning client", fatal)
	}
	s4.Defaults = map[plan.Target]string{plan.ClientName: "Acme"}
	fatal, _ = plan.ConfirmCheck([]plan.Sheet{s4})
	if len(fatal) != 0 {
		t.Errorf("client fields with client.name default: got fatal %v, want none", fatal)
	}

	// non-records sheets never raise entity fatals.
	s5 := plan.Sheet{
		Role:    plan.RoleSkip,
		Columns: []plan.Column{{Index: 0, Header: "RAL", Target: plan.PlacementRAL, Parser: plan.ParserMoney}},
	}
	fatal, _ = plan.ConfirmCheck([]plan.Sheet{s5})
	if len(fatal) != 0 {
		t.Errorf("skip sheet with placement: got fatal %v, want none", fatal)
	}
}

// TestConfirmCheck_UnnamedSheetLabel: a plan without a name (LLM plans carry
// none) is labelled sheet #<index> in the messages.
func TestConfirmCheck_UnnamedSheetLabel(t *testing.T) {
	s := plan.Sheet{
		Role:      plan.RoleRecords,
		HeaderRow: 1,
		Columns:   []plan.Column{{Index: 0, Header: "RAL", Target: plan.PlacementRAL, Parser: plan.ParserMoney}},
	}
	fatal, _ := plan.ConfirmCheck([]plan.Sheet{s})
	if len(fatal) < 2 {
		t.Fatalf("unnamed sheet fatals = %v, want the client and candidate messages", fatal)
	}
	for _, m := range fatal {
		if !strings.Contains(m, "sheet #0") {
			t.Errorf("fatal message %q not labelled sheet #0", m)
		}
	}
}

// TestConfirmCheck_HeaderRowRequired: a records or continuation sheet whose
// header_row is below 1 (unset or zero — an unanchored LLM answer, a lost plan
// edit) is fatal and names the sheet; a skip sheet may keep 0.
func TestConfirmCheck_HeaderRowRequired(t *testing.T) {
	records := plan.Sheet{
		Name: "Dati",
		Role: plan.RoleRecords,
		Columns: []plan.Column{
			{Index: 0, Header: "Azienda", Target: plan.ClientName, Parser: plan.ParserText},
		},
	}
	records.HeaderRow = 0
	fatal, _ := plan.ConfirmCheck([]plan.Sheet{records})
	if len(fatal) != 1 || !strings.Contains(fatal[0], `sheet "Dati"`) ||
		!strings.Contains(fatal[0], "header_row") {
		t.Fatalf("records header_row 0: fatal = %v, want one message naming the sheet", fatal)
	}

	continuation := plan.Sheet{Name: "Gen", Role: plan.RoleContinuation}
	continuation.HeaderRow = -1
	fatal, _ = plan.ConfirmCheck([]plan.Sheet{continuation})
	if len(fatal) != 1 || !strings.Contains(fatal[0], "header_row") {
		t.Fatalf("continuation header_row -1: fatal = %v, want one message", fatal)
	}

	// A skip sheet contributes no rows: header_row 0 stays legal.
	skip := plan.Sheet{Name: "Note", Role: plan.RoleSkip}
	fatal, _ = plan.ConfirmCheck([]plan.Sheet{skip})
	if len(fatal) != 0 {
		t.Fatalf("skip header_row 0: fatal = %v, want none", fatal)
	}

	// One is enough: header_row 1 passes.
	records.HeaderRow = 1
	fatal, _ = plan.ConfirmCheck([]plan.Sheet{records})
	if len(fatal) != 0 {
		t.Fatalf("records header_row 1: fatal = %v, want none", fatal)
	}
}

func TestConfirmCheck_Warnings(t *testing.T) {
	s1 := plan.Sheet{Name: "Gen", Role: plan.RoleContinuation, HeaderRow: 1}
	s2 := plan.Sheet{Name: "Note", Role: plan.RoleSkip}
	_, warnings := plan.ConfirmCheck([]plan.Sheet{s1, s2})
	if len(warnings) != 2 {
		t.Fatalf("got %d warnings (%v), want 2", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "continuation_of") {
		t.Errorf("continuation warning = %q, want mention of continuation_of", warnings[0])
	}
	if !strings.Contains(warnings[1], "skip_reason") {
		t.Errorf("skip warning = %q, want mention of skip_reason", warnings[1])
	}
}

func TestEmptyPlan_AllIgnore(t *testing.T) {
	s := plan.EmptyPlan([]string{"Azienda", "RAL", "Note"})
	if s.Role != plan.RoleRecords {
		t.Errorf("role = %q, want records", s.Role)
	}
	if len(s.Columns) != 3 {
		t.Fatalf("got %d columns, want 3", len(s.Columns))
	}
	for i, c := range s.Columns {
		if c.Index != i || c.Header != []string{"Azienda", "RAL", "Note"}[i] ||
			c.Target != plan.Ignore || c.Confidence != 0 {
			t.Errorf("column %d = %+v, want index %d, ignore, confidence 0", i, c, i)
		}
	}
}

func TestColumnPlanOnly_StripsDefaults(t *testing.T) {
	s := plan.Sheet{
		Role: plan.RoleRecords,
		Columns: []plan.Column{
			{Index: 0, Header: "RAL", Target: plan.PlacementRAL, Parser: plan.ParserMoney},
		},
		Defaults: map[plan.Target]string{plan.CandidateFullName: "Rossi"},
	}
	only := plan.ColumnPlanOnly(s)
	if len(only.Defaults) != 0 {
		t.Errorf("defaults not stripped: %#v", only.Defaults)
	}
	if len(s.Defaults) != 1 {
		t.Errorf("input sheet was modified: %#v", s.Defaults)
	}
	if len(only.Columns) != 1 || only.Columns[0].Target != plan.PlacementRAL {
		t.Errorf("columns not preserved: %+v", only.Columns)
	}
}

func TestPreview_ShowsIssues(t *testing.T) {
	s := plan.Sheet{
		Role: plan.RoleRecords,
		Columns: []plan.Column{
			{Index: 0, Header: "Importo", Target: plan.SubscriptionAmount, Parser: plan.ParserMoney},
			{Index: 1, Header: "Note", Target: plan.Extra, Parser: plan.ParserText},
		},
	}
	rows := [][]string{
		{"abc", "ok"},
		{"1.234,56", "fine"},
	}
	preview := plan.Preview(s, rows)
	if len(preview) != 2 {
		t.Fatalf("got %d preview rows, want 2", len(preview))
	}
	cell := preview[0][0]
	if cell.Issue == nil || cell.Issue.Code != parse.IssueUnparseable {
		t.Errorf("cell 0 of row 0 = %+v, want unparseable issue", cell)
	}
	if preview[1][0].Value == nil || preview[1][0].Issue != nil {
		t.Errorf("cell 0 of row 1 = %+v, want a parsed value", preview[1][0])
	}
	if preview[1][0].Raw != "1.234,56" {
		t.Errorf("raw = %q, want original cell", preview[1][0].Raw)
	}
}

func TestPreview_ShortRow(t *testing.T) {
	s := plan.Sheet{
		Role: plan.RoleRecords,
		Columns: []plan.Column{
			{Index: 0, Header: "A", Target: plan.CandidateFullName, Parser: plan.ParserFullName},
			{Index: 1, Header: "B", Target: plan.CandidateBirthDate, Parser: plan.ParserDate},
		},
	}
	preview := plan.Preview(s, [][]string{{"Mario Rossi"}})
	cell := preview[0][1]
	if cell.Raw != "" {
		t.Errorf("missing cell raw = %q, want empty", cell.Raw)
	}
	if cell.Issue != nil {
		t.Errorf("missing cell should not raise an issue, got %+v", cell.Issue)
	}
}

// TestConfirmCheck_RecordsSheetMapsNothing: a records sheet whose columns are
// all ignore/extra (the empty plan a failed LLM call falls back to) would
// import nothing without anyone noticing: fatal, the user maps it or marks it
// skip. A skip sheet maps nothing legitimately.
func TestConfirmCheck_RecordsSheetMapsNothing(t *testing.T) {
	empty := plan.Sheet{
		Name:      "Placement 2024",
		Role:      plan.RoleRecords,
		HeaderRow: 1,
		Columns: []plan.Column{
			{Index: 0, Header: "Telefono", Target: plan.Ignore, Parser: plan.ParserText},
			{Index: 1, Header: "Note", Target: plan.Extra, Parser: plan.ParserText},
		},
	}
	fatal, _ := plan.ConfirmCheck([]plan.Sheet{empty})
	if len(fatal) != 1 || !strings.Contains(fatal[0], `sheet "Placement 2024"`) ||
		!strings.Contains(fatal[0], "maps no column") {
		t.Fatalf("fatal = %v, want one 'maps no column' message naming the sheet", fatal)
	}

	reason := "notes"
	skip := plan.Sheet{Name: "Note", Role: plan.RoleSkip, SkipReason: &reason, Columns: empty.Columns}
	if fatal, _ := plan.ConfirmCheck([]plan.Sheet{skip}); len(fatal) != 0 {
		t.Fatalf("skip sheet: fatal = %v, want none", fatal)
	}
}
