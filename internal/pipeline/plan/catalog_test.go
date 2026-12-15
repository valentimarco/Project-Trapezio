package plan_test

import (
	"reflect"
	"testing"

	"gyver/internal/pipeline/plan"
)

func TestCatalog_ExactValues(t *testing.T) {
	want := []string{
		"client.name", "client.fee_percentage", "client.courtesy_emails", "client.requires_po",
		"candidate.full_name", "candidate.first_name", "candidate.last_name", "candidate.birth_date", "candidate.nationality", "candidate.main_role",
		"account_manager.name", "account_manager.email",
		"placement.signed_at", "placement.start_date", "placement.end_date", "placement.ral", "placement.fee_percentage", "placement.fee_amount", "placement.fee_invoiced",
		"invoice.number", "invoice.issued_at",
		"subscription.amount", "subscription.renewal_day", "subscription.started_at", "subscription.cancelled_at",
		"extra", "ignore",
	}
	var got []string
	for _, tg := range plan.AllTargets() {
		got = append(got, string(tg))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("catalog mismatch:\n got %v\nwant %v", got, want)
	}
	if len(want) != 27 {
		t.Fatalf("expected 27 targets, have %d", len(want))
	}
}

func TestCatalog_ParsersAndRoles(t *testing.T) {
	parsers := []plan.Parser{plan.ParserText, plan.ParserInt, plan.ParserMoney, plan.ParserPercent, plan.ParserDate, plan.ParserBool, plan.ParserEmailList, plan.ParserFullName}
	want := []string{"text", "int", "money", "percent", "date", "bool", "email_list", "full_name"}
	for i, p := range parsers {
		if string(p) != want[i] {
			t.Errorf("parser %d = %q, want %q", i, p, want[i])
		}
	}
	if plan.RoleRecords != "records" || plan.RoleContinuation != "continuation" || plan.RoleSkip != "skip" {
		t.Errorf("unexpected sheet roles")
	}
}
