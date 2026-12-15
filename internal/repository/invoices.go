package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gyver/internal/db"
	"gyver/internal/http/validate"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
	"github.com/shopspring/decimal"
)

// ErrWrongState is returned when an invoice operation is not allowed for the
// invoice's current status.
var ErrWrongState = errors.New("store: invoice is in the wrong state")

// Calculation is declared in invoice_eval.go.

// InvoiceCharge is a row of invoice_charges plus the contract's computed
// calculation explanation.
type InvoiceCharge struct {
	ID             uuid.UUID        `db:"id"`
	InvoiceID      uuid.UUID        `db:"invoice_id"`
	PlacementID    *uuid.UUID       `db:"placement_id"`
	SubscriptionID *uuid.UUID       `db:"subscription_id"`
	Source         string           `db:"source"`
	Description    string           `db:"description"`
	Amount         *decimal.Decimal `db:"amount"`
	Calculation    *Calculation     `db:"calculation"`
	Overridden     bool             `db:"overridden"`
	AuditReason    *string          `db:"audit_reason"`
	CreatedAt      time.Time        `db:"created_at"`
	UpdatedAt      time.Time        `db:"updated_at"`
}

// MarshalJSON renders the nullable amount with 2 decimals and the contract's
// field names.
func (c InvoiceCharge) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		ID             uuid.UUID    `json:"id"`
		InvoiceID      uuid.UUID    `json:"invoice_id"`
		PlacementID    *uuid.UUID   `json:"placement_id"`
		SubscriptionID *uuid.UUID   `json:"subscription_id"`
		Source         string       `json:"source"`
		Description    string       `json:"description"`
		Amount         *string      `json:"amount"`
		Calculation    *Calculation `json:"calculation"`
		Overridden     bool         `json:"overridden"`
		AuditReason    *string      `json:"audit_reason"`
		CreatedAt      time.Time    `json:"created_at"`
		UpdatedAt      time.Time    `json:"updated_at"`
	}{
		ID: c.ID, InvoiceID: c.InvoiceID, PlacementID: c.PlacementID,
		SubscriptionID: c.SubscriptionID, Source: c.Source, Description: c.Description,
		Amount: fixed2(c.Amount), Calculation: c.Calculation, Overridden: c.Overridden,
		AuditReason: c.AuditReason, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	})
}

// Delivery is the contract's nested delivery object, built from the stored
// delivery_* columns.
type Delivery struct {
	Status      string     `json:"status"`
	To          *string    `json:"to"`
	CC          []string   `json:"cc"`
	AttemptedAt *time.Time `json:"attempted_at"`
	SentAt      *time.Time `json:"sent_at"`
	Error       *string    `json:"error"`
}

// Invoice is a row of invoices plus the joined client name, computed total,
// overdue flag and read-time rule checks.
type Invoice struct {
	ID                  uuid.UUID                   `db:"id"`
	ClientID            uuid.UUID                   `db:"client_id"`
	ClientName          string                      `db:"client_name"`
	Number              *string                     `db:"number"`
	Kind                string                      `db:"kind"`
	Status              string                      `db:"status"`
	BillingDate         *time.Time                  `db:"billing_date"`
	DueDate             *time.Time                  `db:"due_date"`
	PeriodStart         *time.Time                  `db:"period_start"`
	PeriodEnd           *time.Time                  `db:"period_end"`
	PONumber            *string                     `db:"po_number"`
	TemplateID          *uuid.UUID                  `db:"template_id"`
	Fields              db.JSONB[map[string]string] `db:"fields"`
	Missing             db.JSONB[[]MissingItem]     `db:"missing"`
	IssuedAt            *time.Time                  `db:"issued_at"`
	PaidAt              *time.Time                  `db:"paid_at"`
	Notes               *string                     `db:"notes"`
	AuditReason         *string                     `db:"audit_reason"`
	ImportJobID         *uuid.UUID                  `db:"import_job_id"`
	BillingRunID        *uuid.UUID                  `db:"billing_run_id"`
	CalculatedAt        *time.Time                  `db:"calculated_at"`
	DeliveryStatus      string                      `db:"delivery_status"`
	DeliveryTo          *string                     `db:"delivery_to"`
	DeliveryCC          []string                    `db:"delivery_cc"`
	DeliveryAttemptedAt *time.Time                  `db:"delivery_attempted_at"`
	DeliverySentAt      *time.Time                  `db:"delivery_sent_at"`
	DeliveryError       *string                     `db:"delivery_error"`
	PDFKey              *string                     `db:"pdf_key"`
	Overdue             bool                        `db:"overdue"`
	CreatedAt           time.Time                   `db:"created_at"`
	UpdatedAt           time.Time                   `db:"updated_at"`
	Total               decimal.Decimal             `db:"total"`
	RuleChecks          []RuleCheck                 `db:"-"`
	Charges             []InvoiceCharge             `db:"-"`
}

