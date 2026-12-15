package handlers_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func (e env) doRaw(t *testing.T, method, path, body string) (int, http.Header, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header.Clone(), b
}

func readStoredPDF(t *testing.T, e env, key string) []byte {
	t.Helper()
	full, ok := e.store.Path(key)
	if !ok {
		t.Fatalf("no local path for key %q", key)
	}
	b, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("read stored PDF %q: %v", key, err)
	}
	return b
}

func TestInvoicePreview_RendersRealData(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "15")
	if st, m := e.do(t, "PUT", "/clients/"+r.client,
		`{"name":"Acme <S.p.A.>","fee_percentage":"15"}`); st != 200 {
		t.Fatalf("rename client %d %v", st, m)
	}
	if st, m := e.do(t, "PUT", "/settings",
		`{"agency_name":"Gyver & Co","agency_email":"a@b.it","logo_data_url":"data:image/png;base64,AAAA"}`); st != 200 {
		t.Fatalf("settings %d %v", st, m)
	}
	body := `<h1><span data-field="agency.name"></span></h1>` +
		`<p><span data-field="agency.logo"></span></p>` +
		`<p><span data-field="client.name"></span></p>` +
		`<p><span data-field="invoice.number"></span></p>` +
		`<p><span data-field="invoice.issued_at"></span></p>` +
		`<p><span data-field="invoice.due_date"></span></p>` +
		`<p><span data-field="invoice.total"></span></p>` +
		`<p><span data-field="placement.start_date"></span></p>` +
		`<p><span data-field="candidate.full_name"></span></p>` +
		`<p><span data-field="fields.crm_id"></span></p>` +
		`<p><span data-field="fields.cost_center"></span></p>` +
		`<p><span data-field="bogus"></span></p>` +
		`<div data-block="charges"></div>`
	st, tpl := e.do(t, "POST", "/invoice-templates", fmt.Sprintf(
		`{"name":"T","body_html":%q,"fields":[{"key":"crm_id","label":"CRM id","input":"text","required":false},{"key":"cost_center","label":"Cost center","input":"text","required":false}]}`,
		body))
	if st != 201 {
		t.Fatalf("template %d %v", st, tpl)
	}
	st, p := e.do(t, "POST", "/placements", fmt.Sprintf(
		`{"client_id":%q,"candidate_id":%q,"account_manager_id":%q,"signed_at":"2026-02-20","start_date":"2026-03-01","role":"Developer","ral":"35000"}`,
		r.client, r.candidate, r.am))
	if st != 201 {
		t.Fatalf("placement %d %v", st, p)
	}
	invID := sqlInsertID(t, e, `INSERT INTO invoices
		(client_id, kind, status, number, due_date, template_id, fields)
		VALUES ($1,'placement','ready_for_review',NULL,'2026-04-15',$2,'{"crm_id":"CRM<1>"}'::jsonb)
		RETURNING id`, r.client, tpl["id"])
	sqlExec(t, e, `INSERT INTO invoice_charges (invoice_id, placement_id, source, description, amount)
		VALUES ($1,$2,'placement','Fee <line>',5250.00)`, invID, p["id"])
	sqlExec(t, e, `INSERT INTO invoice_charges (invoice_id, source, description, amount)
		VALUES ($1,'manual','Pending line',NULL)`, invID)

	st, h, raw := e.doRaw(t, "GET", "/invoices/"+invID+"/preview", "")
	if st != 200 {
		t.Fatalf("preview %d %s", st, raw)
	}
	if ct := h.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	html := string(raw)
	for _, want := range []string{
		"<!doctype html>",
		"Gyver &amp; Co",
		`<img src="data:image/png;base64,AAAA" alt="Agency logo">`,
		"Acme &lt;S.p.A.&gt;",
		"(assigned on issue)",
		"2026-04-15",
		"€ 5.250,00",
		"2026-03-01",
		"Ada Lovelace",
		"CRM&lt;1&gt;",
		"<mark>[Cost center]</mark>",
		"Fee &lt;line&gt;",
		"<td>€ 5.250,00</td>",
		"<td>—</td>",
		"<p>—</p>",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("preview missing %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "data-field=") || strings.Contains(html, "<th>Total</th>") {
		t.Errorf("preview has unreplaced marker or total row:\n%s", html)
	}
	if st, m := e.do(t, "GET", "/invoices/0198a000-0000-7000-8000-000000000000/preview", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("unknown preview %d %v", st, m)
	}
}

