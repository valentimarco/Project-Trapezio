package handlers_test

import (
	"fmt"
	"strings"
	"testing"
)

func TestSettings_RoundTripAndValidation(t *testing.T) {
	e := setup(t)
	st, g := e.do(t, "GET", "/settings", "")
	if st != 200 || g["agency_name"] != nil || g["agency_email"] != nil ||
		g["agency_address"] != nil || g["agency_vat_number"] != nil ||
		g["logo_data_url"] != nil || g["updated_at"] != nil {
		t.Fatalf("empty settings %d %v", st, g)
	}

	st, m := e.do(t, "PUT", "/settings", `{"agency_name":"  Gyver Recruiting  ","agency_email":" Fatture@Agency.Example ","agency_address":"   ","agency_vat_number":" IT123 ","logo_data_url":"data:image/png;base64,AAAA"}`)
	if st != 200 || m["agency_name"] != "Gyver Recruiting" || m["agency_email"] != "Fatture@Agency.Example" ||
		m["agency_address"] != nil || m["agency_vat_number"] != "IT123" ||
		m["logo_data_url"] != "data:image/png;base64,AAAA" || m["updated_at"] == nil {
		t.Fatalf("put settings %d %v", st, m)
	}
	_, g = e.do(t, "GET", "/settings", "")
	if g["agency_name"] != "Gyver Recruiting" || g["agency_vat_number"] != "IT123" {
		t.Fatalf("get saved %v", g)
	}

	caseBad := []struct {
		body string
		want int
	}{
		{`{"agency_email":"a@b.it"}`, 422},
		{`{"agency_name":"A"}`, 422},
		{`{"agency_name":"A","agency_email":"nope"}`, 422},
		{`{"agency_name":"` + strings.Repeat("x", 201) + `","agency_email":"a@b.it"}`, 422},
		{`{"agency_name":"A","agency_email":"a@b.it","agency_vat_number":"` + strings.Repeat("x", 51) + `"}`, 422},
		{`{"agency_name":"A","agency_email":"a@b.it","agency_address":"` + strings.Repeat("x", 1001) + `"}`, 422},
		{`{"agency_name":"A","agency_email":"a@b.it","logo_data_url":"` + strings.Repeat("x", 1500001) + `"}`, 422},
		{`{"agency_name":"A","agency_email":"a@b.it","unknown":1}`, 400},
	}
	for i, tc := range caseBad {
		st, m := e.do(t, "PUT", "/settings", tc.body)
		if st != tc.want {
			t.Errorf("case %d: %d %v", i, st, m)
		}
		if tc.want == 422 && errCode(m) != "validation_failed" {
			t.Errorf("case %d code %v", i, m)
		}
	}
}

func TestRuleTypes_List(t *testing.T) {
	e := setup(t)
	st, m := e.do(t, "GET", "/rule-types", "")
	if st != 200 {
		t.Fatalf("%d %v", st, m)
	}
	items := m["items"].([]any)
	if len(items) != 5 {
		t.Fatalf("items %v", items)
	}
	wantOrder := []string{"courtesy_copies", "require_external_id", "payment_terms", "billing_date", "require_po"}
	for i, item := range items {
		it := item.(map[string]any)
		if it["type"] != wantOrder[i] {
			t.Fatalf("order %d: %v", i, it)
		}
		if i == 1 {
			if it["max_per_client"].(float64) != 3 || it["phase"] != "before_ready" {
				t.Fatalf("require_external_id %v", it)
			}
		} else if it["max_per_client"].(float64) != 1 {
			t.Fatalf("max %v", it)
		}
		if it["label"] == "" || it["description"] == "" {
			t.Fatalf("missing label/description %v", it)
		}
	}
}

