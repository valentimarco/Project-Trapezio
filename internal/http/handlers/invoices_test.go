package handlers_test

import (
	"fmt"
	"net/http"
	"testing"
)

func sqlInsertID(t *testing.T, e env, q string, args ...any) string {
	t.Helper()
	var id string
	if err := e.db.SQL.QueryRow(q, args...).Scan(&id); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return id
}

func sqlExec(t *testing.T, e env, q string, args ...any) {
	t.Helper()
	if _, err := e.db.SQL.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func listIDs(m map[string]any) []string {
	items, _ := m["items"].([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.(map[string]any)["id"].(string))
	}
	return out
}

func firstFieldError(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	details, _ := e["details"].([]any)
	if len(details) == 0 {
		return ""
	}
	d, _ := details[0].(map[string]any)
	s, _ := d["field"].(string)
	return s
}

func TestInvoices_ListFiltersAndOrdering(t *testing.T) {
	e := setup(t)
	_, acme := e.do(t, "POST", "/clients", `{"name":"Acme S.p.A.","fee_percentage":"15"}`)
	_, beta := e.do(t, "POST", "/clients", `{"name":"Beta Srl","fee_percentage":"10"}`)
	acmeID, betaID := acme["id"].(string), beta["id"].(string)

	insert := func(client, status string, billingDate, dueDate any, missing, delivery string, number any, createdAt string) string {
		return sqlInsertID(t, e, `INSERT INTO invoices
			(client_id, kind, status, billing_date, due_date, missing, delivery_status, number, created_at, updated_at)
			VALUES ($1,'manual',$2::invoice_status,$3::date,$4::date,$5::jsonb,$6,$7,$8::timestamptz,$8::timestamptz)
			RETURNING id`,
			client, status, billingDate, dueDate, missing, delivery, number, createdAt)
	}
	missingJSON := `[{"key":"invoice:po_number","kind":"invoice_field","label":"PO number","input":"text","source":null,"rule_id":null,"current_value":null}]`
	openNullDate := insert(acmeID, "blocked", nil, nil, "[]", "not_sent", nil, "2026-01-05T00:00:00Z")
	openOldDate := insert(betaID, "ready_for_review", "2026-03-01", nil, "[]", "not_sent", "2026/0002", "2026-01-01T00:00:00Z")
	openWithMissing := insert(acmeID, "blocked", "2026-02-01", nil, missingJSON, "not_sent", "2026/0003", "2026-01-03T00:00:00Z")
	issuedOverdue := insert(acmeID, "issued", "2026-01-01", "2025-01-01", "[]", "failed", "INV-OLD", "2026-03-10T00:00:00Z")
	issuedCurrent := insert(betaID, "issued", "2026-01-02", "2999-01-01", "[]", "sent", "INV-NEW", "2026-03-01T00:00:00Z")
	paidOld := insert(acmeID, "paid", "2026-01-01", "2025-01-01", "[]", "queued", "PAID-1", "2026-03-15T00:00:00Z")

	st, all := e.do(t, "GET", "/invoices", "")
	if st != 200 || all["total"].(float64) != 6 {
		t.Fatalf("all %d %v", st, all)
	}
	wantOrder := []string{openWithMissing, openOldDate, openNullDate, paidOld, issuedOverdue, issuedCurrent}
	gotOrder := listIDs(all)
	if fmt.Sprint(gotOrder) != fmt.Sprint(wantOrder) {
		t.Fatalf("order = %v, want %v", gotOrder, wantOrder)
	}
	firstItem := all["items"].([]any)[0].(map[string]any)
	if _, hasCharges := firstItem["charges"]; hasCharges {
		t.Fatalf("list item has charges: %v", firstItem)
	}
	for _, key := range []string{
		"id", "client_id", "client_name", "number", "kind", "status", "billing_date",
		"due_date", "period_start", "period_end", "po_number", "template_id", "fields",
		"missing", "rule_checks", "delivery", "issued_at", "paid_at", "overdue", "notes",
		"audit_reason", "import_job_id", "billing_run_id", "total", "calculated_at",
		"created_at", "updated_at",
	} {
		if _, ok := firstItem[key]; !ok {
			t.Errorf("list item missing key %s: %v", key, firstItem)
		}
	}
	if firstItem["client_name"] != "Acme S.p.A." || firstItem["total"] != "0.00" {
		t.Fatalf("list item values %v", firstItem)
	}
	if _, ok := firstItem["delivery"].(map[string]any); !ok {
		t.Fatalf("delivery = %#v", firstItem["delivery"])
	}
	if checks, ok := firstItem["rule_checks"].([]any); !ok || len(checks) != 1 {
		t.Fatalf("rule_checks = %#v", firstItem["rule_checks"])
	}

	checkList := func(query string, wantTotal int, wantIDs ...string) map[string]any {
		t.Helper()
		st, m := e.do(t, "GET", "/invoices"+query, "")
		if st != 200 || int(m["total"].(float64)) != wantTotal {
			t.Fatalf("%s: %d %v", query, st, m)
		}
		if len(wantIDs) > 0 && fmt.Sprint(listIDs(m)) != fmt.Sprint(wantIDs) {
			t.Fatalf("%s: ids %v want %v", query, listIDs(m), wantIDs)
		}
		return m
	}
	checkList("?status=blocked", 2, openWithMissing, openNullDate)
	checkList("?status=ready_for_review", 1, openOldDate)
	checkList("?status=issued", 2, issuedOverdue, issuedCurrent)
	checkList("?status=paid", 1, paidOld)
	checkList("?overdue=true", 1, issuedOverdue)
	checkList("?overdue=false", 5)
	checkList("?has_missing=true", 1, openWithMissing)
	checkList("?has_missing=false", 5)
	checkList("?delivery_status=failed", 1, issuedOverdue)
	checkList("?delivery_status=sent", 1, issuedCurrent)
	checkList("?delivery_status=queued", 1, paidOld)
	checkList("?delivery_status=not_sent", 3, openWithMissing, openOldDate, openNullDate)
	checkList("?client_id="+acmeID, 4, openWithMissing, openNullDate, paidOld, issuedOverdue)
	checkList("?q=acme", 4)
	checkList("?q=0002", 1, openOldDate)
	checkList("?q=inv-", 2, issuedOverdue, issuedCurrent)
	checkList("?status=blocked&has_missing=true", 1, openWithMissing)
	checkList("?status=blocked&client_id="+betaID, 0)
	checkList("?limit=2&offset=1", 6, openOldDate, openNullDate)
	// Total respects the filters, and filters do not affect the unfiltered list.
	checkList("?status=blocked&q=acme&has_missing=false", 1, openNullDate)

	for _, q := range []string{"?overdue=maybe", "?has_missing=maybe", "?status=bogus", "?delivery_status=bogus", "?client_id=nope"} {
		if st, m := e.do(t, "GET", "/invoices"+q, ""); st != 400 {
			t.Errorf("%s: %d %v", q, st, m)
		}
	}
}

func TestInvoices_GetShapeChargesAndRuleChecks(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "15")
	if st, m := e.do(t, "PUT", "/clients/"+r.client, `{"name":"Beta Srl","fee_percentage":"15"}`); st != 200 {
		t.Fatalf("rename client %d %v", st, m)
	}
	st, tpl := e.do(t, "POST", "/invoice-templates",
		`{"name":"Standard","body_html":"<p>x</p>","fields":[]}`)
	if st != 201 {
		t.Fatalf("template %d %v", st, tpl)
	}
	rulesBody := `{"template_id":null,"rules":[
		{"type":"billing_date","anchor":"start_date","offset_days":15},
		{"type":"require_external_id","key":"crm_id","label":"CRM id"},
		{"type":"payment_terms","days":30},
		{"type":"courtesy_copies","emails":["amministrazione@beta.example","direzione@beta.example"]},
		{"type":"require_po"}
	]}`
	if st, m := e.do(t, "PUT", "/clients/"+r.client+"/rules", rulesBody); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	placementID := sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2026-02-20','2026-03-01',NULL,15,'Developer') RETURNING id`,
		r.client, r.candidate, r.am)
	sqlExec(t, e, `INSERT INTO billing_runs (id, trigger, status)
		VALUES ('0198a000-0000-7000-8000-000000000099','import_commit','completed')`)
	invID := sqlInsertID(t, e, `INSERT INTO invoices
		(client_id, kind, status, number, po_number, billing_date, due_date, fields, missing,
		 notes, audit_reason, delivery_status, delivery_to, delivery_cc,
		 delivery_attempted_at, calculated_at, template_id, billing_run_id)
		VALUES ($1,'placement','blocked','2026/0042','PO-1','2026-03-16','2026-04-15',
			'{"crm_id":"CRM-20931"}'::jsonb,'[]'::jsonb,'a note','filled by hand',
			'queued','fatture@agency.example',ARRAY['a@b.it','c@d.it'],
			'2026-12-01T10:00:00Z','2026-12-01T07:00:03Z',$2,$3)
		RETURNING id`,
		r.client, tpl["id"], "0198a000-0000-7000-8000-000000000099")
	chargePlacement := sqlInsertID(t, e, `INSERT INTO invoice_charges
		(invoice_id, placement_id, source, description, amount)
		VALUES ($1,$2,'placement','Placement fee · Anna Bianchi',NULL) RETURNING id`, invID, placementID)
	chargeManual := sqlInsertID(t, e, `INSERT INTO invoice_charges
		(invoice_id, source, description, amount, overridden, audit_reason)
		VALUES ($1,'manual','Additional line',100.25,true,'extra work') RETURNING id`, invID)

	st, inv := e.do(t, "GET", "/invoices/"+invID, "")
	if st != 200 {
		t.Fatalf("get %d %v", st, inv)
	}
	for _, key := range []string{
		"id", "client_id", "client_name", "number", "kind", "status", "billing_date",
		"due_date", "period_start", "period_end", "po_number", "template_id", "fields",
		"missing", "rule_checks", "delivery", "issued_at", "paid_at", "overdue", "notes",
		"audit_reason", "import_job_id", "billing_run_id", "total", "calculated_at",
		"created_at", "updated_at", "charges",
	} {
		if _, ok := inv[key]; !ok {
			t.Errorf("invoice missing key %s", key)
		}
	}
	if inv["client_name"] != "Beta Srl" || inv["number"] != "2026/0042" ||
		inv["status"] != "blocked" || inv["billing_date"] != "2026-03-16" ||
		inv["due_date"] != "2026-04-15" || inv["period_start"] != nil ||
		inv["overdue"] != false || inv["total"] != "100.25" ||
		inv["template_id"] != tpl["id"] || inv["paid_at"] != nil ||
		inv["billing_run_id"] != "0198a000-0000-7000-8000-000000000099" {
		t.Fatalf("invoice values %v", inv)
	}
	fields := inv["fields"].(map[string]any)
	if fields["crm_id"] != "CRM-20931" {
		t.Fatalf("fields = %v", fields)
	}
	delivery := inv["delivery"].(map[string]any)
	if delivery["status"] != "queued" || delivery["to"] != "fatture@agency.example" ||
		delivery["attempted_at"] == nil || delivery["sent_at"] != nil || delivery["error"] != nil {
		t.Fatalf("delivery = %v", delivery)
	}
	cc := delivery["cc"].([]any)
	if len(cc) != 2 || cc[0] != "a@b.it" || cc[1] != "c@d.it" {
		t.Fatalf("delivery cc = %v", cc)
	}
	missing := inv["missing"].([]any)
	if len(missing) != 1 {
		t.Fatalf("missing = %v", missing)
	}
	item := missing[0].(map[string]any)
	if item["key"] != "placement:"+placementID+":ral" || item["kind"] != "owned_field" ||
		item["label"] != "RAL · Ada Lovelace" || item["input"] != "money" ||
		item["source"] == nil || item["rule_id"] != nil || item["current_value"] != nil {
		t.Fatalf("missing item = %v", item)
	}
	checks := inv["rule_checks"].([]any)
	if len(checks) != 6 {
		t.Fatalf("rule_checks = %v", checks)
	}
	wantTypes := []string{"client_configured", "billing_date", "require_external_id",
		"payment_terms", "courtesy_copies", "require_po"}
	for i, want := range wantTypes {
		c := checks[i].(map[string]any)
		if c["type"] != want || c["passed"] != true {
			t.Fatalf("check %d = %v, want type %s passed", i, c, want)
		}
	}
	if checks[2].(map[string]any)["message"] != "CRM id is present" {
		t.Fatalf("external check = %v", checks[2])
	}
	charges := inv["charges"].([]any)
	if len(charges) != 2 {
		t.Fatalf("charges = %v", charges)
	}
	byID := map[string]map[string]any{}
	for _, raw := range charges {
		c := raw.(map[string]any)
		byID[c["id"].(string)] = c
	}
	pc := byID[chargePlacement]
	if pc["source"] != "placement" || pc["amount"] != nil || pc["calculation"] != nil ||
		pc["overridden"] != false || pc["audit_reason"] != nil ||
		pc["placement_id"] != placementID || pc["subscription_id"] != nil {
		t.Fatalf("placement charge = %v", pc)
	}
	mc := byID[chargeManual]
	if mc["source"] != "manual" || mc["amount"] != "100.25" || mc["calculation"] != nil ||
		mc["overridden"] != true || mc["audit_reason"] != "extra work" ||
		mc["placement_id"] != nil || mc["subscription_id"] != nil {
		t.Fatalf("manual charge = %v", mc)
	}
	if st, m := e.do(t, "GET", "/invoices/0198a000-0000-7000-8000-000000000000", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("unknown %d %v", st, m)
	}
}

