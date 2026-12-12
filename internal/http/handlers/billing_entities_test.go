package handlers_test

import (
	"fmt"
	"testing"
)

type refs struct{ client, candidate, am string }

func (e env) mkRefs(t *testing.T, fee string) refs {
	t.Helper()
	_, c := e.do(t, "POST", "/clients", fmt.Sprintf(`{"name":"Acme","fee_percentage":"%s"}`, fee))
	_, ca := e.do(t, "POST", "/candidates", `{"first_name":"Ada","last_name":"Lovelace"}`)
	_, am := e.do(t, "POST", "/account-managers", `{"name":"Mario"}`)
	return refs{c["id"].(string), ca["id"].(string), am["id"].(string)}
}

func (r refs) placement(extra string) string { return r.placementAt("2026-01-10", extra) }

func (r refs) placementAt(signed, extra string) string {
	return fmt.Sprintf(`{"client_id":"%s","candidate_id":"%s","account_manager_id":"%s","signed_at":"%s"%s}`,
		r.client, r.candidate, r.am, signed, extra)
}

func TestPlacements_FeeCopiedFromClient(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "15")
	st, p := e.do(t, "POST", "/placements", r.placement(""))
	if st != 201 || p["fee_percentage"] != "15.00" || p["signed_at"] != "2026-01-10" {
		t.Fatalf("create %d %v", st, p)
	}
	if st, m := e.do(t, "PUT", "/clients/"+r.client, `{"name":"Acme","fee_percentage":20}`); st != 200 {
		t.Fatalf("client update %d %v", st, m)
	}
	_, g := e.do(t, "GET", "/placements/"+p["id"].(string), "")
	if g["fee_percentage"] != "15.00" {
		t.Fatalf("fee changed: %v", g["fee_percentage"])
	}
	// explicit fee wins
	_, p2 := e.do(t, "POST", "/placements", r.placementAt("2026-02-01", `,"fee_percentage":"12.5"`))
	if p2["fee_percentage"] != "12.50" {
		t.Fatalf("explicit fee %v", p2)
	}
}

func TestPlacements_EndBeforeStart(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	st, m := e.do(t, "POST", "/placements", r.placement(`,"start_date":"2026-03-01","end_date":"2026-02-01"`))
	if st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("%d %v", st, m)
	}
	_, p := e.do(t, "POST", "/placements", r.placement(`,"start_date":"2026-03-01","end_date":"2026-04-01"`))
	if st, m := e.do(t, "PUT", "/placements/"+p["id"].(string), r.placement(`,"start_date":"2026-03-01","end_date":"2026-02-01"`)); st != 422 {
		t.Fatalf("put %d %v", st, m)
	}
}