func TestClientRules_GetPut(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")

	st, rs := e.do(t, "GET", "/clients/"+r.client+"/rules", "")
	if st != 200 || rs["client_id"] != r.client || rs["configured"] != false ||
		rs["template_id"] != nil || rs["updated_at"] != nil {
		t.Fatalf("unconfigured %d %v", st, rs)
	}
	if rules, ok := rs["rules"].([]any); !ok || len(rules) != 0 {
		t.Fatalf("rules %v", rs["rules"])
	}
	if st, _ := e.do(t, "GET", "/clients/0198a000-0000-7000-8000-000000000000/rules", ""); st != 404 {
		t.Fatalf("unknown client GET %d", st)
	}

	// unknown template / validation / unknown client
	st, m := e.do(t, "PUT", "/clients/"+r.client+"/rules",
		`{"template_id":"0198a000-0000-7000-8000-000000000000","rules":[]}`)
	if st != 422 || errCode(m) != "invalid_reference" {
		t.Fatalf("unknown template %d %v", st, m)
	}
	st, m = e.do(t, "PUT", "/clients/0198a000-0000-7000-8000-000000000000/rules", `{"rules":[]}`)
	if st != 404 || errCode(m) != "not_found" {
		t.Fatalf("unknown client PUT %d %v", st, m)
	}

	for _, tc := range []string{
		`{"rules":[{"type":"bogus"}]}`,
		`{"rules":[{"type":"payment_terms","days":30},{"type":"payment_terms","days":28}]}`,
		`{"rules":[{"type":"courtesy_copies","emails":[]}]}`,
		`{"rules":[{"type":"courtesy_copies","emails":["nope"]}]}`,
		`{"rules":[{"type":"courtesy_copies","emails":["a@b.it"]},{"type":"courtesy_copies","emails":["c@d.it"]}]}`,
		`{"rules":[{"type":"require_external_id","key":"Bad-Key","label":"x"}]}`,
		`{"rules":[{"type":"payment_terms","days":29}]}`,
		`{"rules":[{"type":"billing_date","anchor":"bogus","offset_days":0}]}`,
		`{"rules":[{"type":"billing_date","anchor":"start_date","offset_days":366}]}`,
		`{"rules":null}`,
		`{}`,
	} {
		st, m := e.do(t, "PUT", "/clients/"+r.client+"/rules", tc)
		if st != 422 || errCode(m) != "validation_failed" {
			t.Errorf("bad rules %s: %d %v", tc, st, m)
		}
	}
	// max_per_client 3 for require_external_id passes, 4 fails
	four := `{"rules":[{"type":"require_external_id","key":"k1","label":"a"},{"type":"require_external_id","key":"k2","label":"b"},{"type":"require_external_id","key":"k3","label":"c"},{"type":"require_external_id","key":"k4","label":"d"}]}`
	if st, m := e.do(t, "PUT", "/clients/"+r.client+"/rules", four); st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("four external ids %d %v", st, m)
	}

	given := "0198a000-0000-7000-8000-0000000000aa"
	body := fmt.Sprintf(`{"template_id":null,"rules":[
		{"id":%q,"type":"billing_date","anchor":"start_date","offset_days":15},
		{"type":"require_external_id","key":"crm_id","label":"CRM id"},
		{"type":"payment_terms","days":30},
		{"type":"courtesy_copies","emails":[" amministrazione@beta.example "]},
		{"type":"require_po"}
	]}`, given)
	st, rs = e.do(t, "PUT", "/clients/"+r.client+"/rules", body)
	if st != 200 || rs["configured"] != true || rs["template_id"] != nil || rs["updated_at"] == nil {
		t.Fatalf("put rules %d %v", st, rs)
	}
	rules := rs["rules"].([]any)
	if len(rules) != 5 {
		t.Fatalf("saved rules %v", rules)
	}
	first := rules[0].(map[string]any)
	if first["id"] != given || first["type"] != "billing_date" || first["anchor"] != "start_date" || first["offset_days"].(float64) != 15 {
		t.Fatalf("first rule %v", first)
	}
	second := rules[1].(map[string]any)
	if second["id"] == "" || second["id"] == nil || second["key"] != "crm_id" || second["label"] != "CRM id" {
		t.Fatalf("second rule %v", second)
	}
	if _, hasEmails := first["emails"]; hasEmails {
		t.Fatalf("billing_date leaked emails: %v", first)
	}
	if rules[3].(map[string]any)["emails"].([]any)[0] != "amministrazione@beta.example" {
		t.Fatalf("emails %v", rules[3])
	}
	// GET returns the persisted set.
	_, got := e.do(t, "GET", "/clients/"+r.client+"/rules", "")
	if got["configured"] != true || len(got["rules"].([]any)) != 5 {
		t.Fatalf("get saved rules %v", got)
	}
	// Empty list is a valid configuration.
	st, rs = e.do(t, "PUT", "/clients/"+r.client+"/rules", `{"rules":[]}`)
	if st != 200 || rs["configured"] != true || len(rs["rules"].([]any)) != 0 {
		t.Fatalf("empty rules %d %v", st, rs)
	}
}

