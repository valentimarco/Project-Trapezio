package handlers_test

import (
	"fmt"
	"strings"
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

func (r refs) placementBaseAt(signed string) string {
	return fmt.Sprintf(`{"client_id":"%s","candidate_id":"%s","account_manager_id":"%s","signed_at":"%s"`,
		r.client, r.candidate, r.am, signed)
}

func (r refs) placementRoleAt(signed, role, extra string) string {
	return r.placementBaseAt(signed) + fmt.Sprintf(`,"role":%q,"ral":"1000"%s}`, role, extra)
}

func (r refs) placementAt(signed, extra string) string {
	return r.placementRoleAt(signed, "Developer", extra)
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
	// explicit fee wins (different role, since the same role is a duplicate)
	_, p2 := e.do(t, "POST", "/placements", r.placementRoleAt("2026-02-01", "Lead", `,"fee_percentage":"12.5"`))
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
	if st, m := e.do(t, "POST", "/placements", r.placementRoleAt("2026-01-10", "Lead", "")); st != 409 || errCode(m) != "duplicate" {
		t.Fatalf("%d %v", st, m)
	}
}

func TestPlacements_NegativeRAL(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	for _, v := range []string{`"-1.00"`, `-1`, `"10.001"`, `"1e30"`, `0`, `"0.00"`} {
		body := r.placementBaseAt("2026-01-10") + `,"role":"Developer","ral":` + v + `}`
		if st, m := e.do(t, "POST", "/placements", body); st != 422 || errCode(m) != "validation_failed" {
			t.Errorf("ral %s: %d %v", v, st, m)
		}
	}
	// RAL is now required on create.
	missing := r.placementBaseAt("2026-05-05") + `,"role":"Developer"}`
	if st, m := e.do(t, "POST", "/placements", missing); st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("missing ral: %d %v", st, m)
	}
	body := r.placementBaseAt("2026-01-10") + `,"role":"Developer","ral":30000.5}`
	st, p := e.do(t, "POST", "/placements", body)
	if st != 201 || p["ral"] != "30000.50" {
		t.Fatalf("%d %v", st, p)
	}
	// A present RAL on update must still be > 0; null/omitted clears it.
	update := r.placementBaseAt("2026-01-10") + `,"role":"Developer","ral":0}`
	if st, m := e.do(t, "PUT", "/placements/"+p["id"].(string), update); st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("put zero ral: %d %v", st, m)
	}
	cleared := r.placementBaseAt("2026-01-10") + `,"role":"Developer"}`
	st, p = e.do(t, "PUT", "/placements/"+p["id"].(string), cleared)
	if st != 200 {
		t.Fatalf("put clear ral: %d %v", st, p)
	}
	if v, ok := p["ral"]; !ok || v != nil {
		t.Fatalf("null ral: %v", p)
	}
}

func TestPlacements_CreateRoleRequiredAndBlank(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	noRole := r.placementBaseAt("2026-01-10") + `,"ral":"1000"}`
	if st, m := e.do(t, "POST", "/placements", noRole); st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("missing role: %d %v", st, m)
	}
	for _, role := range []string{"   ", "", "x"} {
		body := r.placementBaseAt("2026-01-10") + fmt.Sprintf(`,"role":%q,"ral":"1000"}`, role)
		want := 422
		if role == "x" {
			want = 201
		}
		if st, m := e.do(t, "POST", "/placements", body); st != want {
			t.Errorf("role %q: %d %v", role, st, m)
		}
	}
	// Too long is 422.
	long := r.placementBaseAt("2026-03-01") + fmt.Sprintf(`,"role":%q,"ral":"1000"}`, strings.Repeat("x", 201))
	if st, m := e.do(t, "POST", "/placements", long); st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("long role: %d %v", st, m)
	}
}

