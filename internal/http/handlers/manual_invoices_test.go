package handlers_test

import (
	"fmt"
	"testing"
)

func mkCandidateAM(t *testing.T, e env) (string, string) {
	t.Helper()
	cand := sqlInsertID(t, e, `INSERT INTO candidates (first_name, last_name)
		VALUES ('Ada','Lovelace') RETURNING id`)
	am := sqlInsertID(t, e, `INSERT INTO account_managers (name) VALUES ('Mario') RETURNING id`)
	return cand, am
}

func mkPlacementRow(t *testing.T, e env, client, cand, am, role string, ral any) string {
	t.Helper()
	var ralArg any
	if ral != nil {
		ralArg = ral
	}
	return sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,
			DATE '2020-01-01' + (abs(hashtext($5)) % 300),
			DATE '2020-01-06' + (abs(hashtext($5)) % 300),
			$4,15,$5) RETURNING id`,
		client, cand, am, ralArg, role)
}

func findCharge(inv map[string]any, field, id string) map[string]any {
	for _, raw := range inv["charges"].([]any) {
		c := raw.(map[string]any)
		if c[field] == id {
			return c
		}
	}
	return nil
}

func TestManualInvoices_CreateKindsValidationAndTemplate(t *testing.T) {
	e := setup(t)
	defaultTpl := mkDefaultTemplate(t, e)
	st, customTpl := e.do(t, "POST", "/invoice-templates",
		`{"name":"Custom","body_html":"<p>custom</p>","fields":[]}`)
	if st != 201 {
		t.Fatalf("custom template %d %v", st, customTpl)
	}
	customID := customTpl["id"].(string)

	_, c := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15"}`)
	client := c["id"].(string)
	if st, m := e.do(t, "PUT", "/clients/"+client+"/rules",
		fmt.Sprintf(`{"template_id":%q,"rules":[]}`, customID)); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	_, c2 := e.do(t, "POST", "/clients", `{"name":"Default Co","fee_percentage":"10"}`)
	client2 := c2["id"].(string)
	_, cNoSub := e.do(t, "POST", "/clients", `{"name":"No Sub","fee_percentage":"10"}`)
	clientNoSub := cNoSub["id"].(string)
	if st, m := e.do(t, "PUT", "/clients/"+clientNoSub+"/rules", `{"rules":[]}`); st != 200 {
		t.Fatalf("rules no sub %d %v", st, m)
	}

	cand, am := mkCandidateAM(t, e)
	pl1 := mkPlacementRow(t, e, client, cand, am, "Developer", 20000)
	pl2 := mkPlacementRow(t, e, client, cand, am, "Lead", nil)
	pl3 := mkPlacementRow(t, e, client, cand, am, "Analyst", 1000)
	plOther := mkPlacementRow(t, e, client2, cand, am, "Developer", 5000)
	_ = pl3

	subID := sqlInsertID(t, e, `INSERT INTO subscriptions
		(client_id, amount, renewal_day, started_at)
		VALUES ($1,500,5,'2020-01-01') RETURNING id`, client)
	// A cancelled subscription does not satisfy include_subscription.
	sqlExec(t, e, `INSERT INTO subscriptions
		(client_id, amount, renewal_day, started_at, status, cancelled_at)
		VALUES ($1,300,5,'2020-01-01','cancelled','2020-06-01')`, clientNoSub)

	// ---- 422s ----
	st, m := e.do(t, "POST", "/invoices", `{"client_id":"0198a000-0000-7000-8000-000000000000"}`)
	if st != 422 || errCode(m) != "invalid_reference" || firstFieldError(m) != "client_id" {
		t.Fatalf("unknown client %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices", `{}`); st != 422 || errCode(m) != "validation_failed" || firstFieldError(m) != "client_id" {
		t.Fatalf("missing client %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices",
		fmt.Sprintf(`{"client_id":%q,"billing_date":"2026-13-40"}`, client)); st != 422 || firstFieldError(m) != "billing_date" {
		t.Fatalf("bad date %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices",
		fmt.Sprintf(`{"client_id":%q,"placement_ids":[%q]}`, client, plOther)); st != 422 ||
		errCode(m) != "validation_failed" || firstFieldError(m) != "placement_ids" {
		t.Fatalf("foreign placement %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices",
		fmt.Sprintf(`{"client_id":%q,"placement_ids":["0198a000-0000-7000-8000-000000000000"]}`, client)); st != 422 ||
		errCode(m) != "validation_failed" || firstFieldError(m) != "placement_ids" {
		t.Fatalf("missing placement %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices",
		fmt.Sprintf(`{"client_id":%q,"include_subscription":true}`, clientNoSub)); st != 422 ||
		errCode(m) != "validation_failed" || firstFieldError(m) != "include_subscription" {
		t.Fatalf("no active subscription %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices",
		fmt.Sprintf(`{"client_id":%q,"bogus":1}`, client)); st != 400 {
		t.Fatalf("unknown field %d %v", st, m)
	}
	var total int
	if err := e.db.SQL.QueryRow(`SELECT count(*) FROM invoices`).Scan(&total); err != nil || total != 0 {
		t.Fatalf("invoices after rejected creates = %d (%v)", total, err)
	}

	// ---- manual (no lines) ----
	st, inv := e.do(t, "POST", "/invoices", fmt.Sprintf(`{"client_id":%q}`, client))
	if st != 201 {
		t.Fatalf("manual create %d %v", st, inv)
	}
	if inv["kind"] != "manual" || inv["status"] != "ready_for_review" ||
		inv["template_id"] != customID || inv["total"] != "0.00" ||
		inv["billing_date"] != nil || inv["period_start"] != nil ||
		inv["calculated_at"] == nil || len(inv["charges"].([]any)) != 0 {
		t.Fatalf("manual invoice %v", inv)
	}

	// ---- placement only ----
	st, inv = e.do(t, "POST", "/invoices",
		fmt.Sprintf(`{"client_id":%q,"placement_ids":[%q],"billing_date":"2026-03-05"}`, client, pl1))
	if st != 201 {
		t.Fatalf("placement create %d %v", st, inv)
	}
	if inv["kind"] != "placement" || inv["status"] != "ready_for_review" ||
		inv["total"] != "3000.00" || inv["billing_date"] != "2026-03-05" {
		t.Fatalf("placement invoice %v", inv)
	}
	ch := findCharge(inv, "placement_id", pl1)
	if ch == nil || ch["source"] != "placement" || ch["amount"] != "3000.00" ||
		ch["description"] != "Success fee · Ada Lovelace" {
		t.Fatalf("placement charge %v", ch)
	}
	calc := ch["calculation"].(map[string]any)
	if calc["base"] != "20000.00" || calc["percentage"] != "15.00" ||
		calc["text"] != "RAL 20000.00 × 15.00% = 3000.00" {
		t.Fatalf("calculation %v", calc)
	}

	// Already invoiced placement -> 422 placement_ids duplicate.
	if st, m := e.do(t, "POST", "/invoices",
		fmt.Sprintf(`{"client_id":%q,"placement_ids":[%q]}`, client, pl1)); st != 422 ||
		errCode(m) != "validation_failed" || firstFieldError(m) != "placement_ids" {
		t.Fatalf("already invoiced %d %v", st, m)
	}

	// ---- placement with NULL RAL: blocked, amount null, missing item ----
	st, inv = e.do(t, "POST", "/invoices", fmt.Sprintf(`{"client_id":%q,"placement_ids":[%q]}`, client, pl2))
	if st != 201 || inv["status"] != "blocked" || inv["total"] != "0.00" || inv["kind"] != "placement" {
		t.Fatalf("null RAL invoice %d %v", st, inv)
	}
	ch = findCharge(inv, "placement_id", pl2)
	if ch == nil || ch["amount"] != nil || ch["calculation"] != nil {
		t.Fatalf("null RAL charge %v", ch)
	}
	missing := inv["missing"].([]any)
	if len(missing) != 1 || missing[0].(map[string]any)["key"] != "placement:"+pl2+":ral" {
		t.Fatalf("missing %v", inv["missing"])
	}

	// ---- subscription only ----
	st, inv = e.do(t, "POST", "/invoices",
		fmt.Sprintf(`{"client_id":%q,"include_subscription":true}`, client))
	if st != 201 || inv["kind"] != "subscription" || inv["total"] != "500.00" ||
		inv["status"] != "ready_for_review" {
		t.Fatalf("subscription invoice %d %v", st, inv)
	}
	ch = findCharge(inv, "subscription_id", subID)
	if ch == nil || ch["source"] != "subscription" || ch["amount"] != "500.00" ||
		ch["description"] != "Monthly subscription" || ch["placement_id"] != nil {
		t.Fatalf("subscription charge %v", ch)
	}

	// ---- both ----
	st, inv = e.do(t, "POST", "/invoices",
		fmt.Sprintf(`{"client_id":%q,"placement_ids":[%q],"include_subscription":true}`, client, pl3))
	if st != 201 || inv["kind"] != "both" || inv["total"] != "650.00" ||
		len(inv["charges"].([]any)) != 2 {
		t.Fatalf("both invoice %d %v", st, inv)
	}

	// ---- default template fallback, unconfigured rules -> client_setup missing ----
	st, inv = e.do(t, "POST", "/invoices", fmt.Sprintf(`{"client_id":%q,"placement_ids":[%q]}`, client2, plOther))
	if st != 201 || inv["template_id"] != defaultTpl || inv["status"] != "blocked" {
		t.Fatalf("default template invoice %d %v", st, inv)
	}
	missing = inv["missing"].([]any)
	if len(missing) != 1 {
		t.Fatalf("missing for unconfigured client %v", missing)
	}
	item := missing[0].(map[string]any)
	if item["key"] != "client:"+client2+":rules" || item["kind"] != "client_setup" {
		t.Fatalf("client setup missing %v", item)
	}
}

func TestManualInvoices_MissingTemplate(t *testing.T) {
	e := setup(t)
	_, c := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15"}`)
	st, m := e.do(t, "POST", "/invoices", fmt.Sprintf(`{"client_id":%q}`, c["id"].(string)))
	if st != 422 || errCode(m) != "validation_failed" || firstFieldError(m) != "template_id" {
		t.Fatalf("no template %d %v", st, m)
	}
}

func TestManualInvoices_AddAndRemovePlacements(t *testing.T) {
	e := setup(t)
	mkDefaultTemplate(t, e)
	_, c := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15"}`)
	client := c["id"].(string)
	if st, m := e.do(t, "PUT", "/clients/"+client+"/rules", `{"rules":[]}`); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	_, c2 := e.do(t, "POST", "/clients", `{"name":"Other","fee_percentage":"10"}`)
	client2 := c2["id"].(string)
	cand, am := mkCandidateAM(t, e)
	p1 := mkPlacementRow(t, e, client, cand, am, "Developer", 20000)
	p2 := mkPlacementRow(t, e, client, cand, am, "Lead", nil)
	p3 := mkPlacementRow(t, e, client, cand, am, "Analyst", 1000)
	pOther := mkPlacementRow(t, e, client2, cand, am, "Developer", 5000)
	subID := sqlInsertID(t, e, `INSERT INTO subscriptions
		(client_id, amount, renewal_day, started_at)
		VALUES ($1,500,5,'2020-01-01') RETURNING id`, client)

	st, inv := e.do(t, "POST", "/invoices", fmt.Sprintf(`{"client_id":%q,"include_subscription":true}`, client))
	if st != 201 || inv["kind"] != "subscription" {
		t.Fatalf("create %d %v", st, inv)
	}
	invID := inv["id"].(string)

	// Add p1 -> kind both, total 500 + 3000.
	st, inv = e.do(t, "POST", "/invoices/"+invID+"/placements",
		fmt.Sprintf(`{"placement_ids":[%q]}`, p1))
	if st != 200 || inv["kind"] != "both" || inv["total"] != "3500.00" ||
		inv["status"] != "ready_for_review" || len(inv["charges"].([]any)) != 2 {
		t.Fatalf("add p1 %d %v", st, inv)
	}
	ch := findCharge(inv, "placement_id", p1)
	if ch == nil || ch["amount"] != "3000.00" || ch["source"] != "placement" {
		t.Fatalf("p1 charge %v", ch)
	}

	// Add p2 (NULL RAL) -> blocked with the RAL missing item.
	st, inv = e.do(t, "POST", "/invoices/"+invID+"/placements",
		fmt.Sprintf(`{"placement_ids":[%q]}`, p2))
	if st != 200 || inv["status"] != "blocked" || inv["total"] != "3500.00" ||
		len(inv["charges"].([]any)) != 3 {
		t.Fatalf("add p2 %d %v", st, inv)
	}
	if missing := inv["missing"].([]any); len(missing) != 1 ||
		missing[0].(map[string]any)["key"] != "placement:"+p2+":ral" {
		t.Fatalf("missing after p2 %v", inv["missing"])
	}

	// 422s on add: duplicate, foreign, unknown, empty; unknown invoice is 404.
	for _, tc := range []struct {
		path string
		body string
		want int
	}{
		{"/invoices/" + invID + "/placements", fmt.Sprintf(`{"placement_ids":[%q]}`, p1), 422},
		{"/invoices/" + invID + "/placements", fmt.Sprintf(`{"placement_ids":[%q]}`, pOther), 422},
		{"/invoices/" + invID + "/placements", `{"placement_ids":["0198a000-0000-7000-8000-000000000000"]}`, 422},
		{"/invoices/" + invID + "/placements", `{"placement_ids":[]}`, 422},
		{"/invoices/" + invID + "/placements", `{}`, 422},
		{"/invoices/0198a000-0000-7000-8000-000000000000/placements", fmt.Sprintf(`{"placement_ids":[%q]}`, p3), 404},
	} {
		st, m := e.do(t, "POST", tc.path, tc.body)
		if st != tc.want {
			t.Errorf("add %s %s: %d %v, want %d", tc.body, tc.path, st, m, tc.want)
		}
		if tc.want == 422 && (errCode(m) != "validation_failed" || firstFieldError(m) != "placement_ids") {
			t.Errorf("add %s: %d %v", tc.body, st, m)
		}
	}
	// The failed adds changed nothing.
	st, inv = e.do(t, "GET", "/invoices/"+invID, "")
	if st != 200 || len(inv["charges"].([]any)) != 3 {
		t.Fatalf("invoice after rejected adds %d %v", st, inv)
	}

	// Remove p2 -> back to ready, then remove p1 -> subscription only.
	st, inv = e.do(t, "DELETE", "/invoices/"+invID+"/placements/"+p2, "")
	if st != 200 || inv["status"] != "ready_for_review" || len(inv["charges"].([]any)) != 2 ||
		inv["kind"] != "both" || inv["total"] != "3500.00" {
		t.Fatalf("remove p2 %d %v", st, inv)
	}
	st, inv = e.do(t, "DELETE", "/invoices/"+invID+"/placements/"+p1, "")
	if st != 200 || inv["kind"] != "subscription" || inv["total"] != "500.00" ||
		len(inv["charges"].([]any)) != 1 || inv["status"] != "ready_for_review" {
		t.Fatalf("remove p1 %d %v", st, inv)
	}
	if ch := findCharge(inv, "subscription_id", subID); ch == nil {
		t.Fatalf("subscription charge disappeared: %v", inv)
	}
	// Removing p1 again or an unknown invoice -> 404 not_found.
	if st, m := e.do(t, "DELETE", "/invoices/"+invID+"/placements/"+p1, ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("remove again %d %v", st, m)
	}
	if st, m := e.do(t, "DELETE", "/invoices/0198a000-0000-7000-8000-000000000000/placements/"+p1, ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("remove unknown invoice %d %v", st, m)
	}

	// Removing the last placement from a placement-only invoice makes it manual.
	st, inv2 := e.do(t, "POST", "/invoices", fmt.Sprintf(`{"client_id":%q,"placement_ids":[%q]}`, client, p3))
	if st != 201 || inv2["kind"] != "placement" {
		t.Fatalf("placement only %d %v", st, inv2)
	}
	st, inv2 = e.do(t, "DELETE", "/invoices/"+inv2["id"].(string)+"/placements/"+p3, "")
	if st != 200 || inv2["kind"] != "manual" || inv2["total"] != "0.00" ||
		len(inv2["charges"].([]any)) != 0 {
		t.Fatalf("remove last placement %d %v", st, inv2)
	}

	// Issued/paid invoices reject add and remove with 409 wrong_state.
	for _, status := range []string{"issued", "paid"} {
		issued := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status)
			VALUES ($1,'manual',$2::invoice_status) RETURNING id`, client, status)
		if st, m := e.do(t, "POST", "/invoices/"+issued+"/placements",
			fmt.Sprintf(`{"placement_ids":[%q]}`, p3)); st != 409 || errCode(m) != "wrong_state" {
			t.Fatalf("add on %s: %d %v", status, st, m)
		}
		if st, m := e.do(t, "DELETE", "/invoices/"+issued+"/placements/"+p3, ""); st != 409 || errCode(m) != "wrong_state" {
			t.Fatalf("remove on %s: %d %v", status, st, m)
		}
	}
	// p3 is still unbilled (only the issued add was rejected; p3 was removed
	// from inv2).
	var billed int
	if err := e.db.SQL.QueryRow(`SELECT count(*) FROM invoice_charges WHERE placement_id = $1`, p3).Scan(&billed); err != nil || billed != 0 {
		t.Fatalf("p3 charges after rejected add = %d (%v)", billed, err)
	}
}