// MarshalJSON renders the exact contract shape (dates as YYYY-MM-DD,
// total with 2 decimals, nested delivery, charges only when loaded).
func (i Invoice) MarshalJSON() ([]byte, error) {
	fields := i.Fields.V
	if fields == nil {
		fields = map[string]string{}
	}
	missing := i.Missing.V
	if missing == nil {
		missing = []MissingItem{}
	}
	checks := i.RuleChecks
	if checks == nil {
		checks = []RuleCheck{}
	}
	cc := i.DeliveryCC
	if cc == nil {
		cc = []string{}
	}
	delivery := Delivery{
		Status: i.DeliveryStatus, To: i.DeliveryTo, CC: cc,
		AttemptedAt: i.DeliveryAttemptedAt, SentAt: i.DeliverySentAt,
		Error: i.DeliveryError,
	}
	var charges *[]InvoiceCharge
	if i.Charges != nil {
		charges = &i.Charges
	}
	return json.Marshal(struct {
		ID           uuid.UUID         `json:"id"`
		ClientID     uuid.UUID         `json:"client_id"`
		ClientName   string            `json:"client_name"`
		Number       *string           `json:"number"`
		Kind         string            `json:"kind"`
		Status       string            `json:"status"`
		BillingDate  *string           `json:"billing_date"`
		DueDate      *string           `json:"due_date"`
		PeriodStart  *string           `json:"period_start"`
		PeriodEnd    *string           `json:"period_end"`
		PONumber     *string           `json:"po_number"`
		TemplateID   *uuid.UUID        `json:"template_id"`
		Fields       map[string]string `json:"fields"`
		Missing      []MissingItem     `json:"missing"`
		RuleChecks   []RuleCheck       `json:"rule_checks"`
		Delivery     Delivery          `json:"delivery"`
		IssuedAt     *time.Time        `json:"issued_at"`
		PaidAt       *string           `json:"paid_at"`
		Overdue      bool              `json:"overdue"`
		Notes        *string           `json:"notes"`
		AuditReason  *string           `json:"audit_reason"`
		ImportJobID  *uuid.UUID        `json:"import_job_id"`
		BillingRunID *uuid.UUID        `json:"billing_run_id"`
		Total        string            `json:"total"`
		CalculatedAt *time.Time        `json:"calculated_at"`
		Charges      *[]InvoiceCharge  `json:"charges,omitempty"`
		CreatedAt    time.Time         `json:"created_at"`
		UpdatedAt    time.Time         `json:"updated_at"`
	}{
		ID: i.ID, ClientID: i.ClientID, ClientName: i.ClientName,
		Number: i.Number, Kind: i.Kind, Status: i.Status,
		BillingDate: fmtDate(i.BillingDate), DueDate: fmtDate(i.DueDate),
		PeriodStart: fmtDate(i.PeriodStart), PeriodEnd: fmtDate(i.PeriodEnd),
		PONumber: i.PONumber, TemplateID: i.TemplateID, Fields: fields,
		Missing: missing, RuleChecks: checks, Delivery: delivery,
		IssuedAt: i.IssuedAt, PaidAt: fmtDate(i.PaidAt), Overdue: i.Overdue,
		Notes: i.Notes, AuditReason: i.AuditReason, ImportJobID: i.ImportJobID,
		BillingRunID: i.BillingRunID, Total: i.Total.StringFixed(2),
		CalculatedAt: i.CalculatedAt, Charges: charges,
		CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt,
	})
}

// InvoiceFieldErrors carries field-level 422 errors from invoice mutations.
type InvoiceFieldErrors struct {
	Fields []validate.FieldError
}

func (e *InvoiceFieldErrors) Error() string { return "store: invoice validation failed" }

// ManualInvoiceInput is the body of POST /invoices.
type ManualInvoiceInput struct {
	ClientID            uuid.UUID   `json:"client_id" validate:"required"`
	BillingDate         *string     `json:"billing_date" validate:"omitempty,datetime=2006-01-02"`
	PlacementIDs        []uuid.UUID `json:"placement_ids"`
	IncludeSubscription bool        `json:"include_subscription"`
}

// InvoicePatch is the only editable subset of an invoice. Nil fields are left
// unchanged; an empty string clears the field. AuditReason is mandatory.
type InvoicePatch struct {
	Notes       *string `json:"notes" validate:"omitempty,max=5000"`
	PONumber    *string `json:"po_number" validate:"omitempty,max=200"`
	AuditReason string  `json:"audit_reason" validate:"required,max=1000"`
}

// ChargeInput is the body of POST /invoices/{id}/charges and
// PUT /invoices/{id}/charges/{chargeId}.
type ChargeInput struct {
	Description *string          `json:"description" validate:"required,max=500"`
	Amount      *decimal.Decimal `json:"amount" validate:"required,money"`
	AuditReason string           `json:"audit_reason" validate:"required,max=1000"`
}

// Normalize trims text fields.
func (in *ChargeInput) Normalize() {
	if in.Description != nil {
		d := trim(*in.Description)
		in.Description = &d
	}
	in.AuditReason = trim(in.AuditReason)
}

func (in ChargeInput) values() (string, decimal.Decimal) {
	desc := ""
	if in.Description != nil {
		desc = *in.Description
	}
	amount := decimal.Zero
	if in.Amount != nil {
		amount = *in.Amount
	}
	return desc, amount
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
	ClientID       *uuid.UUID
	Status         string // "" = any
	Overdue        *bool
	HasMissing     *bool
	DeliveryStatus string
	Q              string
}

// ValidInvoiceStatus reports whether s is an invoice_status value.
func ValidInvoiceStatus(s string) bool {
	return s == "blocked" || s == "ready_for_review" || s == "issued" || s == "paid"
}

// ValidDeliveryStatus reports whether s is a delivery status value.
func ValidDeliveryStatus(s string) bool {
	return s == "not_sent" || s == "queued" || s == "sent" || s == "failed"
}