func TestTemplates_CRUDAndValidation(t *testing.T) {
	e := setup(t)
	st, t1 := e.do(t, "POST", "/invoice-templates", `{"name":" Standard ","body_html":"<p>Hello</p>","fields":[{"key":"crm_id","label":"CRM id","input":"text","required":true}]}`)
	if st != 201 || t1["name"] != "Standard" || t1["is_default"] != true ||
		t1["clients_count"].(float64) != 0 || len(t1["fields"].([]any)) != 1 {
		t.Fatalf("create first %d %v", st, t1)
	}
	id1 := t1["id"].(string)

	// validation errors
	badBodies := []struct {
		body string
		want int
	}{
		{`{"name":"","body_html":"<p>x</p>","fields":[]}`, 422},
		{`{"name":"X","fields":[]}`, 422},
		{`{"name":"X","body_html":"<p>x</p>"}`, 422},
		{`{"name":"X","body_html":"<p>x</p>","fields":null}`, 422},
		{`{"name":"` + strings.Repeat("x", 201) + `","body_html":"<p>x</p>","fields":[]}`, 422},
		{`{"name":"X","body_html":"` + strings.Repeat("x", 2000001) + `","fields":[]}`, 422},
		{`{"name":"X","body_html":"<p>x</p>","fields":[{"key":"Bad","label":"Bad","input":"text","required":false}]}`, 422},
		{`{"name":"X","body_html":"<p>x</p>","fields":[{"key":"a","label":"A","input":"text","required":false},{"key":"a","label":"B","input":"text","required":false}]}`, 422},
		{`{"name":"X","body_html":"<p>x</p>","fields":[{"key":"a","label":"","input":"text","required":false}]}`, 422},
		{`{"name":"X","body_html":"<p>x</p>","fields":[{"key":"a","label":"A","input":"bogus","required":false}]}`, 422},
		{`{"name":"X","body_html":"<p>x</p>","fields":[{"key":"a","label":"A","input":"text"}]}`, 422},
		{`{"name":"X","body_html":"<p>x</p>","fields":[{"key":"a","label":"A","input":"text","required":false,"extra":1}]}`, 422},
		{`{"name":"X","body_html":"<p>x</p>","fields":[],"nope":1}`, 400},
	}
	for i, tc := range badBodies {
		st, m := e.do(t, "POST", "/invoice-templates", tc.body)
		if st != tc.want {
			t.Errorf("bad template %d: %d %v", i, st, m)
		}
	}

	// invalid update leaves the template untouched
	st, m := e.do(t, "PUT", "/invoice-templates/"+id1, `{"name":"X","body_html":"<p>x</p>","fields":[{"key":"Bad","label":"B","input":"text","required":false}]}`)
	if st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("bad put %d %v", st, m)
	}
	_, g1 := e.do(t, "GET", "/invoice-templates/"+id1, "")
	if g1["name"] != "Standard" || len(g1["fields"].([]any)) != 1 {
		t.Fatalf("touched after invalid update: %v", g1)
	}

	// second is not default unless asked
	st, t2 := e.do(t, "POST", "/invoice-templates", `{"name":"Compact","body_html":"<p>B</p>","fields":[]}`)
	if st != 201 || t2["is_default"] != false {
		t.Fatalf("second %d %v", st, t2)
	}
	id2 := t2["id"].(string)

	// switching default clears the old one
	st, t2 = e.do(t, "PUT", "/invoice-templates/"+id2, `{"name":"Compact","body_html":"<p>B</p>","fields":[],"is_default":true}`)
	if st != 200 || t2["is_default"] != true {
		t.Fatalf("make default %d %v", st, t2)
	}
	_, g1 = e.do(t, "GET", "/invoice-templates/"+id1, "")
	if g1["is_default"] != false {
		t.Fatalf("old default still default: %v", g1)
	}
	// omitted is_default keeps the stored flag
	_, g1 = e.do(t, "PUT", "/invoice-templates/"+id1, `{"name":"Standard 2","body_html":"<p>Hello</p>","fields":[]}`)
	if g1["is_default"] != false || g1["name"] != "Standard 2" {
		t.Fatalf("omitted default %v", g1)
	}
	// un-setting the default directly is rejected
	st, m = e.do(t, "PUT", "/invoice-templates/"+id2, `{"name":"Compact","body_html":"<p>B</p>","fields":[],"is_default":false}`)
	if st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("unset default %d %v", st, m)
	}

	// list is paged
	_, list := e.do(t, "GET", "/invoice-templates?limit=1", "")
	if list["total"].(float64) != 2 || len(list["items"].([]any)) != 1 {
		t.Fatalf("list %v", list)
	}

	// deleting the default is 409 in_use
	if st, m := e.do(t, "DELETE", "/invoice-templates/"+id2, ""); st != 409 || errCode(m) != "in_use" {
		t.Fatalf("delete default %d %v", st, m)
	}
	// a template used by a client rule set is 409 in_use
	r := e.mkRefs(t, "10")
	st, m = e.do(t, "PUT", "/clients/"+r.client+"/rules", fmt.Sprintf(`{"template_id":%q,"rules":[]}`, id1))
	if st != 200 || m["template_id"] != id1 {
		t.Fatalf("rules template %d %v", st, m)
	}
	if st, m := e.do(t, "DELETE", "/invoice-templates/"+id1, ""); st != 409 || errCode(m) != "in_use" {
		t.Fatalf("delete used %d %v", st, m)
	}

	// unused non-default deletes fine
	st, t3 := e.do(t, "POST", "/invoice-templates", `{"name":"Spare","body_html":"<p>C</p>","fields":[]}`)
	if st != 201 {
		t.Fatalf("spare %d %v", st, t3)
	}
	id3 := t3["id"].(string)
	if st, _ := e.do(t, "DELETE", "/invoice-templates/"+id3, ""); st != 204 {
		t.Fatalf("delete spare %d", st)
	}
	if st, m := e.do(t, "GET", "/invoice-templates/"+id3, ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("get deleted %d %v", st, m)
	}
	if st, _ := e.do(t, "PUT", "/invoice-templates/0198a000-0000-7000-8000-000000000000", `{"name":"X","body_html":"<p>x</p>","fields":[]}`); st != 404 {
		t.Fatalf("put unknown %d", st)
	}
	if st, _ := e.do(t, "DELETE", "/invoice-templates/0198a000-0000-7000-8000-000000000000", ""); st != 404 {
		t.Fatalf("delete unknown %d", st)
	}
}