func TestInvoices_DeleteRules(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	insertInvoice := func(status string) string {
		return sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status)
			VALUES ($1,'manual',$2::invoice_status) RETURNING id`, r.client, status)
	}
	openID := insertInvoice("blocked")
	chargeID := sqlInsertID(t, e, `INSERT INTO invoice_charges
		(invoice_id, source, description, amount) VALUES ($1,'manual','line',10) RETURNING id`, openID)
	if st, _ := e.do(t, "DELETE", "/invoices/"+openID, ""); st != http.StatusNoContent {
		t.Fatalf("delete blocked %d", st)
	}
	if st, m := e.do(t, "GET", "/invoices/"+openID, ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("deleted get %d %v", st, m)
	}
	var n int
	if err := e.db.SQL.QueryRow(`SELECT count(*) FROM invoice_charges WHERE id = $1`, chargeID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("cascade charges n=%d err=%v", n, err)
	}
	readyID := insertInvoice("ready_for_review")
	if st, _ := e.do(t, "DELETE", "/invoices/"+readyID, ""); st != 204 {
		t.Fatalf("delete ready %d", st)
	}
	for _, status := range []string{"issued", "paid"} {
		id := insertInvoice(status)
		st, m := e.do(t, "DELETE", "/invoices/"+id, "")
		if st != 409 || errCode(m) != "wrong_state" {
			t.Fatalf("delete %s: %d %v", status, st, m)
		}
		if st, _ := e.do(t, "GET", "/invoices/"+id, ""); st != 200 {
			t.Fatalf("%s disappeared after rejected delete", status)
		}
	}
	if st, m := e.do(t, "DELETE", "/invoices/0198a000-0000-7000-8000-000000000000", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("delete unknown %d %v", st, m)
	}
}

func TestInvoices_PatchReevaluatesPO(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	if st, m := e.do(t, "PUT", "/clients/"+r.client+"/rules", `{"rules":[{"type":"require_po"}]}`); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	id := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status)
		VALUES ($1,'manual','blocked') RETURNING id`, r.client)
	st, m := e.do(t, "PATCH", "/invoices/"+id, `{"notes":"hello","audit_reason":"call"}`)
	if st != 200 || m["notes"] != "hello" || m["audit_reason"] != "call" ||
		m["po_number"] != nil || m["status"] != "blocked" {
		t.Fatalf("notes patch %d %v", st, m)
	}
	st, m = e.do(t, "PATCH", "/invoices/"+id, `{"po_number":"PO-7","audit_reason":"received PO"}`)
	if st != 200 || m["po_number"] != "PO-7" || m["status"] != "ready_for_review" ||
		m["calculated_at"] == nil || m["audit_reason"] != "received PO" {
		t.Fatalf("po patch %d %v", st, m)
	}
	if missing, ok := m["missing"].([]any); !ok || len(missing) != 0 {
		t.Fatalf("missing after po = %v", m["missing"])
	}
	checks := m["rule_checks"].([]any)
	if len(checks) != 2 || checks[1].(map[string]any)["type"] != "require_po" ||
		checks[1].(map[string]any)["passed"] != true {
		t.Fatalf("checks after po = %v", checks)
	}
	st, m = e.do(t, "PATCH", "/invoices/"+id, `{"po_number":"","audit_reason":"PO voided"}`)
	if st != 200 || m["po_number"] != nil || m["status"] != "blocked" {
		t.Fatalf("clear po %d %v", st, m)
	}
	missing := m["missing"].([]any)
	if len(missing) != 1 {
		t.Fatalf("missing after clear = %v", missing)
	}
	item := missing[0].(map[string]any)
	if item["key"] != "invoice:po_number" || item["input"] != "text" || item["rule_id"] == nil {
		t.Fatalf("missing po item = %v", item)
	}
	checks = m["rule_checks"].([]any)
	if checks[1].(map[string]any)["passed"] != false ||
		checks[1].(map[string]any)["message"] != "PO number is missing" {
		t.Fatalf("checks after clear = %v", checks)
	}
}