const invoiceFrom = ` FROM invoices i JOIN clients cl ON cl.id = i.client_id`

const invoiceSelect = `SELECT i.*, cl.name AS client_name,
	(i.status = 'issued' AND i.due_date IS NOT NULL AND i.due_date < current_date) AS overdue,
	COALESCE((SELECT sum(c.amount) FROM invoice_charges c WHERE c.invoice_id = i.id), 0) AS total`

// Invoices is the invoices repository.
type Invoices struct{}

func (r Invoices) List(ctx context.Context, b dbx.Builder, f InvoiceFilter, p Page) (List[Invoice], error) {
	p = p.Normalize()
	out := List[Invoice]{Items: []Invoice{}}
	conds := []string{"true"}
	params := dbx.Params{"client": optUUID(f.ClientID)}
	if f.ClientID != nil {
		conds = append(conds, "i.client_id = {:client}::uuid")
	}
	if f.Status != "" {
		conds = append(conds, "i.status::text = {:st}::text")
		params["st"] = f.Status
	}
	if f.Overdue != nil {
		if *f.Overdue {
			conds = append(conds, "i.status = 'issued' AND i.due_date IS NOT NULL AND i.due_date < current_date")
		} else {
			conds = append(conds, "NOT (i.status = 'issued' AND i.due_date IS NOT NULL AND i.due_date < current_date)")
		}
	}
	if f.HasMissing != nil {
		if *f.HasMissing {
			conds = append(conds, "jsonb_array_length(i.missing) > 0")
		} else {
			conds = append(conds, "jsonb_array_length(i.missing) = 0")
		}
	}
	if f.DeliveryStatus != "" {
		conds = append(conds, "i.delivery_status = {:ds}::text")
		params["ds"] = f.DeliveryStatus
	}
	if f.Q != "" {
		conds = append(conds, "(cl.name ILIKE {:q} OR COALESCE(i.number, '') ILIKE {:q})")
		params["q"] = likePattern(f.Q)
	}
	where := strings.Join(conds, " AND ")
	if err := b.NewQuery("SELECT count(*)" + invoiceFrom + " WHERE " + where).
		WithContext(ctx).Bind(params).Row(&out.Total); err != nil {
		return out, err
	}
	bound := dbx.Params{"limit": p.Limit, "offset": p.Offset}
	for k, v := range params {
		bound[k] = v
	}
	order := `ORDER BY (i.status IN ('blocked', 'ready_for_review')) DESC,
		CASE WHEN i.status IN ('blocked', 'ready_for_review') THEN i.billing_date END ASC NULLS LAST,
		CASE WHEN i.status NOT IN ('blocked', 'ready_for_review') THEN i.created_at END DESC NULLS LAST,
		i.id`
	err := b.NewQuery(invoiceSelect + invoiceFrom + " WHERE " + where + " " + order +
		" LIMIT {:limit} OFFSET {:offset}").
		WithContext(ctx).Bind(bound).All(&out.Items)
	if out.Items == nil {
		out.Items = []Invoice{}
	}
	if err != nil {
		return out, err
	}
	for idx := range out.Items {
		charges, err := loadCharges(ctx, b, out.Items[idx].ID)
		if err != nil {
			return out, err
		}
		ev, _, err := r.evalWithPlacements(ctx, b, &out.Items[idx], charges)
		if err != nil {
			return out, err
		}
		out.Items[idx].Missing = db.JSONB[[]MissingItem]{V: ev.Missing}
		out.Items[idx].RuleChecks = ev.RuleChecks
	}
	return out, nil
}

func (r Invoices) getRaw(ctx context.Context, b dbx.Builder, id uuid.UUID) (*Invoice, error) {
	return one[Invoice](ctx, b, invoiceSelect+invoiceFrom+" WHERE i.id = {:id}", dbx.Params{"id": id})
}

func loadCharges(ctx context.Context, b dbx.Builder, invoiceID uuid.UUID) ([]InvoiceCharge, error) {
	charges := []InvoiceCharge{}
	err := b.NewQuery("SELECT * FROM invoice_charges WHERE invoice_id = {:id} ORDER BY created_at, id").
		WithContext(ctx).Bind(dbx.Params{"id": invoiceID}).All(&charges)
	if err != nil {
		return nil, err
	}
	return charges, nil
}

type evalPlacementRow struct {
	ID            uuid.UUID        `db:"id"`
	RAL           *decimal.Decimal `db:"ral"`
	FeePercentage decimal.Decimal  `db:"fee_percentage"`
	StartDate     *time.Time       `db:"start_date"`
	SignedAt      time.Time        `db:"signed_at"`
	CandidateName string           `db:"candidate_name"`
}

// TemplateForClient resolves the template an invoice for the client uses: the
// client rule set's template when set, else the default template (nil when
// neither exists).
func (r Invoices) TemplateForClient(ctx context.Context, b dbx.Builder, clientID uuid.UUID) (*InvoiceTemplate, error) {
	ruleSet, err := (RuleSets{}).Get(ctx, b, clientID)
	if err != nil {
		return nil, err
	}
	return r.resolveTemplate(ctx, b, nil, ruleSet.TemplateID)
}

