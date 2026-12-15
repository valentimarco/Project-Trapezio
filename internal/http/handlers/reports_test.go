package handlers_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

// ------------------------------------------------ report seed SQL helpers

func reportClient(t *testing.T, e env, name string) string {
	t.Helper()
	id := uuid.NewString()
	sqlExec(t, e, `INSERT INTO clients (id, name, fee_percentage) VALUES ($1, $2, 10)`, id, name)
	return id
}

func reportAM(t *testing.T, e env, name string) string {
	t.Helper()
	id := uuid.NewString()
	sqlExec(t, e, `INSERT INTO account_managers (id, name) VALUES ($1, $2)`, id, name)
	return id
}

func reportPlacement(t *testing.T, e env, clientID, amID string) string {
	t.Helper()
	id, candID := uuid.NewString(), uuid.NewString()
	sqlExec(t, e, `INSERT INTO candidates (id, first_name, last_name) VALUES ($1, 'Test', 'Candidate')`, candID)
	sqlExec(t, e, `INSERT INTO placements
		(id, client_id, candidate_id, account_manager_id, signed_at, fee_percentage)
		VALUES ($1, $2, $3, $4, '2026-01-01', 10)`, id, clientID, candID, amID)
	return id
}

func reportSubscription(t *testing.T, e env, clientID, amount string, renewalDay int, status, startedAt string) string {
	t.Helper()
	id := uuid.NewString()
	sqlExec(t, e, `INSERT INTO subscriptions
		(id, client_id, amount, renewal_day, status, started_at)
		VALUES ($1, $2, $3::numeric, $4, $5::subscription_status, $6::date)`,
		id, clientID, amount, renewalDay, status, startedAt)
	return id
}

func reportInvoice(t *testing.T, e env, clientID, status string, periodStart any, missing string) string {
	t.Helper()
	id := uuid.NewString()
	if missing == "" {
		missing = "[]"
	}
	sqlExec(t, e, `INSERT INTO invoices
		(id, client_id, kind, status, period_start, period_end, missing)
		VALUES ($1, $2, 'manual', $3::invoice_status, $4::date, $4::date, $5::jsonb)`,
		id, clientID, status, periodStart, missing)
	return id
}

func reportCharge(t *testing.T, e env, invoiceID string, placementID, subscriptionID any, source, amount string) {
	t.Helper()
	sqlExec(t, e, `INSERT INTO invoice_charges
		(id, invoice_id, placement_id, subscription_id, source, description, amount)
		VALUES ($1, $2, $3::uuid, $4::uuid, $5, 'Charge', $6::numeric)`,
		uuid.NewString(), invoiceID, placementID, subscriptionID, source, amount)
}

func reportNames(m map[string]any, field string) []string {
	items, _ := m["items"].([]any)
	out := make([]string, 0, len(items))
	for _, raw := range items {
		out = append(out, raw.(map[string]any)[field].(string))
	}
	return out
}

func reportItem(t *testing.T, m map[string]any, index int) map[string]any {
	t.Helper()
	items, ok := m["items"].([]any)
	if !ok || len(items) <= index {
		t.Fatalf("item %d missing in %v", index, m)
	}
	return items[index].(map[string]any)
}

func reportTotal(t *testing.T, m map[string]any) int {
	t.Helper()
	total, ok := m["total"].(float64)
	if !ok {
		t.Fatalf("total missing in %v", m)
	}
	return int(total)
}

// --------------------------------------------------------- subscriptions due

func TestReports_SubscriptionsDueEmptyAndValidation(t *testing.T) {
	e := setup(t)

	st, m := e.do(t, "GET", "/reports/subscriptions-due?period_start=2026-03-01", "")
	if st != 200 || reportTotal(t, m) != 0 {
		t.Fatalf("empty %d %v", st, m)
	}
	if items, ok := m["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("empty items = %#v", m["items"])
	}

	for _, bad := range []string{"not-a-date", "2026-02-30", "2026-13-01"} {
		st, m := e.do(t, "GET", "/reports/subscriptions-due?period_start="+bad, "")
		if st != 422 || errCode(m) != "validation_failed" || firstFieldError(m) != "period_start" {
			t.Errorf("bad period %q: %d %v", bad, st, m)
		}
	}

	// Default period is the first day of the current month.
	client := reportClient(t, e, "Default Client")
	sub := reportSubscription(t, e, client, "123.45", 4, "active", "2020-01-01")
	st, m = e.do(t, "GET", "/reports/subscriptions-due", "")
	wantPeriod := time.Now().UTC().Format("2006-01") + "-01"
	if st != 200 || reportTotal(t, m) != 1 {
		t.Fatalf("default %d %v", st, m)
	}
	item := reportItem(t, m, 0)
	if item["subscription_id"] != sub || item["period_start"] != wantPeriod {
		t.Fatalf("default item = %v, want period %s", item, wantPeriod)
	}
}

