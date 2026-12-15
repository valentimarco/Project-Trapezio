package handlers_test

import (
	"fmt"
	"strings"
	"testing"
)

func TestInvoiceCharges_AddUpdateDeleteReset(t *testing.T) {
	e := setup(t)
	mkDefaultTemplate(t, e)
	r := e.mkRefs(t, "15")
	if st, m := e.do(t, "PUT", "/clients/"+r.client+"/rules", `{"rules":[]}`); st != 200 {
		t.Fatalf("rules %d %v", st, m)
	}
	pl := mkPlacementRow(t, e, r.client, r.candidate, r.am, "Developer", 20000)
	st, inv := e.do(t, "POST", "/invoices", fmt.Sprintf(`{"client_id":%q,"placement_ids":[%q]}`, r.client, pl))
	if st != 201 || inv["status"] != "ready_for_review" || inv["total"] != "3000.00" || inv["kind"] != "placement" {
		t.Fatalf("create invoice %d %v", st, inv)
	}
	invID := inv["id"].(string)
	placementChargeID := findCharge(inv, "placement_id", pl)["id"].(string)

	st, inv = e.do(t, "POST", "/invoices/"+invID+"/charges",
		`{"description":"  Extra work  ","amount":"150.50","audit_reason":" approved "}`)
	if st != 201 || inv["total"] != "3150.50" || inv["kind"] != "placement" ||
		len(inv["charges"].([]any)) != 2 {
		t.Fatalf("add manual %d %v", st, inv)
	}
	manual := findCharge(inv, "description", "Extra work")
	if manual == nil || manual["source"] != "manual" || manual["placement_id"] != nil ||
		manual["subscription_id"] != nil || manual["overridden"] != false ||
		manual["amount"] != "150.50" || manual["audit_reason"] != "approved" ||
		manual["calculation"] != nil {
		t.Fatalf("manual charge = %v", manual)
	}
	manualID := manual["id"].(string)

	// Zero is a valid amount; the contract only requires a decimal.
	st, inv = e.do(t, "POST", "/invoices/"+invID+"/charges",
		`{"description":"Free","amount":0,"audit_reason":"comp"}`)
	if st != 201 || inv["total"] != "3150.50" || len(inv["charges"].([]any)) != 3 {
		t.Fatalf("add zero %d %v", st, inv)
	}

	badBodies := []struct {
		body  string
		field string
	}{
		{`{"amount":"1","audit_reason":"x"}`, "description"},
		{fmt.Sprintf(`{"description":%q,"amount":"1","audit_reason":"x"}`, strings.Repeat("x", 501)), "description"},
		{`{"description":"x","audit_reason":"y"}`, "amount"},
		{`{"description":"x","amount":"-1","audit_reason":"y"}`, "amount"},
		{`{"description":"x","amount":"10.001","audit_reason":"y"}`, "amount"},
		{`{"description":"x","amount":"1","audit_reason":"   "}`, "audit_reason"},
		{`{"description":"x","amount":"1"}`, "audit_reason"},
	}
	for _, tc := range badBodies {
		st, m := e.do(t, "POST", "/invoices/"+invID+"/charges", tc.body)
		if st != 422 || errCode(m) != "validation_failed" || firstFieldError(m) != tc.field {
			t.Errorf("bad body %s: %d %v", tc.body, st, m)
		}
	}
	for _, body := range []string{
		`{"description":"x","amount":"abc","audit_reason":"y"}`,
		`{"description":"x","amount":"1","audit_reason":"y","bogus":1}`,
	} {
		if st, m := e.do(t, "POST", "/invoices/"+invID+"/charges", body); st != 400 {
			t.Errorf("invalid body %s: %d %v", body, st, m)
		}
	}
	if st, m := e.do(t, "POST", "/invoices/0198a000-0000-7000-8000-000000000000/charges",
		`{"description":"x","amount":"1","audit_reason":"y"}`); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("add unknown invoice %d %v", st, m)
	}

	// Editing a manual line updates it without overriding it.
	st, inv = e.do(t, "PUT", "/invoices/"+invID+"/charges/"+manualID,
		`{"description":"Edited","amount":"200.25","audit_reason":"fix"}`)
	if st != 200 || inv["total"] != "3200.25" {
		t.Fatalf("update manual %d %v", st, inv)
	}
	manual = findCharge(inv, "id", manualID)
	if manual == nil || manual["description"] != "Edited" || manual["amount"] != "200.25" ||
		manual["audit_reason"] != "fix" || manual["overridden"] != false {
		t.Fatalf("manual after update = %v", manual)
	}

	// Editing a computed line overrides it and survives recalculation.
	st, inv = e.do(t, "PUT", "/invoices/"+invID+"/charges/"+placementChargeID,
		`{"description":"Negotiated fee","amount":"4000","audit_reason":"deal"}`)
	if st != 200 || inv["total"] != "4200.25" {
		t.Fatalf("update computed %d %v", st, inv)
	}
	pc := findCharge(inv, "id", placementChargeID)
	if pc == nil || pc["overridden"] != true || pc["description"] != "Negotiated fee" ||
		pc["amount"] != "4000.00" || pc["audit_reason"] != "deal" {
		t.Fatalf("computed after update = %v", pc)
	}
	sqlExec(t, e, `UPDATE placements SET ral = 50000 WHERE id = $1`, pl)
	if st, m := e.do(t, "PUT", "/clients/"+r.client+"/rules", `{"rules":[]}`); st != 200 {
		t.Fatalf("recalc rules %d %v", st, m)
	}
	st, inv = e.do(t, "GET", "/invoices/"+invID, "")
	pc = findCharge(inv, "id", placementChargeID)
	if st != 200 || pc == nil || pc["overridden"] != true || pc["description"] != "Negotiated fee" ||
		pc["amount"] != "4000.00" || pc["audit_reason"] != "deal" || inv["total"] != "4200.25" {
		t.Fatalf("override after recalc %d %v", st, inv)
	}

	// Reset restores the computed line.
	st, inv = e.do(t, "POST", "/invoices/"+invID+"/charges/"+placementChargeID+"/reset", "")
	if st != 200 || inv["total"] != "7700.25" {
		t.Fatalf("reset %d %v", st, inv)
	}
	pc = findCharge(inv, "id", placementChargeID)
	calc, _ := pc["calculation"].(map[string]any)
	if pc == nil || pc["overridden"] != false || pc["description"] != "Success fee · Ada Lovelace" ||
		pc["amount"] != "7500.00" || pc["audit_reason"] != nil ||
		calc == nil || calc["text"] != "RAL 50000.00 × 15.00% = 7500.00" {
		t.Fatalf("computed after reset = %v", pc)
	}
	if st, m := e.do(t, "POST", "/invoices/"+invID+"/charges/"+placementChargeID+"/reset", ""); st != 409 || errCode(m) != "wrong_state" {
		t.Fatalf("reset again %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices/"+invID+"/charges/"+manualID+"/reset", ""); st != 409 || errCode(m) != "wrong_state" {
		t.Fatalf("reset manual %d %v", st, m)
	}
	if st, m := e.do(t, "POST", "/invoices/"+invID+"/charges/0198a000-0000-7000-8000-000000000000/reset", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("reset unknown %d %v", st, m)
	}
	st, other := e.do(t, "POST", "/invoices", fmt.Sprintf(`{"client_id":%q}`, r.client))
	if st != 201 {
		t.Fatalf("other invoice %d %v", st, other)
	}
	st, other = e.do(t, "POST", "/invoices/"+other["id"].(string)+"/charges",
		`{"description":"Other","amount":"1","audit_reason":"x"}`)
	if st != 201 {
		t.Fatalf("other charge %d %v", st, other)
	}
	otherChargeID := findCharge(other, "description", "Other")["id"].(string)
	if st, m := e.do(t, "POST", "/invoices/"+invID+"/charges/"+otherChargeID+"/reset", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("reset other invoice charge %d %v", st, m)
	}
	if st, m := e.do(t, "PUT", "/invoices/"+invID+"/charges/"+otherChargeID,
		`{"description":"x","amount":"1","audit_reason":"y"}`); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("update other invoice charge %d %v", st, m)
	}
	if st, m := e.do(t, "PUT", "/invoices/"+invID+"/charges/not-a-uuid",
		`{"description":"x","amount":"1","audit_reason":"y"}`); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("update bad charge id %d %v", st, m)
	}

	// Delete: audit_reason is required; computed lines are rejected; manual lines go.
	if st, m := e.do(t, "DELETE", "/invoices/"+invID+"/charges/"+manualID, ""); st != 400 {
		t.Fatalf("delete no reason %d %v", st, m)
	}
	if st, m := e.do(t, "DELETE", "/invoices/"+invID+"/charges/"+manualID+"?audit_reason=%20%20", ""); st != 400 {
		t.Fatalf("delete blank reason %d %v", st, m)
	}
	if st, m := e.do(t, "DELETE", "/invoices/"+invID+"/charges/"+manualID+"?audit_reason="+strings.Repeat("x", 1001), ""); st != 422 || errCode(m) != "validation_failed" || firstFieldError(m) != "audit_reason" {
		t.Fatalf("delete long reason %d %v", st, m)
	}
	if st, m := e.do(t, "DELETE", "/invoices/"+invID+"/charges/"+placementChargeID+"?audit_reason=x", ""); st != 409 || errCode(m) != "wrong_state" {
		t.Fatalf("delete computed %d %v", st, m)
	}
	st, inv = e.do(t, "DELETE", "/invoices/"+invID+"/charges/"+manualID+"?audit_reason=line+removed", "")
	if st != 200 || inv["total"] != "7500.00" || inv["audit_reason"] != "line removed" ||
		len(inv["charges"].([]any)) != 2 || findCharge(inv, "id", manualID) != nil {
		t.Fatalf("delete manual %d %v", st, inv)
	}
	if st, m := e.do(t, "DELETE", "/invoices/"+invID+"/charges/"+manualID+"?audit_reason=x", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("delete again %d %v", st, m)
	}
	if st, m := e.do(t, "DELETE", "/invoices/"+invID+"/charges/"+otherChargeID+"?audit_reason=x", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("delete other invoice charge %d %v", st, m)
	}
	if st, m := e.do(t, "DELETE", "/invoices/0198a000-0000-7000-8000-000000000000/charges/"+manualID+"?audit_reason=x", ""); st != 404 || errCode(m) != "not_found" {
		t.Fatalf("delete unknown invoice %d %v", st, m)
	}
}

