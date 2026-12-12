package repository

import (
	"context"
	"encoding/json"
	"time"

	"gyver/internal/db"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/shopspring/decimal"
)

// InvoiceCharge is a row of invoice_charges.
type InvoiceCharge struct {
	ID             uuid.UUID       `db:"id" json:"id"`
	InvoiceID      uuid.UUID       `db:"invoice_id" json:"invoice_id"`
	PlacementID    *uuid.UUID      `db:"placement_id" json:"placement_id"`
	SubscriptionID *uuid.UUID      `db:"subscription_id" json:"subscription_id"`
	Description    string          `db:"description" json:"description"`
	Amount         decimal.Decimal `db:"amount" json:"amount"`
	CreatedAt      time.Time       `db:"created_at" json:"created_at"`
	UpdatedAt      time.Time       `db:"updated_at" json:"updated_at"`
}

// MarshalJSON renders the amount with 2 decimals.
func (c InvoiceCharge) MarshalJSON() ([]byte, error) {
	type plain InvoiceCharge
	return json.Marshal(struct {
		plain
		Amount string `json:"amount"`
	}{plain(c), c.Amount.StringFixed(2)})
}

// Invoice is a row of invoices plus the SUM of its charges. Charges is loaded
// only by Get. ImportJobID is set on invoices recorded as already issued by an
// import; deleting the import sets it to NULL.
type Invoice struct {
	ID            uuid.UUID                 `db:"id" json:"id"`
	ClientID      uuid.UUID                 `db:"client_id" json:"client_id"`
	Number        *string                   `db:"number" json:"number"`
	Kind          string                    `db:"kind" json:"kind"`
	Status        string                    `db:"status" json:"status"`
	PeriodStart   *time.Time                `db:"period_start" json:"period_start"`
	PeriodEnd     *time.Time                `db:"period_end" json:"period_end"`
	PONumber      *string                   `db:"po_number" json:"po_number"`
	MissingFields db.JSONB[json.RawMessage] `db:"missing_fields" json:"missing_fields"`
	IssuedAt      *time.Time                `db:"issued_at" json:"issued_at"`
	Notes         *string                   `db:"notes" json:"notes"`
	AuditReason   *string                   `db:"audit_reason" json:"audit_reason"`
	ImportJobID   *uuid.UUID                `db:"import_job_id" json:"import_job_id"`
	CreatedAt     time.Time                 `db:"created_at" json:"created_at"`
	UpdatedAt     time.Time                 `db:"updated_at" json:"updated_at"`
	Total         decimal.Decimal           `db:"total" json:"total"`
	Charges       []InvoiceCharge           `db:"-" json:"charges"`
}

// MarshalJSON renders dates, the total (2 decimals) and the charges (Get only).
func (i Invoice) MarshalJSON() ([]byte, error) {
	type plain Invoice
	mf := i.MissingFields.V
	if len(mf) == 0 {
		mf = json.RawMessage("[]")
	}
	var charges *[]InvoiceCharge
	if i.Charges != nil {
		charges = &i.Charges
	}
	return json.Marshal(struct {
		plain
		PeriodStart   *string          `json:"period_start"`
		PeriodEnd     *string          `json:"period_end"`
		MissingFields json.RawMessage  `json:"missing_fields"`
		Total         string           `json:"total"`
		Charges       *[]InvoiceCharge `json:"charges,omitempty"`
	}{plain(i), fmtDate(i.PeriodStart), fmtDate(i.PeriodEnd), mf, i.Total.StringFixed(2), charges})
}

// InvoicePatch is the only editable subset of an invoice. Nil fields are left
// unchanged; an empty string clears the field. AuditReason is mandatory.
type InvoicePatch struct {
	Notes       *string `json:"notes" validate:"omitempty,max=5000"`
	PONumber    *string `json:"po_number" validate:"omitempty,max=200"`
	AuditReason string  `json:"audit_reason" validate:"required,max=1000"`
}

// Normalize trims text fields.
func (p *InvoicePatch) Normalize() {
	p.AuditReason = trim(p.AuditReason)
	if p.Notes != nil {
		s := trim(*p.Notes)
		p.Notes = &s
	}
	if p.PONumber != nil {
		s := trim(*p.PONumber)
		p.PONumber = &s
	}
}

// InvoiceFilter filters invoice lists.
type InvoiceFilter struct {
	ClientID *uuid.UUID
	Status   string // "" = any
}

// ValidInvoiceStatus reports whether s is an invoice_status value.
func ValidInvoiceStatus(s string) bool {
	return s == "blocked" || s == "ready_for_review" || s == "issued"
}

const invoiceWithTotal = `(SELECT i.*, COALESCE((SELECT sum(c.amount) FROM invoice_charges c WHERE c.invoice_id = i.id), 0) AS total
	FROM invoices i) inv`

// Invoices is the invoices repository.
type Invoices struct{}

func (Invoices) List(ctx context.Context, b dbx.Builder, f InvoiceFilter, p Page) (List[Invoice], error) {
	var st any
	if f.Status != "" {
		st = f.Status
	}
	return list[Invoice](ctx, b, invoiceWithTotal,
		"({:client}::uuid IS NULL OR client_id = {:client}::uuid) AND ({:st}::text IS NULL OR status::text = {:st}::text)",
		"created_at DESC, id", dbx.Params{"client": optUUID(f.ClientID), "st": st}, p)
}

// Get returns the invoice with its charges and their SUM as Total.
func (Invoices) Get(ctx context.Context, b dbx.Builder, id uuid.UUID) (*Invoice, error) {
	inv, err := one[Invoice](ctx, b, "SELECT * FROM "+invoiceWithTotal+" WHERE id = {:id}", dbx.Params{"id": id})
	if err != nil {
		return nil, err
	}
	inv.Charges = []InvoiceCharge{}
	err = b.NewQuery("SELECT * FROM invoice_charges WHERE invoice_id = {:id} ORDER BY created_at, id").
		WithContext(ctx).Bind(dbx.Params{"id": id}).All(&inv.Charges)
	if err != nil {
		return nil, err
	}
	return inv, nil
}

// Patch updates notes/po_number and records the audit reason, returning the
// fresh invoice. Run it in a transaction so the read-back is consistent.
func (r Invoices) Patch(ctx context.Context, b dbx.Builder, id uuid.UUID, in InvoicePatch) (*Invoice, error) {
	var notes, po any
	if in.Notes != nil {
		notes = *in.Notes
	}
	if in.PONumber != nil {
		po = *in.PONumber
	}
	res, err := b.NewQuery(`UPDATE invoices SET
		notes = CASE WHEN {:set_notes} THEN NULLIF({:notes}::text, '') ELSE notes END,
		po_number = CASE WHEN {:set_po} THEN NULLIF({:po}::text, '') ELSE po_number END,
		audit_reason = {:reason}, updated_at = now() WHERE id = {:id}`).
		WithContext(ctx).Bind(dbx.Params{"id": id, "notes": notes, "po": po, "reason": in.AuditReason,
		"set_notes": in.Notes != nil, "set_po": in.PONumber != nil}).Execute()
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return nil, ErrNotFound
	}
	return r.Get(ctx, b, id)
}