func TestReports_SubscriptionsDueFiltersAndPaging(t *testing.T) {
	e := setup(t)

	alpha := reportClient(t, e, "Alpha SPA")
	delta := reportClient(t, e, "Delta")
	febOnly := reportClient(t, e, "FebOnly")
	future := reportClient(t, e, "Future")
	zeta := reportClient(t, e, "Zeta")
	cancelled := reportClient(t, e, "Cancelled")

	subAlpha := reportSubscription(t, e, alpha, "1000.5", 10, "active", "2026-01-10")
	_ = reportSubscription(t, e, delta, "300", 5, "active", "2026-03-20")
	subFeb := reportSubscription(t, e, febOnly, "400", 7, "active", "2025-06-01")
	_ = reportSubscription(t, e, future, "500", 8, "active", "2026-04-01")
	subZeta := reportSubscription(t, e, zeta, "600", 9, "active", "2025-01-01")
	_ = reportSubscription(t, e, cancelled, "700", 11, "cancelled", "2025-01-01")

	// A charge on an invoice with no period does not exclude the subscription.
	invNil := reportInvoice(t, e, alpha, "issued", nil, "")
	reportCharge(t, e, invNil, nil, subAlpha, "subscription", "1000.50")
	// February charge only excludes FebOnly from February.
	invFeb := reportInvoice(t, e, febOnly, "issued", "2026-02-01", "")
	reportCharge(t, e, invFeb, nil, subFeb, "subscription", "400")
	// March charge excludes Zeta only from March.
	invZeta := reportInvoice(t, e, zeta, "blocked", "2026-03-01", "")
	reportCharge(t, e, invZeta, nil, subZeta, "subscription", "600")

	// March: Alpha, Delta and FebOnly are due; Zeta is charged, Future has not
	// started yet in the month and the cancelled one is ignored.
	st, m := e.do(t, "GET", "/reports/subscriptions-due?period_start=2026-03-01", "")
	if st != 200 || reportTotal(t, m) != 3 {
		t.Fatalf("march %d %v", st, m)
	}
	if got := fmt.Sprint(reportNames(m, "client_name")); got != "[Alpha SPA Delta FebOnly]" {
		t.Fatalf("march order = %s", got)
	}
	item := reportItem(t, m, 0)
	want := map[string]any{
		"subscription_id": subAlpha,
		"client_id":       alpha,
		"client_name":     "Alpha SPA",
		"amount":          "1000.50",
		"renewal_day":     float64(10),
		"period_start":    "2026-03-01",
	}
	for k, v := range want {
		if item[k] != v {
			t.Errorf("alpha %s = %#v, want %#v", k, item[k], v)
		}
	}

	// February: only subscriptions started by the end of February with no
	// February charge: Alpha and Zeta (FebOnly is charged, Delta starts later).
	st, m = e.do(t, "GET", "/reports/subscriptions-due?period_start=2026-02-01", "")
	if st != 200 || reportTotal(t, m) != 2 {
		t.Fatalf("february %d %v", st, m)
	}
	if got := fmt.Sprint(reportNames(m, "client_name")); got != "[Alpha SPA Zeta]" {
		t.Fatalf("february order = %s", got)
	}

	// April: Future has started and Zeta's March charge does not cover April.
	st, m = e.do(t, "GET", "/reports/subscriptions-due?period_start=2026-04-01", "")
	if st != 200 || reportTotal(t, m) != 5 {
		t.Fatalf("april %d %v", st, m)
	}
	if got := fmt.Sprint(reportNames(m, "client_name")); got != "[Alpha SPA Delta FebOnly Future Zeta]" {
		t.Fatalf("april order = %s", got)
	}

	// Paging keeps total and returns the requested slice in the same order.
	st, m = e.do(t, "GET", "/reports/subscriptions-due?period_start=2026-04-01&limit=2&offset=1", "")
	if st != 200 || reportTotal(t, m) != 5 {
		t.Fatalf("paged %d %v", st, m)
	}
	if got := fmt.Sprint(reportNames(m, "client_name")); got != "[Delta FebOnly]" {
		t.Fatalf("paged names = %s", got)
	}
	st, m = e.do(t, "GET", "/reports/subscriptions-due?period_start=2026-04-01&limit=2&offset=4", "")
	if st != 200 || reportTotal(t, m) != 5 || fmt.Sprint(reportNames(m, "client_name")) != "[Zeta]" {
		t.Fatalf("tail page %d %v", st, m)
	}
}

// ----------------------------------------------------------------- chase list

func TestReports_ChaseListEmpty(t *testing.T) {
	e := setup(t)
	st, m := e.do(t, "GET", "/reports/chase-list", "")
	if st != 200 || reportTotal(t, m) != 0 {
		t.Fatalf("empty %d %v", st, m)
	}
	if items, ok := m["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("empty items = %#v", m["items"])
	}
}