func TestInvoiceCharges_WrongStates(t *testing.T) {
	e := setup(t)
	r := e.mkRefs(t, "10")
	for _, status := range []string{"issued", "paid"} {
		id := sqlInsertID(t, e, `INSERT INTO invoices (client_id, kind, status)
			VALUES ($1,'manual',$2::invoice_status) RETURNING id`, r.client, status)
		manualID := sqlInsertID(t, e, `INSERT INTO invoice_charges
			(invoice_id, source, description, amount) VALUES ($1,'manual','line',10) RETURNING id`, id)
		computedID := sqlInsertID(t, e, `INSERT INTO invoice_charges
			(invoice_id, source, description, amount, overridden)
			VALUES ($1,'placement','computed',10,true) RETURNING id`, id)

		if st, m := e.do(t, "POST", "/invoices/"+id+"/charges",
			`{"description":"x","amount":"1","audit_reason":"y"}`); st != 409 || errCode(m) != "wrong_state" {
			t.Fatalf("add on %s %d %v", status, st, m)
		}
		if st, m := e.do(t, "PUT", "/invoices/"+id+"/charges/"+manualID,
			`{"description":"x","amount":"1","audit_reason":"y"}`); st != 409 || errCode(m) != "wrong_state" {
			t.Fatalf("update on %s %d %v", status, st, m)
		}
		if st, m := e.do(t, "DELETE", "/invoices/"+id+"/charges/"+manualID+"?audit_reason=x", ""); st != 409 || errCode(m) != "wrong_state" {
			t.Fatalf("delete on %s %d %v", status, st, m)
		}
		if st, m := e.do(t, "POST", "/invoices/"+id+"/charges/"+computedID+"/reset", ""); st != 409 || errCode(m) != "wrong_state" {
			t.Fatalf("reset on %s %d %v", status, st, m)
		}
	}
}