func TestTemplatePreview_WithInvoiceID(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "15")
	if st, m := e.do(t, "PUT", "/clients/"+r.client,
		`{"name":"Acme","fee_percentage":"15"}`); st != 200 {
		t.Fatalf("client %d %v", st, m)
	}
	if st, m := e.do(t, "PUT", "/settings",
		`{"agency_name":"Agency","agency_email":"a@b.it"}`); st != 200 {
		t.Fatalf("settings %d %v", st, m)
	}
	if st, tpl := e.do(t, "POST", "/invoice-templates",
		`{"name":"T","body_html":"<p>x</p>","fields":[]}`); st != 201 {
		t.Fatalf("template %d %v", st, tpl)
	}
	st, p := e.do(t, "POST", "/placements", fmt.Sprintf(
		`{"client_id":%q,"candidate_id":%q,"account_manager_id":%q,"signed_at":"2026-02-20","start_date":"2026-03-01","role":"Developer","ral":"1000"}`,
		r.client, r.candidate, r.am))
	if st != 201 {
		t.Fatalf("placement %d %v", st, p)
	}
	invID := sqlInsertID(t, e, `INSERT INTO invoices
		(client_id, kind, status, number, due_date, fields)
		VALUES ($1,'placement','ready_for_review',NULL,'2026-04-15','{"crm_id":"CRM-1"}'::jsonb)
		RETURNING id`, r.client)
	sqlExec(t, e, `INSERT INTO invoice_charges (invoice_id, placement_id, source, description, amount)
		VALUES ($1,$2,'placement','Success fee',150.00)`, invID, p["id"])

	previewBody := `<p><span data-field="client.name"></span> · ` +
		`<span data-field="invoice.number"></span> · ` +
		`<span data-field="invoice.total"></span> · ` +
		`<span data-field="candidate.full_name"></span> · ` +
		`<span data-field="fields.crm_id"></span> · ` +
		`<span data-field="fields.missing_field"></span></p>` +
		`<div data-block="charges"></div>`
	reqBody := fmt.Sprintf(`{"body_html":%q,"fields":[
		{"key":"crm_id","label":"Posted CRM","input":"text","required":false},
		{"key":"missing_field","label":"Missing label","input":"text","required":false}
	],"invoice_id":%q}`, previewBody, invID)
	st, m := e.do(t, "POST", "/invoice-templates/preview", reqBody)
	if st != 200 {
		t.Fatalf("preview %d %v", st, m)
	}
	html, _ := m["html"].(string)
	for _, want := range []string{"Acme", "(assigned on issue)", "€ 150,00", "Ada Lovelace",
		"CRM-1", "<mark>[Missing label]</mark>", "Success fee"} {
		if !strings.Contains(html, want) {
			t.Errorf("template preview missing %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "data-field=") {
		t.Errorf("template preview has unreplaced markers:\n%s", html)
	}
	if st, m := e.do(t, "POST", "/invoice-templates/preview",
		fmt.Sprintf(`{"body_html":"<p>x</p>","invoice_id":"0198a000-0000-7000-8000-000000000000"}`)); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("unknown invoice preview %d %v", st, m)
	}
}