func TestInvoices_Fill(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "15")
	if st, m := e.do(t, "PUT", "/clients/"+r.client, `{"name":"Beta Srl","fee_percentage":"15"}`); st != 200 {
		t.Fatalf("client %d %v", st, m)
	}
	st, tpl := e.do(t, "POST", "/invoice-templates", `{"name":"Fields","body_html":"<p>x</p>","fields":[
		{"key":"crm_id","label":"CRM id","input":"text","required":true},
		{"key":"agreed_fee","label":"Agreed fee","input":"money","required":true},
		{"key":"discount","label":"Discount","input":"percent","required":true},
		{"key":"service_date","label":"Service date","input":"date","required":true},
		{"key":"accounting_email","label":"Accounting email","input":"email","required":true},
		{"key":"seats","label":"Seats","input":"int","required":true}
	]}`)
	if st != 201 {
		t.Fatalf("template %d %v", st, tpl)
	}
	rulesBody := `{"rules":[
		{"type":"require_external_id","key":"ext_ref","label":"External ref"},
		{"type":"billing_date","anchor":"start_date","offset_days":0},
		{"type":"payment_terms","days":30},
		{"type":"courtesy_copies","emails":["amministrazione@beta.example"]},
		{"type":"require_po"}
	]}`
	if st, m := e.do(t, "PUT", "/clients/"+r.client+"/rules", rulesBody); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	placementID := sqlInsertID(t, e, `INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1,$2,$3,'2026-02-20','2026-03-01',NULL,15,'Developer') RETURNING id`,
		r.client, r.candidate, r.am)
	invID := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status)
		VALUES ($1,'placement','blocked') RETURNING id`, r.client)
	sqlExec(t, e, `INSERT INTO invoice_charges
		(invoice_id, placement_id, source, description, amount)
		VALUES ($1,$2,'placement','Placement fee · Ada Lovelace',NULL)`, invID, placementID)

	ralKey := "placement:" + placementID + ":ral"
	fill := func(id, body string) (int, map[string]any) {
		t.Helper()
		return e.do(t, "POST", "/invoices/"+id+"/fill", body)
	}

	// Wrong state (issued) is 409.
	issuedID := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status)
		VALUES ($1,'manual','issued') RETURNING id`, r.client)
	if st, m := fill(issuedID, `{"values":[{"key":"bogus","value":"x"}]}`); st != 409 || errCode(m) != "wrong_state" {
		t.Fatalf("issued fill %d %v", st, m)
	}
	// Unknown key and client_setup items are 422 with the key as field.
	if st, m := fill(invID, `{"values":[{"key":"bogus","value":"x"}]}`); st != 422 || errCode(m) != "validation_failed" || firstFieldError(m) != "bogus" {
		t.Fatalf("unknown key %d %v", st, m)
	}
	_, noRules := e.do(t, "POST", "/clients", `{"name":"No Rules","fee_percentage":"10"}`)
	noRulesInv := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status)
		VALUES ($1,'manual','blocked') RETURNING id`, noRules["id"])
	setupKey := "client:" + noRules["id"].(string) + ":rules"
	if st, m := fill(noRulesInv, fmt.Sprintf(`{"values":[{"key":%q,"value":"x"}]}`, setupKey)); st != 422 || errCode(m) != "validation_failed" || firstFieldError(m) != setupKey {
		t.Fatalf("client_setup fill %d %v", st, m)
	}
	// Empty body is 422.
	if st, m := fill(invID, `{"values":[]}`); st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("empty fill %d %v", st, m)
	}

	// Bad values are rejected and rolled back.
	badValues := []struct{ key, value string }{
		{ralKey, "0"}, {ralKey, "-5"}, {ralKey, "10.001"}, {ralKey, "abc"},
		{"fields.agreed_fee", "1.001"}, {"fields.discount", "101"},
		{"fields.service_date", "2026-02-30"}, {"fields.accounting_email", "nope"},
		{"fields.seats", "1.5"}, {"fields.crm_id", "   "},
	}
	for _, tc := range badValues {
		body := fmt.Sprintf(`{"values":[{"key":%q,"value":%q}]}`, tc.key, tc.value)
		st, m := fill(invID, body)
		if st != 422 || errCode(m) != "validation_failed" || firstFieldError(m) != tc.key {
			t.Errorf("%s=%q: %d %v", tc.key, tc.value, st, m)
		}
	}
	var ral *string
	if err := e.db.SQL.QueryRow(`SELECT ral::text FROM placements WHERE id = $1`, placementID).Scan(&ral); err != nil || ral != nil {
		t.Fatalf("ral changed after rejected fills: %v %v", ral, err)
	}

	// Partial fill: invoice stays blocked, field is stored and disappears from
	// missing.
	st, m := fill(invID, `{"values":[{"key":"fields.ext_ref","value":"EXT-1"}]}`)
	if st != 200 || m["status"] != "blocked" || m["calculated_at"] == nil {
		t.Fatalf("partial fill %d %v", st, m)
	}
	if fields := m["fields"].(map[string]any); fields["ext_ref"] != "EXT-1" {
		t.Fatalf("partial fields = %v", fields)
	}
	for _, raw := range m["missing"].([]any) {
		if raw.(map[string]any)["key"] == "fields.ext_ref" {
			t.Fatalf("ext_ref still missing: %v", m["missing"])
		}
	}

	// Filling the owned RAL updates the placement and recomputes the charge.
	st, m = fill(invID, fmt.Sprintf(`{"values":[{"key":%q,"value":"35000.00"}]}`, ralKey))
	if st != 200 || m["status"] != "blocked" || m["total"] != "5250.00" {
		t.Fatalf("ral fill %d %v", st, m)
	}
	if err := e.db.SQL.QueryRow(`SELECT ral::text FROM placements WHERE id = $1`, placementID).Scan(&ral); err != nil || ral == nil || *ral != "35000.00" {
		t.Fatalf("placement ral = %v %v", ral, err)
	}
	var charge map[string]any
	for _, raw := range m["charges"].([]any) {
		c := raw.(map[string]any)
		if c["placement_id"] == placementID {
			charge = c
		}
	}
	if charge == nil || charge["amount"] != "5250.00" || charge["source"] != "placement" {
		t.Fatalf("charge = %v", charge)
	}
	calc := charge["calculation"].(map[string]any)
	if calc["base"] != "35000.00" || calc["percentage"] != "15.00" ||
		calc["text"] != "RAL 35000.00 × 15.00% = 5250.00" {
		t.Fatalf("calculation = %v", calc)
	}
	for _, raw := range m["missing"].([]any) {
		if raw.(map[string]any)["key"] == ralKey {
			t.Fatalf("ral still missing: %v", m["missing"])
		}
	}

	// Fill the rest: ready_for_review, all checks passed, fields merged.
	rest := fmt.Sprintf(`{"values":[
		{"key":"invoice:po_number","value":" PO-9 "},
		{"key":"fields.crm_id","value":"CRM-20931"},
		{"key":"fields.agreed_fee","value":"100.10"},
		{"key":"fields.discount","value":"15.5"},
		{"key":"fields.service_date","value":"2026-03-01"},
		{"key":"fields.accounting_email","value":"a@b.it"},
		{"key":"fields.seats","value":"2"}
	]}`)
	st, m = fill(invID, rest)
	if st != 200 || m["status"] != "ready_for_review" || m["po_number"] != "PO-9" ||
		m["calculated_at"] == nil || m["total"] != "5250.00" {
		t.Fatalf("complete fill %d %v", st, m)
	}
	if missing, ok := m["missing"].([]any); !ok || len(missing) != 0 {
		t.Fatalf("missing after complete = %v", m["missing"])
	}
	fields := m["fields"].(map[string]any)
	wantFields := map[string]string{
		"ext_ref": "EXT-1", "crm_id": "CRM-20931", "agreed_fee": "100.10",
		"discount": "15.5", "service_date": "2026-03-01",
		"accounting_email": "a@b.it", "seats": "2",
	}
	for k, want := range wantFields {
		if fields[k] != want {
			t.Errorf("field %s = %v, want %s", k, fields[k], want)
		}
	}
	if m["billing_date"] != "2026-03-01" || m["due_date"] == nil {
		t.Fatalf("dates billing=%v due=%v", m["billing_date"], m["due_date"])
	}
	for _, raw := range m["rule_checks"].([]any) {
		c := raw.(map[string]any)
		if c["passed"] != true {
			t.Fatalf("check not passed: %v", c)
		}
	}
}