func TestPlacements_RoleDuplicatesAndDifferentRoles(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	st, p := e.do(t, "POST", "/placements", r.placementRoleAt("2026-01-10", " Developer ", ""))
	if st != 201 || p["role"] != "Developer" {
		t.Fatalf("create %d %v", st, p)
	}
	// Same pair, different role and different signed_at -> 201.
	if st, m := e.do(t, "POST", "/placements", r.placementRoleAt("2026-02-10", "Lead", "")); st != 201 {
		t.Fatalf("different role %d %v", st, m)
	}
	// Same pair, same role with case/whitespace differences -> 409 duplicate.
	for _, role := range []string{"developer", "  DEVELOPER  "} {
		st, m := e.do(t, "POST", "/placements", r.placementRoleAt("2026-03-10", role, ""))
		if st != 409 || errCode(m) != "duplicate" {
			t.Fatalf("dup role %q: %d %v", role, st, m)
		}
	}
	// PUT changed role to an existing one -> 409; excluding itself is fine.
	st, lead := e.do(t, "POST", "/placements", r.placementRoleAt("2026-04-10", "Analyst", ""))
	if st != 201 {
		t.Fatalf("analyst %d %v", st, lead)
	}
	id := lead["id"].(string)
	st, m := e.do(t, "PUT", "/placements/"+id, r.placementRoleAt("2026-04-10", "developer", ""))
	if st != 409 || errCode(m) != "duplicate" {
		t.Fatalf("put dup role: %d %v", st, m)
	}
	st, m = e.do(t, "PUT", "/placements/"+id, r.placementRoleAt("2026-04-10", "Analyst", ""))
	if st != 200 || m["role"] != "Analyst" {
		t.Fatalf("put same role: %d %v", st, m)
	}
	// PUT with blank role is 422.
	blank := r.placementRoleAt("2026-04-10", "   ", "")
	if st, m := e.do(t, "PUT", "/placements/"+id, blank); st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("put blank role: %d %v", st, m)
	}
	// PUT omitting role keeps the stored one.
	noRole := r.placementBaseAt("2026-04-10") + `,"ral":"1000"}`
	st, m = e.do(t, "PUT", "/placements/"+id, noRole)
	if st != 200 || m["role"] != "Analyst" {
		t.Fatalf("put keep role: %d %v", st, m)
	}
}

func TestPlacements_EffectiveRoleFallback(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	if st, m := e.do(t, "PUT", "/candidates/"+r.candidate, `{"first_name":"Ada","last_name":"Lovelace","main_role":"Engineer"}`); st != 200 {
		t.Fatalf("candidate main_role %d %v", st, m)
	}
	var id string
	if err := e.db.SQL.QueryRow(`INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, fee_percentage)
		VALUES ($1,$2,$3,'2026-01-10',10) RETURNING id`, r.client, r.candidate, r.am).Scan(&id); err != nil {
		t.Fatal(err)
	}
	st, g := e.do(t, "GET", "/placements/"+id, "")
	if st != 200 || g["role"] != "Engineer" {
		t.Fatalf("fallback role %d %v", st, g)
	}
	// The duplicate check sees the effective role too.
	st, m := e.do(t, "POST", "/placements", r.placementRoleAt("2026-02-10", " engineer ", ""))
	if st != 409 || errCode(m) != "duplicate" {
		t.Fatalf("fallback dup %d %v", st, m)
	}
}