func (r Invoices) resolveTemplate(ctx context.Context, b dbx.Builder, explicit, ruleTemplate *uuid.UUID) (*InvoiceTemplate, error) {
	id := explicit
	if id == nil {
		id = ruleTemplate
	}
	if id != nil {
		t, err := (Templates{}).Get(ctx, b, *id)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return t, err
	}
	t, err := one[InvoiceTemplate](ctx, b,
		"SELECT "+templateColumns+templateFrom+" WHERE t.is_default", dbx.Params{})
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return t, err
}

func (r Invoices) evalWithPlacements(ctx context.Context, b dbx.Builder, inv *Invoice, charges []InvoiceCharge) (EvalOutput, map[uuid.UUID]*EvalPlacement, error) {
	ruleSet, err := (RuleSets{}).Get(ctx, b, inv.ClientID)
	if err != nil {
		return EvalOutput{}, nil, err
	}
	tmpl, err := r.resolveTemplate(ctx, b, inv.TemplateID, ruleSet.TemplateID)
	if err != nil {
		return EvalOutput{}, nil, err
	}
	evalCharges := make([]EvalCharge, 0, len(charges))
	placements := map[uuid.UUID]*EvalPlacement{}
	for _, ch := range charges {
		ec := EvalCharge{Source: ch.Source}
		if ch.Source == "placement" && ch.PlacementID != nil {
			if p, ok := placements[*ch.PlacementID]; ok {
				ec.Placement = p
			} else {
				row, err := one[evalPlacementRow](ctx, b, `SELECT p.id, p.ral, p.fee_percentage, p.start_date, p.signed_at,
					ca.first_name || ' ' || ca.last_name AS candidate_name
					FROM placements p JOIN candidates ca ON ca.id = p.candidate_id WHERE p.id = {:id}`,
					dbx.Params{"id": *ch.PlacementID})
				if errors.Is(err, ErrNotFound) {
					// Defensive: a dangling placement cannot be evaluated.
					row = nil
				} else if err != nil {
					return EvalOutput{}, nil, err
				}
				if row != nil {
					p := &EvalPlacement{
						ID: row.ID, RAL: row.RAL, FeePercentage: row.FeePercentage,
						StartDate: row.StartDate, SignedAt: row.SignedAt,
						CandidateName: row.CandidateName,
					}
					placements[row.ID] = p
					ec.Placement = p
				}
			}
		}
		evalCharges = append(evalCharges, ec)
	}
	out := Evaluate(EvalInput{
		InvoiceID: inv.ID, ClientID: inv.ClientID, Status: inv.Status,
		PONumber: inv.PONumber, Fields: inv.Fields.V,
		BillingDate: inv.BillingDate, PeriodStart: inv.PeriodStart,
		IssuedAt: inv.IssuedAt, RuleSet: ruleSet, Template: tmpl,
		Charges: evalCharges, Today: time.Now().UTC(),
	})
	return out, placements, nil
}

// Get returns the invoice with its charges, total and read-time rule checks.
func (r Invoices) Get(ctx context.Context, b dbx.Builder, id uuid.UUID) (*Invoice, error) {
	inv, err := r.getRaw(ctx, b, id)
	if err != nil {
		return nil, err
	}
	inv.Charges, err = loadCharges(ctx, b, id)
	if err != nil {
		return nil, err
	}
	ev, _, err := r.evalWithPlacements(ctx, b, inv, inv.Charges)
	if err != nil {
		return nil, err
	}
	inv.Missing = db.JSONB[[]MissingItem]{V: ev.Missing}
	inv.RuleChecks = ev.RuleChecks
	return inv, nil
}

// Patch updates notes/po_number and records the audit reason. Changing
// po_number re-evaluates the invoice; the fresh invoice is returned.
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
	if in.PONumber != nil {
		if err := r.Recalculate(ctx, b, id); err != nil {
			return nil, err
		}
	}
	return r.Get(ctx, b, id)
}

// Delete removes an open invoice (blocked or ready_for_review); its charges
// cascade. Issued/paid invoices return ErrWrongState.
func (r Invoices) Delete(ctx context.Context, b dbx.Builder, id uuid.UUID) error {
	res, err := b.NewQuery(`DELETE FROM invoices
		WHERE id = {:id} AND status IN ('blocked', 'ready_for_review')`).
		WithContext(ctx).Bind(dbx.Params{"id": id}).Execute()
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		return nil
	}
	var status string
	err = b.NewQuery("SELECT status::text FROM invoices WHERE id = {:id}").
		WithContext(ctx).Bind(dbx.Params{"id": id}).Row(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return ErrWrongState
}

func kindForCharges(charges []InvoiceCharge) string {
	placements, subscriptions := false, false
	for _, ch := range charges {
		switch ch.Source {
		case "placement":
			placements = true
		case "subscription":
			subscriptions = true
		}
	}
	switch {
	case placements && subscriptions:
		return "both"
	case placements:
		return "placement"
	case subscriptions:
		return "subscription"
	}
	return "manual"
}

type placementLine struct {
	ID            uuid.UUID        `db:"id"`
	ClientID      uuid.UUID        `db:"client_id"`
	CandidateName string           `db:"candidate_name"`
	RAL           *decimal.Decimal `db:"ral"`
	FeePercentage decimal.Decimal  `db:"fee_percentage"`
}