func TestTemplates_ClientsCount(t *testing.T) {
	e := setup(t)
	_, c1 := e.do(t, "POST", "/clients", `{"name":"C1","fee_percentage":"10"}`)
	_, c2 := e.do(t, "POST", "/clients", `{"name":"C2","fee_percentage":"10"}`)
	_, c3 := e.do(t, "POST", "/clients", `{"name":"C3","fee_percentage":"10"}`)
	_, def := e.do(t, "POST", "/invoice-templates", `{"name":"Default","body_html":"<p>D</p>","fields":[]}`)
	_, other := e.do(t, "POST", "/invoice-templates", `{"name":"Other","body_html":"<p>O</p>","fields":[]}`)
	defID := def["id"].(string)
	otherID := other["id"].(string)

	// c2 configured with default template (null); c3 explicitly uses other
	e.do(t, "PUT", "/clients/"+c2["id"].(string)+"/rules", `{"rules":[]}`)
	e.do(t, "PUT", "/clients/"+c3["id"].(string)+"/rules", fmt.Sprintf(`{"template_id":%q,"rules":[]}`, otherID))
	_ = c1

	_, gDef := e.do(t, "GET", "/invoice-templates/"+defID, "")
	if gDef["clients_count"].(float64) != 2 {
		t.Fatalf("default count %v (want 2: unconfigured + null template)", gDef["clients_count"])
	}
	_, gOther := e.do(t, "GET", "/invoice-templates/"+otherID, "")
	if gOther["clients_count"].(float64) != 1 {
		t.Fatalf("other count %v", gOther["clients_count"])
	}
	_, list := e.do(t, "GET", "/invoice-templates", "")
	for _, it := range list["items"].([]any) {
		tm := it.(map[string]any)
		if tm["id"] == defID && tm["clients_count"].(float64) != 2 {
			t.Fatalf("list default count %v", tm)
		}
		if tm["id"] == otherID && tm["clients_count"].(float64) != 1 {
			t.Fatalf("list other count %v", tm)
		}
	}
}

