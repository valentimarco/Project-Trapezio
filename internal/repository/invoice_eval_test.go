package repository

import (
	"strings"
	"testing"
	"time"

	"gyver/internal/db"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func mustDec(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mustDate(t *testing.T, s string) *time.Time {
	t.Helper()
	parsed, err := time.Parse(dateLayout, s)
	if err != nil {
		t.Fatal(err)
	}
	return &parsed
}

func ruleSet(configured bool, rules ...Rule) *RuleSet {
	return &RuleSet{Configured: configured, Rules: db.JSONB[[]Rule]{V: rules}}
}

func TestEvaluate_ClientSetup(t *testing.T) {
	client := uuid.New()
	today := *mustDate(t, "2026-03-16")
	unconfigured := Evaluate(EvalInput{ClientID: client, Today: today})
	if len(unconfigured.Missing) != 1 {
		t.Fatalf("missing = %+v", unconfigured.Missing)
	}
	m := unconfigured.Missing[0]
	if m.Key != "client:"+client.String()+":rules" || m.Kind != "client_setup" ||
		m.Label != "Billing rules" || m.Input != nil || m.Source != nil ||
		m.RuleID != nil || m.CurrentValue != nil {
		t.Fatalf("client_setup item = %+v", m)
	}
	if len(unconfigured.RuleChecks) != 1 || unconfigured.RuleChecks[0].Type != "client_configured" ||
		unconfigured.RuleChecks[0].Passed || unconfigured.RuleChecks[0].RuleID != nil ||
		unconfigured.RuleChecks[0].Message != "Billing rules are not configured for this client" {
		t.Fatalf("checks = %+v", unconfigured.RuleChecks)
	}
	if unconfigured.Status != "blocked" {
		t.Fatalf("status = %q", unconfigured.Status)
	}

	configured := Evaluate(EvalInput{
		ClientID: client, Today: today, RuleSet: ruleSet(true),
	})
	if len(configured.Missing) != 0 || configured.Status != "ready_for_review" {
		t.Fatalf("configured = %+v", configured)
	}
	if len(configured.RuleChecks) != 1 || !configured.RuleChecks[0].Passed ||
		configured.RuleChecks[0].Message != "Billing rules are configured for this client" {
		t.Fatalf("configured checks = %+v", configured.RuleChecks)
	}
}

func TestEvaluate_MissingKindsAndOrder(t *testing.T) {
	client := uuid.New()
	placement := uuid.New()
	extID := uuid.New()
	poID := uuid.New()
	today := *mustDate(t, "2026-03-16")
	tmpl := &InvoiceTemplate{Fields: db.JSONB[[]TemplateField]{V: []TemplateField{
		{Key: "crm_id", Label: "CRM id", Input: "text", Required: true},
		{Key: "cost_center", Label: "Cost center", Input: "text", Required: false},
		{Key: "accounting_email", Label: "Accounting email", Input: "email", Required: true},
	}}}
	rs := ruleSet(true,
		Rule{ID: extID, Type: "require_external_id", Key: "crm_id", Label: "CRM id"},
		Rule{ID: poID, Type: "require_po"},
	)
	out := Evaluate(EvalInput{
		ClientID: client, Status: "blocked", Today: today,
		RuleSet: rs, Template: tmpl,
		Charges: []EvalCharge{{
			Source: "placement",
			Placement: &EvalPlacement{
				ID: placement, CandidateName: "Anna Bianchi",
				FeePercentage: mustDec(t, "15"),
			},
		}},
	})
	if len(out.Missing) != 4 {
		t.Fatalf("missing = %+v", out.Missing)
	}
	keys := []string{"fields.crm_id", "invoice:po_number", "fields.accounting_email",
		"placement:" + placement.String() + ":ral"}
	for i, want := range keys {
		if out.Missing[i].Key != want {
			t.Fatalf("missing[%d] = %+v, want key %s", i, out.Missing[i], want)
		}
	}
	crm := out.Missing[0]
	if crm.Kind != "invoice_field" || crm.Label != "CRM id" || crm.Input == nil || *crm.Input != "text" ||
		crm.RuleID == nil || *crm.RuleID != extID || crm.Source != nil || crm.CurrentValue != nil {
		t.Fatalf("crm item = %+v", crm)
	}
	po := out.Missing[1]
	if po.Kind != "invoice_field" || po.Input == nil || *po.Input != "text" ||
		po.RuleID == nil || *po.RuleID != poID {
		t.Fatalf("po item = %+v", po)
	}
	email := out.Missing[2]
	if email.Kind != "invoice_field" || email.Label != "Accounting email" ||
		email.Input == nil || *email.Input != "email" || email.RuleID != nil {
		t.Fatalf("template item = %+v", email)
	}
	ral := out.Missing[3]
	if ral.Kind != "owned_field" || ral.Label != "RAL · Anna Bianchi" ||
		ral.Input == nil || *ral.Input != "money" || ral.RuleID != nil ||
		ral.Source == nil || ral.Source.Entity != "placement" ||
		ral.Source.ID != placement || ral.Source.Field != "ral" {
		t.Fatalf("ral item = %+v", ral)
	}
	if out.Status != "blocked" {
		t.Fatalf("status = %q", out.Status)
	}
	// Rule checks: client_configured first, then the rule blocks in order.
	if len(out.RuleChecks) != 3 ||
		out.RuleChecks[0].Type != "client_configured" ||
		out.RuleChecks[1].Type != "require_external_id" ||
		out.RuleChecks[1].Passed || out.RuleChecks[1].Message != "CRM id is missing" ||
		out.RuleChecks[2].Type != "require_po" || out.RuleChecks[2].Passed {
		t.Fatalf("checks = %+v", out.RuleChecks)
	}
}

func TestEvaluate_RuleChecks(t *testing.T) {
	client := uuid.New()
	extID := uuid.New()
	poID := uuid.New()
	termsID := uuid.New()
	ccID := uuid.New()
	today := *mustDate(t, "2026-03-16")
	po := "PO-1"
	fields := map[string]string{"crm_id": "CRM-9"}
	out := Evaluate(EvalInput{
		ClientID: client, Today: today, PONumber: &po, Fields: fields,
		RuleSet: ruleSet(true,
			Rule{ID: extID, Type: "require_external_id", Key: "crm_id", Label: "CRM id"},
			Rule{ID: poID, Type: "require_po"},
			Rule{ID: termsID, Type: "payment_terms", Days: intPtr(30)},
			Rule{ID: ccID, Type: "courtesy_copies", Emails: []string{"a@b.it", "c@d.it"}},
		),
	})
	if len(out.Missing) != 0 || out.Status != "ready_for_review" {
		t.Fatalf("out = %+v", out)
	}
	checks := out.RuleChecks
	if len(checks) != 5 {
		t.Fatalf("checks = %+v", checks)
	}
	if !checks[1].Passed || checks[1].Message != "CRM id is present" {
		t.Fatalf("external = %+v", checks[1])
	}
	if !checks[2].Passed || checks[2].Message != "PO number is present" {
		t.Fatalf("po = %+v", checks[2])
	}
	if !checks[3].Passed || checks[3].Message != "Due 30 days after issue (projected 2026-04-15)" {
		t.Fatalf("terms = %+v", checks[3])
	}
	if out.DueDate == nil || out.DueDate.Format(dateLayout) != "2026-04-15" {
		t.Fatalf("due = %v", out.DueDate)
	}
	if !checks[4].Passed || checks[4].Message != "Copies to a@b.it, c@d.it" {
		t.Fatalf("cc = %+v", checks[4])
	}

	// Issued invoices anchor payment terms on the issue date.
	issuedAt := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	issued := Evaluate(EvalInput{
		ClientID: client, Today: today, Status: "issued", IssuedAt: &issuedAt,
		RuleSet: ruleSet(true, Rule{ID: termsID, Type: "payment_terms", Days: intPtr(28)}),
	})
	if issued.DueDate == nil || issued.DueDate.Format(dateLayout) != "2026-10-29" {
		t.Fatalf("issued due = %v", issued.DueDate)
	}

	// Invalid courtesy copies fail their check.
	badCC := Evaluate(EvalInput{
		ClientID: client, Today: today, Status: "ready_for_review",
		RuleSet: ruleSet(true, Rule{ID: ccID, Type: "courtesy_copies", Emails: []string{"nope"}}),
	})
	if badCC.RuleChecks[1].Passed || !strings.Contains(badCC.RuleChecks[1].Message, "Invalid") {
		t.Fatalf("bad cc = %+v", badCC.RuleChecks[1])
	}
}

func intPtr(n int) *int { return &n }

func TestEvaluate_BillingDateRule(t *testing.T) {
	client := uuid.New()
	ruleID := uuid.New()
	start := *mustDate(t, "2026-03-01")
	placement := uuid.New()
	rs := ruleSet(true, Rule{
		ID: ruleID, Type: "billing_date", Anchor: "start_date", OffsetDays: intPtr(15),
	})
	charges := []EvalCharge{{
		Source: "placement",
		Placement: &EvalPlacement{
			ID: placement, StartDate: &start,
			SignedAt:      *mustDate(t, "2026-02-20"),
			CandidateName: "Anna Bianchi", RAL: decPtr(mustDec(t, "30000")),
			FeePercentage: mustDec(t, "15"),
		},
	}}
	// Not reached yet: status is blocked even without a missing item.
	early := Evaluate(EvalInput{
		ClientID: client, Status: "ready_for_review", Today: *mustDate(t, "2026-03-15"),
		RuleSet: rs, Charges: charges,
	})
	check := early.RuleChecks[1]
	if check.Passed || check.Message != "Billing date 2026-03-16 (start 2026-03-01 + 15 days) not reached" {
		t.Fatalf("early check = %+v", check)
	}
	if early.Status != "blocked" {
		t.Fatalf("early status = %q", early.Status)
	}
	if early.BillingDate == nil || early.BillingDate.Format(dateLayout) != "2026-03-16" {
		t.Fatalf("early billing date = %v", early.BillingDate)
	}

	// Reached on the date itself.
	dueDay := Evaluate(EvalInput{
		ClientID: client, Status: "blocked", Today: *mustDate(t, "2026-03-16"),
		RuleSet: rs, Charges: charges,
	})
	check = dueDay.RuleChecks[1]
	if !check.Passed || check.Message != "Billing date 2026-03-16 (start 2026-03-01 + 15 days) reached" {
		t.Fatalf("due day check = %+v", check)
	}
	if dueDay.Status != "ready_for_review" {
		t.Fatalf("due day status = %q", dueDay.Status)
	}

	// signed_at anchor and negative offset.
	signedRS := ruleSet(true, Rule{
		ID: ruleID, Type: "billing_date", Anchor: "signed_at", OffsetDays: intPtr(-5),
	})
	signed := Evaluate(EvalInput{
		ClientID: client, Status: "ready_for_review", Today: *mustDate(t, "2026-02-15"),
		RuleSet: signedRS, Charges: charges,
	})
	if check := signed.RuleChecks[1]; !check.Passed ||
		check.Message != "Billing date 2026-02-15 (signed 2026-02-20 - 5 days) reached" {
		t.Fatalf("signed check = %+v", check)
	}

	// No placement date at all fails the check.
	missingDate := Evaluate(EvalInput{
		ClientID: client, Status: "ready_for_review", Today: *mustDate(t, "2026-03-16"),
		RuleSet: rs,
	})
	if missingDate.RuleChecks[1].Passed || missingDate.Status != "blocked" {
		t.Fatalf("missing date = %+v", missingDate)
	}
}

func decPtr(d decimal.Decimal) *decimal.Decimal { return &d }

func TestEvaluate_BillingDateDefaultAndExisting(t *testing.T) {
	client := uuid.New()
	start := *mustDate(t, "2026-03-01")
	period := *mustDate(t, "2026-09-01")
	ral := mustDec(t, "30000")
	placed := Evaluate(EvalInput{
		ClientID: client, Today: *mustDate(t, "2026-03-16"), RuleSet: ruleSet(true),
		Charges: []EvalCharge{{
			Source: "placement",
			Placement: &EvalPlacement{
				ID: uuid.New(), StartDate: &start, RAL: &ral,
				FeePercentage: mustDec(t, "15"), CandidateName: "A",
			},
		}},
	})
	if placed.BillingDate == nil || placed.BillingDate.Format(dateLayout) != "2026-03-01" {
		t.Fatalf("default billing date = %v", placed.BillingDate)
	}
	sub := Evaluate(EvalInput{
		ClientID: client, Today: *mustDate(t, "2026-03-16"),
		RuleSet: ruleSet(true), PeriodStart: &period,
	})
	if sub.BillingDate == nil || sub.BillingDate.Format(dateLayout) != "2026-09-01" {
		t.Fatalf("period billing date = %v", sub.BillingDate)
	}
	explicit := *mustDate(t, "2026-01-10")
	kept := Evaluate(EvalInput{
		ClientID: client, Today: *mustDate(t, "2026-03-16"),
		RuleSet: ruleSet(true), BillingDate: &explicit,
	})
	if kept.BillingDate == nil || kept.BillingDate.Format(dateLayout) != "2026-01-10" {
		t.Fatalf("explicit billing date = %v", kept.BillingDate)
	}
}

func TestDeriveStatus(t *testing.T) {
	missing := []MissingItem{{Key: "x"}}
	failed := []RuleCheck{{Type: "billing_date", Passed: false}}
	passed := []RuleCheck{{Type: "billing_date", Passed: true}}
	cases := []struct {
		current string
		missing []MissingItem
		checks  []RuleCheck
		want    string
	}{
		{"issued", missing, failed, "issued"},
		{"paid", missing, failed, "paid"},
		{"blocked", missing, passed, "blocked"},
		{"ready_for_review", nil, failed, "blocked"},
		{"blocked", nil, passed, "ready_for_review"},
		{"blocked", nil, nil, "ready_for_review"},
	}
	for _, tc := range cases {
		if got := DeriveStatus(tc.current, tc.missing, tc.checks); got != tc.want {
			t.Errorf("DeriveStatus(%q,%v,%v) = %q, want %q", tc.current, tc.missing, tc.checks, got, tc.want)
		}
	}
}

func TestFeeAmount_RoundingAndExplanation(t *testing.T) {
	ral := mustDec(t, "35000.00")
	amt, calc := FeeAmount(&ral, mustDec(t, "15.00"))
	if amt == nil || amt.StringFixed(2) != "5250.00" {
		t.Fatalf("amount = %v", amt)
	}
	if calc == nil || calc.Base == nil || *calc.Base != "35000.00" ||
		calc.Percentage == nil || *calc.Percentage != "15.00" ||
		calc.Text != "RAL 35000.00 × 15.00% = 5250.00" {
		t.Fatalf("calculation = %+v", calc)
	}
	// 100.10 × 15.00% = 15.015 -> rounds half up to 15.02.
	half := mustDec(t, "100.10")
	amt, calc = FeeAmount(&half, mustDec(t, "15.00"))
	if amt == nil || amt.StringFixed(2) != "15.02" {
		t.Fatalf("half-up amount = %v", amt)
	}
	if calc == nil || calc.Text != "RAL 100.10 × 15.00% = 15.02" {
		t.Fatalf("half-up calc = %+v", calc)
	}
	if amt, calc := FeeAmount(nil, mustDec(t, "15")); amt != nil || calc != nil {
		t.Fatalf("unknown RAL = %v %v", amt, calc)
	}
}

func TestValidateFillValueAndRAL(t *testing.T) {
	good := map[string]string{
		"text": "  CRM-9 ", "money": "35000.50", "percent": "15.5",
		"date": "2026-03-01", "email": "a@b.it", "int": "-4",
	}
	for kind, value := range good {
		v, err := ValidateFillValue(kind, value)
		if err != nil || v == "" {
			t.Errorf("%s %q: %v %q", kind, value, err, v)
		}
	}
	bad := []struct{ kind, value string }{
		{"text", "   "}, {"money", "-1"}, {"money", "10.001"}, {"money", "abc"},
		{"percent", "101"}, {"date", "2026-13-01"}, {"email", "nope"}, {"int", "1.5"},
		{"unknown", "x"},
	}
	for _, tc := range bad {
		if _, err := ValidateFillValue(tc.kind, tc.value); err == nil {
			t.Errorf("%s %q accepted", tc.kind, tc.value)
		}
	}
	for _, raw := range []string{"0", "-5", "10.001", "abc", ""} {
		if _, err := ParseRAL(raw); err == nil {
			t.Errorf("RAL %q accepted", raw)
		}
	}
	if d, err := ParseRAL(" 35000.00 "); err != nil || d.StringFixed(2) != "35000.00" {
		t.Fatalf("RAL valid = %v %v", d, err)
	}
}

func TestEvaluate_SettledInvoicesReportNothingMissing(t *testing.T) {
	for _, status := range []string{"issued", "paid"} {
		out := Evaluate(EvalInput{
			InvoiceID: uuid.New(), ClientID: uuid.New(), Status: status,
			Today: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		})
		if len(out.Missing) != 0 {
			t.Errorf("%s: missing items on a settled invoice: %+v", status, out.Missing)
		}
		if len(out.RuleChecks) == 0 || out.RuleChecks[0].Type != "client_configured" {
			t.Errorf("%s: rule checks must stay as information: %+v", status, out.RuleChecks)
		}
		if out.Status != status {
			t.Errorf("%s: status changed to %s", status, out.Status)
		}
	}
}