func loadPlacementLine(ctx context.Context, b dbx.Builder, id uuid.UUID) (*placementLine, error) {
	return one[placementLine](ctx, b, `SELECT p.id, p.client_id, p.ral, p.fee_percentage,
		ca.first_name || ' ' || ca.last_name AS candidate_name
		FROM placements p JOIN candidates ca ON ca.id = p.candidate_id WHERE p.id = {:id}`,
		dbx.Params{"id": id})
}

// validationPlacementLines dedupes ids, checks they belong to the client and
// carry no invoice charge at all, and returns the lines to bill.
func validationPlacementLines(ctx context.Context, b dbx.Builder, clientID uuid.UUID, ids []uuid.UUID) ([]placementLine, []validate.FieldError, error) {
	seen := map[uuid.UUID]bool{}
	out := make([]placementLine, 0, len(ids))
	var ferrs []validate.FieldError
	for _, pid := range ids {
		if seen[pid] {
			continue
		}
		seen[pid] = true
		line, err := loadPlacementLine(ctx, b, pid)
		if errors.Is(err, ErrNotFound) {
			ferrs = append(ferrs, validate.FieldError{
				Field: "placement_ids", Rule: "invalid_reference",
				Message: fmt.Sprintf("Placement %s is not a placement of this client", pid),
			})
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if line.ClientID != clientID {
			ferrs = append(ferrs, validate.FieldError{
				Field: "placement_ids", Rule: "invalid_reference",
				Message: fmt.Sprintf("Placement %s is not a placement of this client", pid),
			})
			continue
		}
		var charged bool
		if err := b.NewQuery(`SELECT EXISTS (SELECT 1 FROM invoice_charges WHERE placement_id = {:id})`).
			WithContext(ctx).Bind(dbx.Params{"id": pid}).Row(&charged); err != nil {
			return nil, nil, err
		}
		if charged {
			ferrs = append(ferrs, validate.FieldError{
				Field: "placement_ids", Rule: "duplicate",
				Message: fmt.Sprintf("Placement %s is already on an invoice", pid),
			})
			continue
		}
		out = append(out, *line)
	}
	return out, ferrs, nil
}

func insertPlacementCharge(ctx context.Context, b dbx.Builder, invoiceID uuid.UUID, line placementLine) error {
	amount, calc := FeeAmount(line.RAL, line.FeePercentage)
	var amountArg, calcArg any
	if amount != nil {
		amountArg = *amount
	}
	if calc != nil {
		calcArg = *calc
	}
	_, err := b.NewQuery(`INSERT INTO invoice_charges
		(invoice_id, placement_id, source, description, amount, calculation)
		VALUES ({:inv}, {:pl}, 'placement', {:desc}, {:amount}, {:calc})`).
		WithContext(ctx).Bind(dbx.Params{
		"inv": invoiceID, "pl": line.ID,
		"desc":   "Success fee · " + line.CandidateName,
		"amount": amountArg, "calc": calcArg,
	}).Execute()
	return err
}

func insertSubscriptionCharge(ctx context.Context, b dbx.Builder, invoiceID, subscriptionID uuid.UUID, amount decimal.Decimal) error {
	_, err := b.NewQuery(`INSERT INTO invoice_charges
		(invoice_id, subscription_id, source, description, amount)
		VALUES ({:inv}, {:sub}, 'subscription', 'Monthly subscription', {:amount})`).
		WithContext(ctx).Bind(dbx.Params{"inv": invoiceID, "sub": subscriptionID, "amount": amount}).Execute()
	return err
}

// CreateManual creates an invoice by hand from the chosen placements and/or
// the client's active subscription, then recalculates it.
func (r Invoices) CreateManual(ctx context.Context, b dbx.Builder, in ManualInvoiceInput) (*Invoice, error) {
	var billing *time.Time
	if in.BillingDate != nil {
		t, err := time.Parse(dateLayout, *in.BillingDate)
		if err != nil {
			return nil, &InvoiceFieldErrors{Fields: []validate.FieldError{{
				Field: "billing_date", Rule: "datetime", Message: "must be a date formatted YYYY-MM-DD",
			}}}
		}
		billing = &t
	}
	var clientExists bool
	if err := b.NewQuery("SELECT EXISTS (SELECT 1 FROM clients WHERE id = {:id})").
		WithContext(ctx).Bind(dbx.Params{"id": in.ClientID}).Row(&clientExists); err != nil {
		return nil, err
	}
	if !clientExists {
		return nil, &RefError{Field: "client_id"}
	}
	placements, ferrs, err := validationPlacementLines(ctx, b, in.ClientID, in.PlacementIDs)
	if err != nil {
		return nil, err
	}
	var sub *Subscription
	if in.IncludeSubscription {
		s, err := one[Subscription](ctx, b, `SELECT * FROM subscriptions
			WHERE client_id = {:client} AND status = 'active'
			ORDER BY started_at DESC, id LIMIT 1`, dbx.Params{"client": in.ClientID})
		switch {
		case errors.Is(err, ErrNotFound):
			ferrs = append(ferrs, validate.FieldError{
				Field: "include_subscription", Rule: "not_found",
				Message: "The client has no active subscription",
			})
		case err != nil:
			return nil, err
		default:
			sub = s
		}
	}
	if len(ferrs) > 0 {
		return nil, &InvoiceFieldErrors{Fields: ferrs}
	}
	tmpl, err := r.TemplateForClient(ctx, b, in.ClientID)
	if err != nil {
		return nil, err
	}
	if tmpl == nil {
		return nil, &InvoiceFieldErrors{Fields: []validate.FieldError{{
			Field: "template_id", Rule: "required", Message: "No invoice template is available",
		}}}
	}
	kind := "manual"
	switch {
	case len(placements) > 0 && sub != nil:
		kind = "both"
	case len(placements) > 0:
		kind = "placement"
	case sub != nil:
		kind = "subscription"
	}
	var id uuid.UUID
	if err := b.NewQuery(`INSERT INTO invoices
		(client_id, kind, billing_date, template_id)
		VALUES ({:client}, {:kind}::invoice_kind, {:billing}::date, {:tpl})
		RETURNING id`).WithContext(ctx).Bind(dbx.Params{
		"client": in.ClientID, "kind": kind, "billing": billing, "tpl": tmpl.ID,
	}).Row(&id); err != nil {
		return nil, err
	}
	for _, line := range placements {
		if err := insertPlacementCharge(ctx, b, id, line); err != nil {
			return nil, err
		}
	}
	if sub != nil {
		if err := insertSubscriptionCharge(ctx, b, id, sub.ID, sub.Amount); err != nil {
			return nil, err
		}
	}
	if err := r.Recalculate(ctx, b, id); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, id)
}