func TestReports_ChaseListGroupingNullManagerAndPaging(t *testing.T) {
	e := setup(t)

	acme := reportClient(t, e, "Acme")
	beta := reportClient(t, e, "Beta")
	gamma := reportClient(t, e, "Gamma")
	mario := reportAM(t, e, "Mario")
	beatrice := reportAM(t, e, "Beatrice")

	p1 := reportPlacement(t, e, acme, mario)
	p2 := reportPlacement(t, e, acme, beatrice)
	p3 := reportPlacement(t, e, beta, mario)
	p4 := reportPlacement(t, e, acme, mario)
	p5 := reportPlacement(t, e, acme, mario)
	gammaSub := reportSubscription(t, e, gamma, "100", 1, "active", "2025-01-01")

	twoLabels := `[
		{"key":"invoice:po_number","kind":"invoice_field","label":"PO number","input":"text","source":null,"rule_id":null,"current_value":null},
		{"key":"client:external_id","kind":"client_field","label":"External ID","input":"text","source":null,"rule_id":null,"current_value":null}
	]`
	poLabel := `[{"key":"invoice:po_number","kind":"invoice_field","label":"PO number","input":"text","source":null,"rule_id":null,"current_value":null}]`
	extLabel := `[{"key":"client:external_id","kind":"client_field","label":"External ID","input":"text","source":null,"rule_id":null,"current_value":null}]`

	// One blocked invoice billing placements of two account managers, with two
	// placements of Mario: it produces one row per manager, not per charge.
	iTwoAM := reportInvoice(t, e, acme, "blocked", "2026-01-01", twoLabels)
	reportCharge(t, e, iTwoAM, p1, nil, "placement", "100")
	reportCharge(t, e, iTwoAM, p2, nil, "placement", "200")
	reportCharge(t, e, iTwoAM, p4, nil, "placement", "50")

	// A blocked invoice with a placement charge plus a manual charge must not
	// grow a "No account manager" row for the manual charge.
	iBeta := reportInvoice(t, e, beta, "blocked", "2026-01-01", poLabel)
	reportCharge(t, e, iBeta, p3, nil, "placement", "300")
	reportCharge(t, e, iBeta, nil, nil, "manual", "20")

	// Blocked invoice with only a subscription charge -> null manager.
	iNoManager := reportInvoice(t, e, gamma, "blocked", "2026-01-01", extLabel)
	reportCharge(t, e, iNoManager, nil, gammaSub, "subscription", "100")

	// Blocked invoice with no charges -> null manager once, empty missing list.
	iNoCharges := reportInvoice(t, e, acme, "blocked", "2026-01-01", "[]")

	// Non-blocked invoices are excluded.
	iReady := reportInvoice(t, e, acme, "ready_for_review", "2026-01-01", poLabel)
	reportCharge(t, e, iReady, p5, nil, "placement", "400")

	st, m := e.do(t, "GET", "/reports/chase-list", "")
	if st != 200 || reportTotal(t, m) != 5 {
		t.Fatalf("chase %d %v", st, m)
	}
	type wantRow struct {
		managerID   any
		managerName string
		invoiceID   string
		clientID    string
		clientName  string
		missing     string
	}
	want := []wantRow{
		{beatrice, "Beatrice", iTwoAM, acme, "Acme", "[PO number External ID]"},
		{mario, "Mario", iTwoAM, acme, "Acme", "[PO number External ID]"},
		{mario, "Mario", iBeta, beta, "Beta", "[PO number]"},
		{nil, "No account manager", iNoCharges, acme, "Acme", "[]"},
		{nil, "No account manager", iNoManager, gamma, "Gamma", "[External ID]"},
	}
	for i, w := range want {
		item := reportItem(t, m, i)
		if item["account_manager_id"] != w.managerID ||
			item["account_manager_name"] != w.managerName ||
			item["invoice_id"] != w.invoiceID ||
			item["client_id"] != w.clientID ||
			item["client_name"] != w.clientName {
			t.Errorf("row %d = %v, want %+v", i, item, w)
		}
		missing, ok := item["missing"].([]any)
		if !ok {
			t.Errorf("row %d missing is not an array: %#v", i, item["missing"])
			continue
		}
		labels := make([]string, 0, len(missing))
		for _, label := range missing {
			labels = append(labels, label.(string))
		}
		if got := fmt.Sprint(labels); got != w.missing {
			t.Errorf("row %d missing labels = %s, want %s", i, got, w.missing)
		}
	}
	if _, ok := reportItem(t, m, 3)["account_manager_id"]; !ok {
		t.Fatalf("null manager row has no account_manager_id key: %v", reportItem(t, m, 3))
	}

	// Paging keeps total counting grouped rows.
	st, m = e.do(t, "GET", "/reports/chase-list?limit=2&offset=1", "")
	if st != 200 || reportTotal(t, m) != 5 {
		t.Fatalf("paged %d %v", st, m)
	}
	if got := fmt.Sprint(reportNames(m, "client_name")); got != "[Acme Beta]" {
		t.Fatalf("paged clients = %s", got)
	}
	if got := fmt.Sprint(reportNames(m, "account_manager_name")); got != "[Mario Mario]" {
		t.Fatalf("paged managers = %s", got)
	}
	st, m = e.do(t, "GET", "/reports/chase-list?limit=2&offset=4", "")
	if st != 200 || reportTotal(t, m) != 5 || fmt.Sprint(reportNames(m, "invoice_id")) != fmt.Sprint([]string{iNoManager}) {
		t.Fatalf("tail page %d %v", st, m)
	}
}