func TestTemplateCatalog(t *testing.T) {
	e := setup(t)
	st, m := e.do(t, "GET", "/invoice-templates/catalog", "")
	if st != 200 {
		t.Fatalf("%d %v", st, m)
	}
	items := m["items"].([]any)
	if len(items) != 10 {
		t.Fatalf("catalog %v", items)
	}
	first := items[0].(map[string]any)
	if first["key"] != "agency.name" || first["sample"] != "Gyver Recruiting" || first["group"] != "agency" || first["kind"] != "field" {
		t.Fatalf("first %v", first)
	}
	foundCharges := false
	for _, it := range items {
		c := it.(map[string]any)
		if c["key"] == "charges" && c["kind"] == "block" {
			foundCharges = true
		}
	}
	if !foundCharges {
		t.Fatalf("no charges block: %v", items)
	}
}

func TestClientRulesSaveReevaluatesOpenInvoices(t *testing.T) {
	e := setup(t)
	mkDefaultTemplate(t, e)
	_, c := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"15"}`)
	client := c["id"].(string)
	invID := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status)
		VALUES ($1,'manual','blocked') RETURNING id`, client)
	// With no rules configured the open invoice is blocked (client_setup missing).
	st, m := e.do(t, "PUT", "/clients/"+client+"/rules", `{"rules":[]}`)
	if st != 200 {
		t.Fatalf("save rules %d %v", st, m)
	}
	var status, missing string
	if err := e.db.SQL.QueryRow(`SELECT status::text, missing::text FROM invoices WHERE id = $1`, invID).
		Scan(&status, &missing); err != nil {
		t.Fatal(err)
	}
	if status != "ready_for_review" || missing != "[]" {
		t.Fatalf("invoice after rules save: status=%s missing=%s, want ready_for_review []", status, missing)
	}
}