// AddPlacements adds placement charges to an open invoice and recalculates it.
func (r Invoices) AddPlacements(ctx context.Context, b dbx.Builder, invoiceID uuid.UUID, placementIDs []uuid.UUID) (*Invoice, error) {
	inv, err := r.getRaw(ctx, b, invoiceID)
	if err != nil {
		return nil, err
	}
	if inv.Status != "blocked" && inv.Status != "ready_for_review" {
		return nil, ErrWrongState
	}
	placements, ferrs, err := validationPlacementLines(ctx, b, inv.ClientID, placementIDs)
	if err != nil {
		return nil, err
	}
	if len(ferrs) > 0 {
		return nil, &InvoiceFieldErrors{Fields: ferrs}
	}
	for _, line := range placements {
		if err := insertPlacementCharge(ctx, b, invoiceID, line); err != nil {
			return nil, err
		}
	}
	if err := r.Recalculate(ctx, b, invoiceID); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, invoiceID)
}

// RemovePlacement removes the placement's charge from an open invoice and
// recalculates it.
func (r Invoices) RemovePlacement(ctx context.Context, b dbx.Builder, invoiceID, placementID uuid.UUID) (*Invoice, error) {
	inv, err := r.getRaw(ctx, b, invoiceID)
	if err != nil {
		return nil, err
	}
	if inv.Status != "blocked" && inv.Status != "ready_for_review" {
		return nil, ErrWrongState
	}
	res, err := b.NewQuery(`DELETE FROM invoice_charges
		WHERE invoice_id = {:inv} AND placement_id = {:pl}`).
		WithContext(ctx).Bind(dbx.Params{"inv": invoiceID, "pl": placementID}).Execute()
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return nil, ErrNotFound
	}
	if err := r.Recalculate(ctx, b, invoiceID); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, invoiceID)
}

func loadCharge(ctx context.Context, b dbx.Builder, invoiceID, chargeID uuid.UUID) (*InvoiceCharge, error) {
	return one[InvoiceCharge](ctx, b, `SELECT * FROM invoice_charges
		WHERE id = {:id} AND invoice_id = {:inv}`,
		dbx.Params{"id": chargeID, "inv": invoiceID})
}

// AddCharge adds a manual charge to an open invoice and recalculates it.
func (r Invoices) AddCharge(ctx context.Context, b dbx.Builder, invoiceID uuid.UUID, in ChargeInput) (*Invoice, error) {
	inv, err := r.getRaw(ctx, b, invoiceID)
	if err != nil {
		return nil, err
	}
	if inv.Status != "blocked" && inv.Status != "ready_for_review" {
		return nil, ErrWrongState
	}
	desc, amount := in.values()
	if _, err := b.NewQuery(`INSERT INTO invoice_charges
		(invoice_id, source, description, amount, overridden, audit_reason)
		VALUES ({:inv}, 'manual', {:desc}, {:amount}, false, {:reason})`).
		WithContext(ctx).Bind(dbx.Params{
		"inv": invoiceID, "desc": desc, "amount": amount, "reason": in.AuditReason,
	}).Execute(); err != nil {
		return nil, err
	}
	if err := r.Recalculate(ctx, b, invoiceID); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, invoiceID)
}

// UpdateCharge edits a charge of an open invoice. Editing a computed line sets
// overridden so later recalculations keep the edited values.
func (r Invoices) UpdateCharge(ctx context.Context, b dbx.Builder, invoiceID, chargeID uuid.UUID, in ChargeInput) (*Invoice, error) {
	inv, err := r.getRaw(ctx, b, invoiceID)
	if err != nil {
		return nil, err
	}
	ch, err := loadCharge(ctx, b, invoiceID, chargeID)
	if err != nil {
		return nil, err
	}
	if inv.Status != "blocked" && inv.Status != "ready_for_review" {
		return nil, ErrWrongState
	}
	desc, amount := in.values()
	if _, err := b.NewQuery(`UPDATE invoice_charges
		SET description = {:desc}, amount = {:amount}, audit_reason = {:reason},
			overridden = {:overridden}, updated_at = now()
		WHERE id = {:id} AND invoice_id = {:inv}`).
		WithContext(ctx).Bind(dbx.Params{
		"id": chargeID, "inv": invoiceID, "desc": desc, "amount": amount,
		"reason": in.AuditReason, "overridden": ch.Source != "manual",
	}).Execute(); err != nil {
		return nil, err
	}
	if err := r.Recalculate(ctx, b, invoiceID); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, invoiceID)
}