func TestInvoiceIssue_NumberSequenceDueDateAndStoredPDF(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "15")
	if st, m := e.do(t, "PUT", "/clients/"+r.client,
		`{"name":"Beta Srl","fee_percentage":"15"}`); st != 200 {
		t.Fatalf("client %d %v", st, m)
	}
	if st, tpl := e.do(t, "POST", "/invoice-templates",
		`{"name":"T","body_html":"<h1><span data-field=\"agency.name\"></span></h1><p><span data-field=\"client.name\"></span> <span data-field=\"invoice.number\"></span></p><div data-block=\"charges\"></div><p><span data-field=\"invoice.total\"></span></p>","fields":[]}`); st != 201 {
		t.Fatalf("template %d %v", st, tpl)
	}
	if st, m := e.do(t, "PUT", "/clients/"+r.client+"/rules",
		`{"rules":[{"type":"payment_terms","days":30}]}`); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	var year int
	if err := e.db.SQL.QueryRow(
		`SELECT EXTRACT(year FROM now() AT TIME ZONE 'UTC')::int`).Scan(&year); err != nil {
		t.Fatal(err)
	}
	// A row for another year must not be touched.
	sqlExec(t, e, `INSERT INTO invoice_counters (year, last) VALUES ($1, 7)`, year+1)

	insertReady := func(desc string, amount string, due string) string {
		id := sqlInsertID(t, e, `INSERT INTO invoices
			(client_id, kind, status, due_date, fields)
			VALUES ($1,'manual','ready_for_review',$2::date,'{}'::jsonb) RETURNING id`, r.client, due)
		sqlExec(t, e, `INSERT INTO invoice_charges (invoice_id, source, description, amount)
			VALUES ($1,'manual',$2,$3::numeric)`, id, desc, amount)
		return id
	}
	inv1 := insertReady("Line A", "100.00", "2026-04-15")
	inv2 := insertReady("Line B", "200.00", "2026-04-15")

	st, m := e.do(t, "POST", "/invoices/"+inv1+"/send", "")
	if st != http.StatusAccepted {
		t.Fatalf("issue %d %v", st, m)
	}
	wantNum1 := fmt.Sprintf("%d/0001", year)
	if m["status"] != "issued" || m["number"] != wantNum1 || m["issued_at"] == nil {
		t.Fatalf("issued invoice %v", m)
	}
	delivery := m["delivery"].(map[string]any)
	if delivery["status"] != "not_sent" {
		t.Fatalf("delivery = %v", delivery)
	}
	issuedAt, err := time.Parse(time.RFC3339Nano, m["issued_at"].(string))
	if err != nil {
		t.Fatalf("issued_at %v: %v", m["issued_at"], err)
	}
	wantDue := issuedAt.UTC().AddDate(0, 0, 30).Format("2006-01-02")
	if m["due_date"] != wantDue {
		t.Fatalf("due_date = %v, want %s", m["due_date"], wantDue)
	}

	var pdfKey *string
	if err := e.db.SQL.QueryRow(`SELECT pdf_key FROM invoices WHERE id = $1`, inv1).Scan(&pdfKey); err != nil {
		t.Fatal(err)
	}
	if pdfKey == nil || *pdfKey == "" {
		t.Fatalf("pdf_key not stored: %v", pdfKey)
	}
	stored := readStoredPDF(t, e, *pdfKey)
	if !bytes.HasPrefix(stored, []byte("%PDF-")) {
		t.Fatalf("stored file is not a PDF: %q", stored[:min(len(stored), 20)])
	}

	st, h, pdfBody := e.doRaw(t, "GET", "/invoices/"+inv1+"/pdf", "")
	if st != 200 {
		t.Fatalf("get pdf %d %s", st, pdfBody)
	}
	if ct := h.Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("pdf Content-Type = %q", ct)
	}
	if cd := h.Get("Content-Disposition"); cd != fmt.Sprintf(`attachment; filename="%s.pdf"`, wantNum1) {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if !bytes.Equal(pdfBody, stored) {
		t.Fatalf("served PDF differs from stored PDF (%d vs %d bytes)", len(pdfBody), len(stored))
	}

	st, m2 := e.do(t, "POST", "/invoices/"+inv2+"/send", "")
	if st != 202 || m2["number"] != fmt.Sprintf("%d/0002", year) || m2["status"] != "issued" {
		t.Fatalf("second issue %d %v", st, m2)
	}
	var currentLast, otherLast int
	if err := e.db.SQL.QueryRow(`SELECT last FROM invoice_counters WHERE year = $1`, year).Scan(&currentLast); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SQL.QueryRow(`SELECT last FROM invoice_counters WHERE year = $1`, year+1).Scan(&otherLast); err != nil {
		t.Fatal(err)
	}
	if currentLast != 2 || otherLast != 7 {
		t.Fatalf("counters current=%d other=%d, want 2 and 7", currentLast, otherLast)
	}

	// Issuing again is wrong state; blocked invoices cannot be issued either.
	if st, m := e.do(t, "POST", "/invoices/"+inv1+"/send", ""); st != 409 || errCode(m) != "wrong_state" {
		t.Fatalf("reissue %d %v", st, m)
	}
	blocked := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status)
		VALUES ($1,'manual','blocked') RETURNING id`, r.client)
	if st, m := e.do(t, "POST", "/invoices/"+blocked+"/send", ""); st != 409 || errCode(m) != "wrong_state" {
		t.Fatalf("blocked issue %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices/0198a000-0000-7000-8000-000000000000/send", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("unknown issue %d %v", st, m)
	}
	var notifications int
	if err := e.db.SQL.QueryRow(`SELECT count(*) FROM notifications`).Scan(&notifications); err != nil {
		t.Fatal(err)
	}
	if notifications != 0 {
		t.Fatalf("issue emitted %d notifications, want none", notifications)
	}

	// A paid invoice still serves the stored PDF.
	if st, m := e.do(t, "POST", "/invoices/"+inv1+"/mark-paid", `{"paid_at":"2026-04-02"}`); st != 200 || m["status"] != "paid" {
		t.Fatalf("mark paid %d %v", st, m)
	}
	st, h, pdfBody = e.doRaw(t, "GET", "/invoices/"+inv1+"/pdf", "")
	if st != 200 || !bytes.Equal(pdfBody, stored) {
		t.Fatalf("paid pdf %d differs: %v", st, len(pdfBody))
	}
}

func TestInvoiceIssue_NoPaymentTermsKeepsDueDate_OnDemandPDF(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	if st, tpl := e.do(t, "POST", "/invoice-templates",
		`{"name":"T","body_html":"<p><span data-field=\"client.name\"></span></p><div data-block=\"charges\"></div>","fields":[]}`); st != 201 {
		t.Fatalf("template %d %v", st, tpl)
	}
	invID := sqlInsertID(t, e, `INSERT INTO invoices
		(client_id, kind, status, due_date)
		VALUES ($1,'manual','ready_for_review','2026-04-15') RETURNING id`, r.client)
	st, m := e.do(t, "POST", "/invoices/"+invID+"/send", "")
	if st != 202 || m["due_date"] != "2026-04-15" || m["status"] != "issued" {
		t.Fatalf("issue without terms %d %v", st, m)
	}

	// An open invoice renders its PDF on demand without storing it.
	openID := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status)
		VALUES ($1,'manual','ready_for_review') RETURNING id`, r.client)
	st, h, pdf := e.doRaw(t, "GET", "/invoices/"+openID+"/pdf", "")
	if st != 200 || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("on-demand pdf %d %q", st, pdf[:min(len(pdf), 20)])
	}
	if ct := h.Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cd := h.Get("Content-Disposition"); cd != fmt.Sprintf(`attachment; filename="%s.pdf"`, openID) {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	var pdfKey *string
	if err := e.db.SQL.QueryRow(`SELECT pdf_key FROM invoices WHERE id = $1`, openID).Scan(&pdfKey); err != nil {
		t.Fatal(err)
	}
	if pdfKey != nil {
		t.Fatalf("on-demand PDF was stored: %v", *pdfKey)
	}
	if st, m := e.do(t, "GET", "/invoices/0198a000-0000-7000-8000-000000000000/pdf", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("unknown pdf %d %v", st, m)
	}
}

