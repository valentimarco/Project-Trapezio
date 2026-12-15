package repository

import (
	"context"
	"errors"
	"testing"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

type chargeFixture struct {
	db          *db.DB
	ctx         context.Context
	clientID    uuid.UUID
	placementID uuid.UUID
	subID       uuid.UUID
	invoiceID   uuid.UUID
}

func newChargeFixture(t *testing.T) chargeFixture {
	t.Helper()
	d := dbtest.New(t)
	f := chargeFixture{
		db: d, ctx: context.Background(),
		clientID: uuid.New(), placementID: uuid.New(), subID: uuid.New(), invoiceID: uuid.New(),
	}
	candidateID, amID := uuid.New(), uuid.New()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.SQL.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO clients (id, name, fee_percentage) VALUES ($1, 'Acme', 15)`, f.clientID)
	exec(`INSERT INTO client_rule_sets (client_id) VALUES ($1)`, f.clientID)
	exec(`INSERT INTO candidates (id, first_name, last_name) VALUES ($1, 'Ada', 'Lovelace')`, candidateID)
	exec(`INSERT INTO account_managers (id, name) VALUES ($1, 'Mario')`, amID)
	exec(`INSERT INTO placements
		(id, client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
		VALUES ($1, $2, $3, $4, '2026-01-01', '2026-01-05', 20000, 15, 'Developer')`,
		f.placementID, f.clientID, candidateID, amID)
	exec(`INSERT INTO subscriptions (id, client_id, amount, renewal_day, started_at)
		VALUES ($1, $2, 500, 5, '2026-01-01')`, f.subID, f.clientID)
	exec(`INSERT INTO invoices (id, client_id, kind, status)
		VALUES ($1, $2, 'placement', 'blocked')`, f.invoiceID, f.clientID)
	return f
}

func (f chargeFixture) insertInvoice(t *testing.T, status string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := f.db.SQL.Exec(`INSERT INTO invoices (id, client_id, kind, status)
		VALUES ($1, $2, 'manual', $3::invoice_status)`, id, f.clientID, status); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f chargeFixture) insertCharge(t *testing.T, invoiceID uuid.UUID, source, desc, amount string, overridden bool) uuid.UUID {
	t.Helper()
	id := uuid.New()
	var placementID, subID any
	switch source {
	case "placement":
		placementID = f.placementID
	case "subscription":
		subID = f.subID
	}
	if _, err := f.db.SQL.Exec(`INSERT INTO invoice_charges
		(id, invoice_id, placement_id, subscription_id, source, description, amount, overridden)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		id, invoiceID, placementID, subID, source, desc, amount, overridden); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f chargeFixture) insertPlacementCharge(t *testing.T, invoiceID uuid.UUID, desc, amount string, overridden bool) uuid.UUID {
	t.Helper()
	candidateID, amID, placementID, id := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO candidates (id, first_name, last_name) VALUES ($1, 'Grace', 'Hopper')`, []any{candidateID}},
		{`INSERT INTO account_managers (id, name) VALUES ($1, 'Luigi')`, []any{amID}},
		{`INSERT INTO placements (id, client_id, candidate_id, account_manager_id, signed_at, start_date, ral, fee_percentage, role)
			VALUES ($1, $2, $3, $4, '2026-02-01', '2026-02-05', 20000, 15, 'Developer')`, []any{placementID, f.clientID, candidateID, amID}},
		{`INSERT INTO invoice_charges (id, invoice_id, placement_id, source, description, amount, overridden)
			VALUES ($1, $2, $3, 'placement', $4, $5, $6)`, []any{id, invoiceID, placementID, desc, amount, overridden}},
	} {
		if _, err := f.db.SQL.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func chargeIn(t *testing.T, desc, amount, reason string) ChargeInput {
	t.Helper()
	d, err := decimal.NewFromString(amount)
	if err != nil {
		t.Fatal(err)
	}
	return ChargeInput{Description: &desc, Amount: &d, AuditReason: reason}
}

func findCharge(inv *Invoice, id uuid.UUID) *InvoiceCharge {
	for i := range inv.Charges {
		if inv.Charges[i].ID == id {
			return &inv.Charges[i]
		}
	}
	return nil
}

func TestInvoices_AddCharge(t *testing.T) {
	f := newChargeFixture(t)
	r := Invoices{}
	inv, err := r.AddCharge(f.ctx, f.db.X, f.invoiceID, chargeIn(t, "Extra work", "150.25", "approved"))
	if err != nil {
		t.Fatal(err)
	}
	if inv.Kind != "manual" || inv.Status != "ready_for_review" || inv.Total.StringFixed(2) != "150.25" ||
		len(inv.Charges) != 1 {
		t.Fatalf("invoice = %+v", inv)
	}
	ch := inv.Charges[0]
	if ch.Source != "manual" || ch.PlacementID != nil || ch.SubscriptionID != nil ||
		ch.Overridden || ch.Description != "Extra work" || ch.Amount == nil ||
		ch.Amount.StringFixed(2) != "150.25" || ch.AuditReason == nil || *ch.AuditReason != "approved" {
		t.Fatalf("charge = %+v", ch)
	}
	inv, err = r.AddCharge(f.ctx, f.db.X, f.invoiceID, chargeIn(t, "Zero", "0", "free"))
	if err != nil {
		t.Fatal(err)
	}
	if inv.Total.StringFixed(2) != "150.25" || len(inv.Charges) != 2 {
		t.Fatalf("zero invoice = %+v", inv)
	}
	for _, status := range []string{"issued", "paid"} {
		id := f.insertInvoice(t, status)
		if _, err := r.AddCharge(f.ctx, f.db.X, id, chargeIn(t, "x", "1", "y")); !errors.Is(err, ErrWrongState) {
			t.Fatalf("add on %s: %v", status, err)
		}
	}
	if _, err := r.AddCharge(f.ctx, f.db.X, uuid.New(), chargeIn(t, "x", "1", "y")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("add unknown: %v", err)
	}
}

func TestInvoices_UpdateChargeOverrideAndReset(t *testing.T) {
	f := newChargeFixture(t)
	r := Invoices{}
	placementCharge := f.insertCharge(t, f.invoiceID, "placement", "Success fee · Ada Lovelace", "3000", false)
	manualCharge := f.insertCharge(t, f.invoiceID, "manual", "Old line", "10", false)

	inv, err := r.UpdateCharge(f.ctx, f.db.X, f.invoiceID, manualCharge, chargeIn(t, "New line", "20.50", "fixed"))
	if err != nil {
		t.Fatal(err)
	}
	ch := findCharge(inv, manualCharge)
	if ch == nil || ch.Overridden || ch.Description != "New line" || ch.Amount.StringFixed(2) != "20.50" ||
		ch.AuditReason == nil || *ch.AuditReason != "fixed" {
		t.Fatalf("manual after update = %+v", ch)
	}

	inv, err = r.UpdateCharge(f.ctx, f.db.X, f.invoiceID, placementCharge, chargeIn(t, "Negotiated", "4000", "deal"))
	if err != nil {
		t.Fatal(err)
	}
	ch = findCharge(inv, placementCharge)
	if ch == nil || !ch.Overridden || ch.Description != "Negotiated" || ch.Amount.StringFixed(2) != "4000.00" ||
		ch.AuditReason == nil || *ch.AuditReason != "deal" || inv.Total.StringFixed(2) != "4020.50" {
		t.Fatalf("placement after update = %+v total=%s", ch, inv.Total)
	}

	if _, err := f.db.SQL.Exec(`UPDATE placements SET ral = 50000 WHERE id = $1`, f.placementID); err != nil {
		t.Fatal(err)
	}
	if err := r.Recalculate(f.ctx, f.db.X, f.invoiceID); err != nil {
		t.Fatal(err)
	}
	inv, err = r.Get(f.ctx, f.db.X, f.invoiceID)
	if err != nil {
		t.Fatal(err)
	}
	ch = findCharge(inv, placementCharge)
	if ch == nil || !ch.Overridden || ch.Description != "Negotiated" || ch.Amount.StringFixed(2) != "4000.00" ||
		ch.AuditReason == nil || *ch.AuditReason != "deal" {
		t.Fatalf("override lost after recalc = %+v", ch)
	}

	inv, err = r.ResetCharge(f.ctx, f.db.X, f.invoiceID, placementCharge)
	if err != nil {
		t.Fatal(err)
	}
	ch = findCharge(inv, placementCharge)
	if ch == nil || ch.Overridden || ch.Description != "Success fee · Ada Lovelace" ||
		ch.Amount == nil || ch.Amount.StringFixed(2) != "7500.00" || ch.AuditReason != nil ||
		ch.Calculation == nil || ch.Calculation.Text != "RAL 50000.00 × 15.00% = 7500.00" ||
		inv.Total.StringFixed(2) != "7520.50" {
		t.Fatalf("placement after reset = %+v total=%s", ch, inv.Total)
	}
	if _, err := r.ResetCharge(f.ctx, f.db.X, f.invoiceID, placementCharge); !errors.Is(err, ErrWrongState) {
		t.Fatalf("reset not overridden: %v", err)
	}
	if _, err := f.db.SQL.Exec(`UPDATE invoice_charges SET overridden = true WHERE id = $1`, manualCharge); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ResetCharge(f.ctx, f.db.X, f.invoiceID, manualCharge); !errors.Is(err, ErrWrongState) {
		t.Fatalf("reset manual: %v", err)
	}
	if _, err := r.ResetCharge(f.ctx, f.db.X, f.invoiceID, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reset unknown: %v", err)
	}
	other := f.insertInvoice(t, "blocked")
	otherCharge := f.insertCharge(t, other, "manual", "other", "1", false)
	if _, err := r.ResetCharge(f.ctx, f.db.X, f.invoiceID, otherCharge); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reset other invoice charge: %v", err)
	}
	for _, status := range []string{"issued", "paid"} {
		id := f.insertInvoice(t, status)
		cid := f.insertPlacementCharge(t, id, "Success fee", "3000", true)
		if _, err := r.ResetCharge(f.ctx, f.db.X, id, cid); !errors.Is(err, ErrWrongState) {
			t.Fatalf("reset on %s: %v", status, err)
		}
		if _, err := r.UpdateCharge(f.ctx, f.db.X, id, cid, chargeIn(t, "x", "1", "y")); !errors.Is(err, ErrWrongState) {
			t.Fatalf("update on %s: %v", status, err)
		}
	}
}

func TestInvoices_SubscriptionOverrideAndReset(t *testing.T) {
	f := newChargeFixture(t)
	r := Invoices{}
	subCharge := f.insertCharge(t, f.invoiceID, "subscription", "Monthly subscription", "500", false)
	inv, err := r.UpdateCharge(f.ctx, f.db.X, f.invoiceID, subCharge, chargeIn(t, "Custom sub", "800", "discount"))
	if err != nil {
		t.Fatal(err)
	}
	ch := findCharge(inv, subCharge)
	if ch == nil || !ch.Overridden || ch.Description != "Custom sub" || ch.Amount.StringFixed(2) != "800.00" ||
		inv.Kind != "subscription" {
		t.Fatalf("sub after update = %+v invoice=%+v", ch, inv)
	}
	if _, err := f.db.SQL.Exec(`UPDATE subscriptions SET amount = 600 WHERE id = $1`, f.subID); err != nil {
		t.Fatal(err)
	}
	if err := r.Recalculate(f.ctx, f.db.X, f.invoiceID); err != nil {
		t.Fatal(err)
	}
	inv, err = r.Get(f.ctx, f.db.X, f.invoiceID)
	if err != nil {
		t.Fatal(err)
	}
	ch = findCharge(inv, subCharge)
	if ch == nil || !ch.Overridden || ch.Amount.StringFixed(2) != "800.00" || ch.Description != "Custom sub" {
		t.Fatalf("sub override lost = %+v", ch)
	}
	inv, err = r.ResetCharge(f.ctx, f.db.X, f.invoiceID, subCharge)
	if err != nil {
		t.Fatal(err)
	}
	ch = findCharge(inv, subCharge)
	if ch == nil || ch.Overridden || ch.Description != "Monthly subscription" ||
		ch.Amount.StringFixed(2) != "600.00" || ch.Calculation != nil || ch.AuditReason != nil ||
		inv.Total.StringFixed(2) != "600.00" {
		t.Fatalf("sub after reset = %+v total=%s", ch, inv.Total)
	}
}

func TestInvoices_DeleteCharge(t *testing.T) {
	f := newChargeFixture(t)
	r := Invoices{}
	placementCharge := f.insertCharge(t, f.invoiceID, "placement", "Success fee · Ada Lovelace", "3000", false)
	manualCharge := f.insertCharge(t, f.invoiceID, "manual", "Extra", "100", false)

	if _, err := r.DeleteCharge(f.ctx, f.db.X, f.invoiceID, placementCharge, "try"); !errors.Is(err, ErrWrongState) {
		t.Fatalf("delete computed: %v", err)
	}
	inv, err := r.DeleteCharge(f.ctx, f.db.X, f.invoiceID, manualCharge, "removed line")
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Charges) != 1 || inv.Total.StringFixed(2) != "3000.00" || inv.Kind != "placement" ||
		inv.AuditReason == nil || *inv.AuditReason != "removed line" {
		t.Fatalf("invoice after delete = %+v", inv)
	}
	if _, err := r.DeleteCharge(f.ctx, f.db.X, f.invoiceID, manualCharge, "again"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete again: %v", err)
	}
	if _, err := r.DeleteCharge(f.ctx, f.db.X, uuid.New(), manualCharge, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete unknown invoice: %v", err)
	}
	other := f.insertInvoice(t, "blocked")
	otherCharge := f.insertCharge(t, other, "manual", "other", "1", false)
	if _, err := r.DeleteCharge(f.ctx, f.db.X, f.invoiceID, otherCharge, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete other invoice charge: %v", err)
	}
	for _, status := range []string{"issued", "paid"} {
		id := f.insertInvoice(t, status)
		cid := f.insertCharge(t, id, "manual", "line", "1", false)
		if _, err := r.DeleteCharge(f.ctx, f.db.X, id, cid, "x"); !errors.Is(err, ErrWrongState) {
			t.Fatalf("delete on %s: %v", status, err)
		}
	}
}