// DeleteCharge removes a manual charge from an open invoice and recalculates
// it, recording the audit reason on the invoice.
func (r Invoices) DeleteCharge(ctx context.Context, b dbx.Builder, invoiceID, chargeID uuid.UUID, auditReason string) (*Invoice, error) {
	inv, err := r.getRaw(ctx, b, invoiceID)
	if err != nil {
		return nil, err
	}
	ch, err := loadCharge(ctx, b, invoiceID, chargeID)
	if err != nil {
		return nil, err
	}
	if inv.Status != "blocked" && inv.Status != "ready_for_review" {
		return nil, ErrWrongState
	}
	if ch.Source != "manual" {
		return nil, ErrWrongState
	}
	res, err := b.NewQuery(`DELETE FROM invoice_charges
		WHERE id = {:id} AND invoice_id = {:inv} AND source = 'manual'`).
		WithContext(ctx).Bind(dbx.Params{"id": chargeID, "inv": invoiceID}).Execute()
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return nil, ErrNotFound
	}
	if _, err := b.NewQuery(`UPDATE invoices SET audit_reason = {:reason}, updated_at = now()
		WHERE id = {:id}`).
		WithContext(ctx).Bind(dbx.Params{"id": invoiceID, "reason": auditReason}).Execute(); err != nil {
		return nil, err
	}
	if err := r.Recalculate(ctx, b, invoiceID); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, invoiceID)
}

// ResetCharge drops an override on a computed charge, restores its computed
// values and recalculates the invoice.
func (r Invoices) ResetCharge(ctx context.Context, b dbx.Builder, invoiceID, chargeID uuid.UUID) (*Invoice, error) {
	inv, err := r.getRaw(ctx, b, invoiceID)
	if err != nil {
		return nil, err
	}
	ch, err := loadCharge(ctx, b, invoiceID, chargeID)
	if err != nil {
		return nil, err
	}
	if inv.Status != "blocked" && inv.Status != "ready_for_review" {
		return nil, ErrWrongState
	}
	if ch.Source == "manual" || !ch.Overridden {
		return nil, ErrWrongState
	}
	switch ch.Source {
	case "placement":
		if ch.PlacementID == nil {
			return nil, ErrWrongState
		}
		line, err := loadPlacementLine(ctx, b, *ch.PlacementID)
		if err != nil {
			return nil, err
		}
		amount, calc := FeeAmount(line.RAL, line.FeePercentage)
		var amountArg, calcArg any
		if amount != nil {
			amountArg = *amount
		}
		if calc != nil {
			calcArg = *calc
		}
		if _, err := b.NewQuery(`UPDATE invoice_charges
			SET description = {:desc}, amount = {:amount}, calculation = {:calc},
				overridden = false, audit_reason = NULL, updated_at = now()
			WHERE id = {:id} AND invoice_id = {:inv}`).
			WithContext(ctx).Bind(dbx.Params{
			"id": chargeID, "inv": invoiceID, "desc": "Success fee · " + line.CandidateName,
			"amount": amountArg, "calc": calcArg,
		}).Execute(); err != nil {
			return nil, err
		}
	case "subscription":
		if ch.SubscriptionID == nil {
			return nil, ErrWrongState
		}
		var amount decimal.Decimal
		if err := b.NewQuery("SELECT amount FROM subscriptions WHERE id = {:id}").
			WithContext(ctx).Bind(dbx.Params{"id": *ch.SubscriptionID}).Row(&amount); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrNotFound
			}
			return nil, err
		}
		if _, err := b.NewQuery(`UPDATE invoice_charges
			SET description = 'Monthly subscription', amount = {:amount}, calculation = NULL,
				overridden = false, audit_reason = NULL, updated_at = now()
			WHERE id = {:id} AND invoice_id = {:inv}`).
			WithContext(ctx).Bind(dbx.Params{
			"id": chargeID, "inv": invoiceID, "amount": amount,
		}).Execute(); err != nil {
			return nil, err
		}
	default:
		return nil, ErrWrongState
	}
	if err := r.Recalculate(ctx, b, invoiceID); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, invoiceID)
}

// OpenIDsForClient returns the client's open (blocked / ready_for_review)
// invoice ids, ordered by id.
func (Invoices) OpenIDsForClient(ctx context.Context, b dbx.Builder, clientID uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := b.NewQuery(`SELECT COALESCE(array_agg(id ORDER BY id), '{}'::uuid[])
		FROM invoices WHERE client_id = {:client}::uuid
		  AND status IN ('blocked', 'ready_for_review')`).
		Bind(dbx.Params{"client": clientID}).WithContext(ctx).Row(&ids)
	return ids, err
}