func TestCandidates_MainRoleRoundTripAndPlacementFallback(t *testing.T) {
	e := setup(t)
	st, c := e.do(t, "POST", "/candidates", `{"first_name":"Grace","last_name":"Hopper","main_role":"Rear Admiral"}`)
	if st != 201 || c["main_role"] != "Rear Admiral" {
		t.Fatalf("create candidate %d %v", st, c)
	}
	if _, old := c["role"]; old {
		t.Fatalf("candidate response still carries role: %v", c)
	}
	id := c["id"].(string)
	st, g := e.do(t, "GET", "/candidates/"+id, "")
	if st != 200 || g["main_role"] != "Rear Admiral" {
		t.Fatalf("get candidate %d %v", st, g)
	}
	_, cl := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"10"}`)
	_, am := e.do(t, "POST", "/account-managers", `{"name":"Mario"}`)
	var pid string
	if err := e.db.SQL.QueryRow(`INSERT INTO placements
		(client_id, candidate_id, account_manager_id, signed_at, fee_percentage)
		VALUES ($1,$2,$3,'2026-01-10',10) RETURNING id`, cl["id"], id, am["id"]).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	st, p := e.do(t, "GET", "/placements/"+pid, "")
	if st != 200 || p["role"] != "Rear Admiral" {
		t.Fatalf("effective role fallback %d %v", st, p)
	}
}

func TestPlacements_ResponseNames(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	st, p := e.do(t, "POST", "/placements", r.placement(""))
	if st != 201 || p["client_name"] != "Acme" || p["candidate_name"] != "Ada Lovelace" ||
		p["account_manager_name"] != "Mario" || p["role"] != "Developer" {
		t.Fatalf("create names %d %v", st, p)
	}
	id := p["id"].(string)
	_, g := e.do(t, "GET", "/placements/"+id, "")
	if g["client_name"] != "Acme" || g["candidate_name"] != "Ada Lovelace" ||
		g["account_manager_name"] != "Mario" || g["role"] != "Developer" {
		t.Fatalf("get names %v", g)
	}
	_, l := e.do(t, "GET", "/placements?client_id="+r.client, "")
	item := l["items"].([]any)[0].(map[string]any)
	if item["client_name"] != "Acme" || item["candidate_name"] != "Ada Lovelace" ||
		item["account_manager_name"] != "Mario" {
		t.Fatalf("list names %v", item)
	}
	st, u := e.do(t, "PUT", "/placements/"+id, r.placementRoleAt("2026-01-10", "Lead", ""))
	if st != 200 || u["client_name"] != "Acme" || u["candidate_name"] != "Ada Lovelace" ||
		u["account_manager_name"] != "Mario" || u["role"] != "Lead" {
		t.Fatalf("put names %d %v", st, u)
	}
}

func TestPlacements_UnbilledFilter(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	_, billed := e.do(t, "POST", "/placements", r.placementRoleAt("2026-01-01", "Dev", `,"start_date":"2020-01-01"`))
	_, free := e.do(t, "POST", "/placements", r.placementRoleAt("2026-01-02", "Lead", `,"start_date":"2020-01-01"`))
	_, future := e.do(t, "POST", "/placements", r.placementRoleAt("2026-01-03", "Manager", `,"start_date":"2999-01-01"`))
	_, unknown := e.do(t, "POST", "/placements", r.placementRoleAt("2026-01-04", "Unknown start", ``))
	var invID string
	if err := e.db.SQL.QueryRow(`INSERT INTO invoices (client_id, kind) VALUES ($1,'placement') RETURNING id`, r.client).Scan(&invID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SQL.Exec(`INSERT INTO invoice_charges (invoice_id, placement_id, description, amount)
		VALUES ($1,$2,'fee',100)`, invID, billed["id"]); err != nil {
		t.Fatal(err)
	}
	_, l := e.do(t, "GET", "/placements?unbilled=true", "")
	items := l["items"].([]any)
	if l["total"].(float64) != 2 || len(items) != 2 {
		t.Fatalf("unbilled %v (free %v, unknown %v, future %v, billed %v)", l, free, unknown, future, billed)
	}
	ids := map[string]bool{}
	for _, it := range items {
		ids[it.(map[string]any)["id"].(string)] = true
	}
	if !ids[free["id"].(string)] || !ids[unknown["id"].(string)] {
		t.Fatalf("unbilled items %v", items)
	}
	_, l = e.do(t, "GET", "/placements?unbilled=false", "")
	if l["total"].(float64) != 4 {
		t.Fatalf("not unbilled %v", l)
	}
	// Combines with the other filters and total respects it.
	_, l = e.do(t, "GET", "/placements?unbilled=true&client_id="+r.client, "")
	if l["total"].(float64) != 2 {
		t.Fatalf("unbilled+client %v", l)
	}
	_, l = e.do(t, "GET", "/placements?unbilled=true&candidate_id=0198a000-0000-7000-8000-000000000000", "")
	if l["total"].(float64) != 0 {
		t.Fatalf("unbilled+candidate %v", l)
	}
	if st, m := e.do(t, "GET", "/placements?unbilled=maybe", ""); st != 400 {
		t.Fatalf("bad unbilled %d %v", st, m)
	}
}

func TestPlacements_UnknownReferenceIs422(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	body := fmt.Sprintf(`{"client_id":"0198a000-0000-7000-8000-000000000000","candidate_id":"%s","account_manager_id":"%s","signed_at":"2026-01-10","role":"Developer","ral":"1000"}`, r.candidate, r.am)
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
	// Active means signed and not ended: the start date is ignored, because it
	// is often unknown (imported rows) or still ahead.
	for _, p := range []string{
		r.placementRoleAt("2020-01-01", "Started", `,"start_date":"2020-01-01"`),                       // active
		r.placementRoleAt("2020-01-02", "Start unknown", ``),                                           // active: no start date
		r.placementRoleAt("2020-01-03", "Starts later", `,"start_date":"2999-01-01"`),                  // active: assigned, not started yet
		r.placementRoleAt("2020-01-04", "Open ended", `,"start_date":"2020-02-01"`),                    // active: no end date
		r.placementRoleAt("2019-01-01", "Ended", `,"start_date":"2019-02-01","end_date":"2020-02-01"`), // not active: end expired
		r.placementRoleAt("2999-01-01", "Not signed yet", ``),                                          // not active: signed in the future
	} {
		if st, m := e.do(t, "POST", "/placements", p); st != 201 {
			t.Fatalf("create %d %v", st, m)
		}
	}
	_, l := e.do(t, "GET", "/placements?client_id="+r.client, "")
	if l["total"].(float64) != 6 {
		t.Fatalf("client filter %v", l)
	}
	_, l = e.do(t, "GET", "/placements?active=true&client_id="+r.client, "")
	if l["total"].(float64) != 4 || len(l["items"].([]any)) != 4 {
		t.Fatalf("active %v", l)
	}
	for _, it := range l["items"].([]any) {
		switch it.(map[string]any)["role"] {
		case "Ended", "Not signed yet":
			t.Fatalf("not active but listed: %v", it)
		}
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