func TestTemplateDelete_OpenInvoiceInUse(t *testing.T) {
	e := setup(t)
	if st, m := e.do(t, "POST", "/invoice-templates",
		`{"name":"Default","body_html":"<p>d</p>","fields":[]}`); st != 201 {
		t.Fatalf("default template %d %v", st, m)
	}
	st, other := e.do(t, "POST", "/invoice-templates",
		`{"name":"Other","body_html":"<p>o</p>","fields":[]}`)
	if st != 201 {
		t.Fatalf("other template %d %v", st, other)
	}
	otherID := other["id"].(string)
	_, c := e.do(t, "POST", "/clients", `{"name":"Acme","fee_percentage":"10"}`)
	client := c["id"].(string)
	invID := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status, template_id)
		VALUES ($1,'manual','blocked',$2) RETURNING id`, client, otherID)

	st, m := e.do(t, "DELETE", "/invoice-templates/"+otherID, "")
	if st != 409 || errCode(m) != "in_use" {
		t.Fatalf("delete template in use by open invoice: %d %v", st, m)
	}
	details, _ := m["error"].(map[string]any)["details"].([]any)
	found := false
	for _, raw := range details {
		d := raw.(map[string]any)
		if d["resource"] == "invoices" && d["count"].(float64) == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("in_use details = %v, want invoices count 1", details)
	}
	// Once the invoice is no longer open the guard does not block it.
	sqlExec(t, e, `UPDATE invoices SET status = 'paid', template_id = NULL WHERE id = $1`, invID)
	if st, m := e.do(t, "DELETE", "/invoice-templates/"+otherID, ""); st != 204 {
		t.Fatalf("delete after invoice closed: %d %v", st, m)
	}
}

func TestTemplatePreview_SampleAndInvoiceID(t *testing.T) {
	e := setup(t)
	st, m := e.do(t, "POST", "/invoice-templates/preview",
		`{"body_html":"<p><span data-field=\"client.name\"></span> <span data-field=\"fields.crm_id\"></span> <span data-field=\"unknown.key\"></span></p><div data-block=\"charges\"></div>","fields":[{"key":"crm_id","label":"CRM id","input":"text","required":true}]}`)
	if st != 200 {
		t.Fatalf("preview %d %v", st, m)
	}
	html, _ := m["html"].(string)
	if !strings.Contains(html, "Acme S.p.A.") || !strings.Contains(html, "[CRM id]") ||
		!strings.Contains(html, `<span data-field="unknown.key"></span>`) ||
		!strings.Contains(html, "Sample line") || !strings.Contains(html, "€ 1.000,00") ||
		strings.Contains(html, `data-block="charges"`) {
		t.Fatalf("preview html %q", html)
	}
	if st, m := e.do(t, "POST", "/invoice-templates/preview", `{"fields":[]}`); st != 422 || errCode(m) != "validation_failed" {
		t.Fatalf("missing body %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoice-templates/preview", `{"body_html":"<p>x</p>","unknown":1}`); st != 400 {
		t.Fatalf("unknown field %d %v", st, m)
	}
	st, m = e.do(t, "POST", "/invoice-templates/preview", `{"body_html":"<p>x</p>","invoice_id":"0198a000-0000-7000-8000-000000000000"}`)
	if st != 404 || errCode(m) != "not_found" {
		t.Fatalf("preview with unknown invoice %d %v", st, m)
	}
}

func TestClients_DecorationAndRulesMissing(t *testing.T) {
	e := setup(t)
	_, a := e.do(t, "POST", "/clients", `{"name":"Alpha","fee_percentage":"10"}`)
	_, b := e.do(t, "POST", "/clients", `{"name":"Beta","fee_percentage":"10"}`)
	aID, bID := a["id"].(string), b["id"].(string)

	st, ga := e.do(t, "GET", "/clients/"+aID, "")
	if st != 200 || ga["rules_configured"] != false || ga["template_id"] != nil || ga["created_by_import_id"] != nil {
		t.Fatalf("decorated initial %d %v", st, ga)
	}
	_, l := e.do(t, "GET", "/clients", "")
	if l["total"].(float64) != 2 {
		t.Fatalf("list %v", l)
	}
	for _, it := range l["items"].([]any) {
		c := it.(map[string]any)
		if c["rules_configured"] != false || c["template_id"] != nil || c["created_by_import_id"] != nil {
			t.Fatalf("list decoration %v", c)
		}
	}

	_, tpl := e.do(t, "POST", "/invoice-templates", `{"name":"T","body_html":"<p>x</p>","fields":[]}`)
	tplID := tpl["id"].(string)
	st, rs := e.do(t, "PUT", "/clients/"+aID+"/rules", fmt.Sprintf(`{"template_id":%q,"rules":[]}`, tplID))
	if st != 200 || rs["configured"] != true {
		t.Fatalf("configure %d %v", st, rs)
	}
	_, ga = e.do(t, "GET", "/clients/"+aID, "")
	if ga["rules_configured"] != true || ga["template_id"] != tplID {
		t.Fatalf("decorated configured %v", ga)
	}
	_, gb := e.do(t, "GET", "/clients/"+bID, "")
	if gb["rules_configured"] != false || gb["template_id"] != nil {
		t.Fatalf("decorated unconfigured %v", gb)
	}

	_, l = e.do(t, "GET", "/clients?rules_missing=true", "")
	if l["total"].(float64) != 1 || l["items"].([]any)[0].(map[string]any)["id"] != bID {
		t.Fatalf("rules_missing %v", l)
	}
	_, l = e.do(t, "GET", "/clients?rules_missing=false", "")
	if l["total"].(float64) != 2 {
		t.Fatalf("rules_missing=false %v", l)
	}
	if st, _ := e.do(t, "GET", "/clients?rules_missing=maybe", ""); st != 400 {
		t.Fatalf("bad rules_missing %d", st)
	}

	// created_by_import_id derives from the import's create match for the client.
	var jid string
	if err := e.db.SQL.QueryRow(`INSERT INTO import_jobs (file_name, file_ext, file_size, upload_id, storage_key, status)
		VALUES ('f.xlsx','xlsx',1,'u-'||gen_random_uuid()::text,'k','completed') RETURNING id`).Scan(&jid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SQL.Exec(`INSERT INTO import_matches
		(import_job_id, entity, source_key, source_display, variants, row_count, decision, matched_id)
		VALUES ($1,'client','alpha','Alpha',ARRAY['alpha'],1,'create',$2)`, jid, aID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SQL.Exec(`INSERT INTO import_matches
		(import_job_id, entity, source_key, source_display, variants, row_count, decision, matched_id)
		VALUES ($1,'client','beta','Beta',ARRAY['beta'],1,'link',$2)`, jid, bID); err != nil {
		t.Fatal(err)
	}
	_, ga = e.do(t, "GET", "/clients/"+aID, "")
	if ga["created_by_import_id"] != jid {
		t.Fatalf("created_by_import_id %v want %s", ga["created_by_import_id"], jid)
	}
	_, gb = e.do(t, "GET", "/clients/"+bID, "")
	if gb["created_by_import_id"] != nil {
		t.Fatalf("linked client created_by_import_id %v", gb["created_by_import_id"])
	}
}