func TestInvoiceMarkPaidUnpaid_StateMachine(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	insert := func(status string, due any) string {
		return sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status, due_date)
			VALUES ($1,'manual',$2::invoice_status,$3::date) RETURNING id`, r.client, status, due)
	}
	issuedID := insert("issued", "2025-01-01")
	blockedID := insert("blocked", nil)
	readyID := insert("ready_for_review", nil)

	for _, body := range []string{`{}`, `{"paid_at":"2026-02-30"}`, `{"paid_at":"16/03/2026"}`, `{"paid_at":""}`} {
		st, m := e.do(t, "POST", "/invoices/"+issuedID+"/mark-paid", body)
		if st != 422 || errCode(m) != "validation_failed" || firstFieldError(m) != "paid_at" {
			t.Errorf("bad paid_at %s: %d %v", body, st, m)
		}
	}
	if st, m := e.do(t, "POST", "/invoices/"+issuedID+"/mark-paid",
		`{"paid_at":"2026-04-02","extra":1}`); st != 400 {
		t.Fatalf("extra field %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices/0198a000-0000-7000-8000-000000000000/mark-paid",
		`{"paid_at":"2026-04-02"}`); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("unknown mark-paid %d %v", st, m)
	}
	for _, id := range []string{blockedID, readyID} {
		if st, m := e.do(t, "POST", "/invoices/"+id+"/mark-paid",
			`{"paid_at":"2026-04-02"}`); st != 409 || errCode(m) != "wrong_state" {
			t.Fatalf("mark-paid %s: %d %v", id, st, m)
		}
	}

	st, m := e.do(t, "POST", "/invoices/"+issuedID+"/mark-paid", `{"paid_at":"2026-04-02"}`)
	if st != 200 || m["status"] != "paid" || m["paid_at"] != "2026-04-02" || m["overdue"] != false {
		t.Fatalf("mark-paid %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices/"+issuedID+"/mark-paid",
		`{"paid_at":"2026-04-03"}`); st != 409 || errCode(m) != "wrong_state" {
		t.Fatalf("mark-paid twice %d %v", st, m)
	}

	st, m = e.do(t, "POST", "/invoices/"+issuedID+"/mark-unpaid", "")
	if st != 200 || m["status"] != "issued" || m["paid_at"] != nil || m["overdue"] != true {
		t.Fatalf("mark-unpaid %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices/"+issuedID+"/mark-unpaid", ""); st != 409 || errCode(m) != "wrong_state" {
		t.Fatalf("mark-unpaid twice %d %v", st, m)
	}
	for _, id := range []string{blockedID, readyID} {
		if st, m := e.do(t, "POST", "/invoices/"+id+"/mark-unpaid", ""); st != 409 || errCode(m) != "wrong_state" {
			t.Fatalf("mark-unpaid %s: %d %v", id, st, m)
		}
	}
	if st, m := e.do(t, "POST", "/invoices/0198a000-0000-7000-8000-000000000000/mark-unpaid", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("unknown mark-unpaid %d %v", st, m)
	}
}