func TestPlacements_DuplicateNaturalKey(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	if st, m := e.do(t, "POST", "/placements", r.placement("")); st != 201 {
		t.Fatalf("%d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/placements", r.placement("")); st != 409 || errCode(m) != "duplicate" {
		t.Fatalf("%d %v", st, m)
	}
}

func TestPlacements_NegativeRAL(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	for _, v := range []string{`"-1.00"`, `-1`, `"10.001"`, `"1e30"`} {
		if st, m := e.do(t, "POST", "/placements", r.placement(`,"ral":`+v)); st != 422 {
			t.Errorf("ral %s: %d %v", v, st, m)
		}
	}
	st, p := e.do(t, "POST", "/placements", r.placement(`,"ral":30000.5`))
	if st != 201 || p["ral"] != "30000.50" {
		t.Fatalf("%d %v", st, p)
	}
	_, p = e.do(t, "POST", "/placements", r.placementAt("2026-05-05", ""))
	if v, ok := p["ral"]; !ok || v != nil {
		t.Fatalf("null ral: %v", p)
	}
}

func TestPlacements_UnknownReferenceIs422(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	body := fmt.Sprintf(`{"client_id":"0198a000-0000-7000-8000-000000000000","candidate_id":"%s","account_manager_id":"%s","signed_at":"2026-01-10"}`, r.candidate, r.am)
	st, m := e.do(t, "POST", "/placements", body)
	if st != 422 || errCode(m) != "invalid_reference" {
		t.Fatalf("no fee: %d %v", st, m)
	}
	st, m = e.do(t, "POST", "/placements", body[:len(body)-1]+`,"fee_percentage":"10"}`)
	if st != 422 || errCode(m) != "invalid_reference" {
		t.Fatalf("with fee: %d %v", st, m)
	}
	// deleting a referenced client stays 409 in_use
	e.do(t, "POST", "/placements", r.placement(""))
	if st, m := e.do(t, "DELETE", "/clients/"+r.client, ""); st != 409 || errCode(m) != "in_use" {
		t.Fatalf("delete %d %v", st, m)
	}
}

func TestPlacements_ListFilters(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	e.do(t, "POST", "/placements", r.placement(`,"start_date":"2020-01-01"`)) // active
	e.do(t, "POST", "/placements", r.placementAt("2026-03-03", `,"start_date":"2999-01-01"`))
	_, l := e.do(t, "GET", "/placements?client_id="+r.client, "")
	if l["total"].(float64) != 2 {
		t.Fatalf("client filter %v", l)
	}
	_, l = e.do(t, "GET", "/placements?active=true", "")
	if l["total"].(float64) != 1 || len(l["items"].([]any)) != 1 {
		t.Fatalf("active %v", l)
	}
	_, l = e.do(t, "GET", "/placements?candidate_id=0198a000-0000-7000-8000-000000000000", "")
	if l["total"].(float64) != 0 {
		t.Fatalf("candidate filter %v", l)
	}
	if st, _ := e.do(t, "GET", "/placements?client_id=nope", ""); st != 400 {
		t.Fatalf("bad uuid %d", st)
	}
}

func TestSubscriptions_CancelSetsStatus(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	body := func(extra string) string {
		return fmt.Sprintf(`{"client_id":"%s","amount":"199.9","renewal_day":5,"started_at":"2026-01-01"%s}`, r.client, extra)
	}
	st, s := e.do(t, "POST", "/subscriptions", body(""))
	if st != 201 || s["status"] != "active" || s["amount"] != "199.90" || s["cancelled_at"] != nil {
		t.Fatalf("create %d %v", st, s)
	}
	id := s["id"].(string)
	st, s = e.do(t, "PUT", "/subscriptions/"+id, body(`,"cancelled_at":"2026-06-01"`))
	if st != 200 || s["status"] != "cancelled" || s["cancelled_at"] != "2026-06-01" {
		t.Fatalf("cancel %d %v", st, s)
	}
	// PUT without cancelled_at/status keeps it cancelled (no silent reactivation)
	st, s = e.do(t, "PUT", "/subscriptions/"+id, body(`,"renewal_day":6`))
	if st != 200 || s["status"] != "cancelled" || s["cancelled_at"] != "2026-06-01" || s["renewal_day"].(float64) != 6 {
		t.Fatalf("keep %d %v", st, s)
	}
	// explicit reactivation
	st, s = e.do(t, "PUT", "/subscriptions/"+id, body(`,"status":"active"`))
	if st != 200 || s["status"] != "active" || s["cancelled_at"] != nil {
		t.Fatalf("reactivate %d %v", st, s)
	}
	// contradictory
	if st, m := e.do(t, "PUT", "/subscriptions/"+id, body(`,"status":"active","cancelled_at":"2026-06-01"`)); st != 422 {
		t.Fatalf("contradiction %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/subscriptions", fmt.Sprintf(`{"client_id":"%s","amount":"-1","renewal_day":5,"started_at":"2026-02-01"}`, r.client)); st != 422 {
		t.Fatalf("negative amount %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/subscriptions", body("")); st != 409 || errCode(m) != "duplicate" {
		t.Fatalf("dup %d %v", st, m)
	}
}

func TestSubscriptions_RenewalDayRange(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	for _, d := range []string{"29", "0"} {
		st, m := e.do(t, "POST", "/subscriptions", fmt.Sprintf(`{"client_id":"%s","amount":"10","renewal_day":%s,"started_at":"2026-01-01"}`, r.client, d))
		if st != 422 {
			t.Errorf("day %s: %d %v", d, st, m)
		}
	}
	if st, m := e.do(t, "POST", "/subscriptions", fmt.Sprintf(`{"client_id":"%s","amount":"10","renewal_day":28,"started_at":"2026-01-01"}`, r.client)); st != 201 {
		t.Fatalf("28: %d %v", st, m)
	}
}

func (e env) mkInvoice(t *testing.T, client string, amounts ...string) string {
	t.Helper()
	var id string
	if err := e.db.SQL.QueryRow(`INSERT INTO invoices (client_id, kind) VALUES ($1,'manual') RETURNING id`, client).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, a := range amounts {
		if _, err := e.db.SQL.Exec(`INSERT INTO invoice_charges (invoice_id, description, amount) VALUES ($1,'x',$2)`, id, a); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func TestInvoices_PatchRequiresAuditReason(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	id := e.mkInvoice(t, r.client)
	if st, m := e.do(t, "PATCH", "/invoices/"+id, `{"notes":"hi"}`); st != 422 {
		t.Fatalf("missing %d %v", st, m)
	}
	if st, m := e.do(t, "PATCH", "/invoices/"+id, `{"notes":"hi","audit_reason":"   "}`); st != 422 {
		t.Fatalf("blank %d %v", st, m)
	}
	st, m := e.do(t, "PATCH", "/invoices/"+id, `{"notes":"hi","po_number":"PO-1","audit_reason":"customer call"}`)
	if st != 200 || m["notes"] != "hi" || m["po_number"] != "PO-1" || m["audit_reason"] != "customer call" {
		t.Fatalf("patch %d %v", st, m)
	}
	// omitted field is untouched
	_, m = e.do(t, "PATCH", "/invoices/"+id, `{"notes":"yo","audit_reason":"again"}`)
	if m["po_number"] != "PO-1" || m["notes"] != "yo" {
		t.Fatalf("partial %v", m)
	}
	for _, b := range []string{`{"status":"issued","audit_reason":"x"}`, `{"number":"1","audit_reason":"x"}`} {
		if st, m := e.do(t, "PATCH", "/invoices/"+id, b); st != 400 {
			t.Errorf("%s: %d %v", b, st, m)
		}
	}
	if st, _ := e.do(t, "PATCH", "/invoices/0198a000-0000-7000-8000-000000000000", `{"notes":"x","audit_reason":"y"}`); st != 404 {
		t.Fatalf("404 got %d", st)
	}
	if st, _ := e.do(t, "PUT", "/invoices/"+id, `{}`); st != 405 {
		t.Fatalf("put %d", st)
	}
}

// The import that recorded an already-invoiced fee is exposed on the invoice.
func TestInvoices_ImportJobIDExposed(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	id := e.mkInvoice(t, r.client)
	var jid string
	if err := e.db.SQL.QueryRow(`INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key, status)
		VALUES ('f.xlsx','xlsx',1,'u-'||gen_random_uuid()::text,'k','completed') RETURNING id`).Scan(&jid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SQL.Exec(`UPDATE invoices SET import_job_id = $1 WHERE id = $2`, jid, id); err != nil {
		t.Fatal(err)
	}
	_, m := e.do(t, "GET", "/invoices/"+id, "")
	if m["import_job_id"] != jid {
		t.Fatalf("import_job_id = %v, want %s", m["import_job_id"], jid)
	}
}

func TestInvoices_TotalIsSumOfCharges(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	id := e.mkInvoice(t, r.client, "100.10", "200.20")
	e.mkInvoice(t, r.client)
	st, m := e.do(t, "GET", "/invoices/"+id, "")
	if st != 200 || m["total"] != "300.30" || len(m["charges"].([]any)) != 2 {
		t.Fatalf("%d %v", st, m)
	}
	if c := m["charges"].([]any)[0].(map[string]any); c["amount"] != "100.10" {
		t.Fatalf("charge %v", c)
	}
	_, l := e.do(t, "GET", "/invoices?client_id="+r.client, "")
	if l["total"].(float64) != 2 {
		t.Fatalf("list %v", l)
	}
	_, l = e.do(t, "GET", "/invoices?status=issued", "")
	if l["total"].(float64) != 0 {
		t.Fatalf("status filter %v", l)
	}
	_, l = e.do(t, "GET", "/invoices?status=blocked", "")
	if l["total"].(float64) != 2 {
		t.Fatalf("status filter %v", l)
	}
	if st, _ := e.do(t, "GET", "/invoices?status=bogus", ""); st != 400 {
		t.Fatalf("bad status %d", st)
	}
	// empty invoice total
	_, l = e.do(t, "GET", "/invoices?client_id="+r.client, "")
	for _, it := range l["items"].([]any) {
		if it.(map[string]any)["total"] == nil {
			t.Fatalf("missing total %v", it)
		}
	}
}