// Recalculate reloads the invoice, its charges/placements/rules/template,
// recomputes placement amounts, missing items, status, billing/due dates and
// persists them. fill, patch and the billing run call it.
func (r Invoices) Recalculate(ctx context.Context, b dbx.Builder, id uuid.UUID) error {
	inv, err := r.getRaw(ctx, b, id)
	if err != nil {
		return err
	}
	charges, err := loadCharges(ctx, b, id)
	if err != nil {
		return err
	}
	ev, placements, err := r.evalWithPlacements(ctx, b, inv, charges)
	if err != nil {
		return err
	}
	for _, ch := range charges {
		if ch.Source != "placement" || ch.PlacementID == nil || ch.Overridden {
			continue
		}
		p := placements[*ch.PlacementID]
		if p == nil {
			continue
		}
		amount, calc := FeeAmount(p.RAL, p.FeePercentage)
		var amountArg any
		if amount != nil {
			amountArg = *amount
		}
		var calcArg any
		if calc != nil {
			calcArg = *calc
		}
		if _, err := b.NewQuery(`UPDATE invoice_charges
			SET amount = {:amount}, calculation = {:calc}, updated_at = now()
			WHERE id = {:id}`).
			WithContext(ctx).Bind(dbx.Params{"id": ch.ID, "amount": amountArg, "calc": calcArg}).
			Execute(); err != nil {
			return err
		}
	}
	missing := ev.Missing
	if missing == nil {
		missing = []MissingItem{}
	}
	var billing, due any
	if ev.BillingDate != nil {
		billing = *ev.BillingDate
	}
	if ev.DueDate != nil {
		due = *ev.DueDate
	}
	if _, err := b.NewQuery(`UPDATE invoices SET
		kind = {:kind}::invoice_kind,
		missing = {:missing}, status = {:status}::invoice_status,
		billing_date = {:billing}, due_date = {:due}, calculated_at = {:now}, updated_at = now()
		WHERE id = {:id}`).
		WithContext(ctx).Bind(dbx.Params{
		"id": id, "kind": kindForCharges(charges),
		"missing": db.JSONB[[]MissingItem]{V: missing},
		"status":  ev.Status, "billing": billing, "due": due, "now": time.Now().UTC(),
	}).Execute(); err != nil {
		return err
	}
	return nil
}

// Fill applies fill values in the current transaction and recalculates the
// invoice.
func (r Invoices) Fill(ctx context.Context, b dbx.Builder, id uuid.UUID, values []FillValue) (*Invoice, error) {
	inv, err := r.Get(ctx, b, id)
	if err != nil {
		return nil, err
	}
	if inv.Status != "blocked" && inv.Status != "ready_for_review" {
		return nil, ErrWrongState
	}
	ev, _, err := r.evalWithPlacements(ctx, b, inv, inv.Charges)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]MissingItem, len(ev.Missing))
	for _, m := range ev.Missing {
		byKey[m.Key] = m
	}
	fields := map[string]string{}
	for k, v := range inv.Fields.V {
		fields[k] = v
	}
	fieldsChanged := false
	for _, v := range values {
		item, ok := byKey[v.Key]
		if !ok {
			return nil, &FillError{Field: v.Key, Rule: "unknown", Message: "Not a missing item of this invoice"}
		}
		if item.Kind == "client_setup" || item.Input == nil {
			return nil, &FillError{Field: v.Key, Rule: "not_fillable", Message: "This item is fixed on the client, not on the invoice"}
		}
		switch {
		case item.Kind == "owned_field":
			if item.Source == nil || item.Source.Entity != "placement" || item.Source.Field != "ral" {
				return nil, &FillError{Field: v.Key, Rule: "not_fillable", Message: "This item cannot be filled here"}
			}
			ral, err := ParseRAL(v.Value)
			if err != nil {
				return nil, &FillError{Field: v.Key, Rule: "money_pos", Message: err.Error()}
			}
			if _, err := b.NewQuery(`UPDATE placements SET ral = {:ral}, updated_at = now() WHERE id = {:id}`).
				WithContext(ctx).Bind(dbx.Params{"id": item.Source.ID, "ral": ral}).Execute(); err != nil {
				return nil, err
			}
		case strings.HasPrefix(v.Key, "fields."):
			fieldKey := strings.TrimPrefix(v.Key, "fields.")
			val, err := ValidateFillValue(*item.Input, v.Value)
			if err != nil {
				return nil, &FillError{Field: v.Key, Rule: *item.Input, Message: err.Error()}
			}
			fields[fieldKey] = val
			fieldsChanged = true
		case v.Key == "invoice:po_number":
			val, err := ValidateFillValue(*item.Input, v.Value)
			if err != nil {
				return nil, &FillError{Field: v.Key, Rule: *item.Input, Message: err.Error()}
			}
			if len([]rune(val)) > 200 {
				return nil, &FillError{Field: v.Key, Rule: "max", Message: "is too long"}
			}
			if _, err := b.NewQuery(`UPDATE invoices SET po_number = {:po}, updated_at = now() WHERE id = {:id}`).
				WithContext(ctx).Bind(dbx.Params{"id": id, "po": val}).Execute(); err != nil {
				return nil, err
			}
		default:
			return nil, &FillError{Field: v.Key, Rule: "not_fillable", Message: "This item cannot be filled here"}
		}
	}
	if fieldsChanged {
		if _, err := b.NewQuery(`UPDATE invoices SET fields = {:fields}, updated_at = now() WHERE id = {:id}`).
			WithContext(ctx).Bind(dbx.Params{
			"id": id, "fields": db.JSONB[map[string]string]{V: fields},
		}).Execute(); err != nil {
			return nil, err
		}
	}
	if err := r.Recalculate(ctx, b, id); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, id)
}
