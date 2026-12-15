package repository

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"gyver/internal/invoicepdf"
	"gyver/internal/storage"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

// RenderData loads the invoice's real data for preview, PDF and template
// preview rendering (not the template body itself; see TemplateForInvoice).
func (r Invoices) RenderData(ctx context.Context, b dbx.Builder, id uuid.UUID) (*RenderData, error) {
	inv, err := r.Get(ctx, b, id)
	if err != nil {
		return nil, err
	}
	return r.renderDataFor(ctx, b, inv)
}

func (r Invoices) renderDataFor(ctx context.Context, b dbx.Builder, inv *Invoice) (*RenderData, error) {
	settings, err := (SettingsRepo{}).Get(ctx, b)
	if err != nil {
		return nil, err
	}
	data := &RenderData{
		ClientName: inv.ClientName,
		Number:     inv.Number,
		IssuedAt:   inv.IssuedAt,
		DueDate:    inv.DueDate,
		Total:      inv.Total,
		Fields:     map[string]string{},
	}
	if settings.AgencyName != nil {
		data.AgencyName = *settings.AgencyName
	}
	if settings.LogoDataURL != nil {
		data.LogoDataURL = *settings.LogoDataURL
	}
	for k, v := range inv.Fields.V {
		data.Fields[k] = v
	}
	for _, ch := range inv.Charges {
		data.Charges = append(data.Charges, RenderCharge{Description: ch.Description, Amount: ch.Amount})
	}

	type placementInfo struct {
		StartDate     *time.Time `db:"start_date"`
		CandidateName string     `db:"candidate_name"`
	}
	placement, err := one[placementInfo](ctx, b, `SELECT p.start_date,
		ca.first_name || ' ' || ca.last_name AS candidate_name
		FROM invoice_charges c
		JOIN placements p ON p.id = c.placement_id
		JOIN candidates ca ON ca.id = p.candidate_id
		WHERE c.invoice_id = {:id} AND c.source = 'placement'
		ORDER BY c.created_at, c.id LIMIT 1`, dbx.Params{"id": inv.ID})
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if placement != nil {
		data.HasPlacement = true
		data.PlacementStartDate = placement.StartDate
		data.CandidateFullName = placement.CandidateName
	}
	return data, nil
}

// TemplateForInvoice resolves the invoice's template: its own template_id,
// else the client rule set's template, else the default template. It returns
// nil (without error) when no template exists at all.
func (r Invoices) TemplateForInvoice(ctx context.Context, b dbx.Builder, id uuid.UUID) (*InvoiceTemplate, error) {
	inv, err := r.getRaw(ctx, b, id)
	if err != nil {
		return nil, err
	}
	return r.templateFor(ctx, b, inv)
}

func (r Invoices) templateFor(ctx context.Context, b dbx.Builder, inv *Invoice) (*InvoiceTemplate, error) {
	tryGet := func(id *uuid.UUID) (*InvoiceTemplate, error) {
		if id == nil {
			return nil, nil
		}
		t, err := (Templates{}).Get(ctx, b, *id)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return t, err
	}
	t, err := tryGet(inv.TemplateID)
	if err != nil || t != nil {
		return t, err
	}
	ruleSet, err := (RuleSets{}).Get(ctx, b, inv.ClientID)
	if err != nil {
		return nil, err
	}
	t, err = tryGet(ruleSet.TemplateID)
	if err != nil || t != nil {
		return t, err
	}
	t, err = one[InvoiceTemplate](ctx, b,
		"SELECT "+templateColumns+templateFrom+" WHERE t.is_default", dbx.Params{})
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if t.Fields.V == nil {
		t.Fields.V = []TemplateField{}
	}
	return t, nil
}

// Issue assigns the invoice number, sets issued_at/due_date and status issued,
// renders and stores the PDF, and returns the issued invoice. Delivery/email
// is out of scope for now: delivery.status stays not_sent and no notification
// is emitted. This is POST /invoices/{id}/send (issue only, no email).
func (r Invoices) Issue(ctx context.Context, b dbx.Builder, id uuid.UUID,
	store storage.Storage, renderer invoicepdf.PDFRenderer) (*Invoice, error) {
	if store == nil || renderer == nil {
		return nil, errors.New("store: issue requires a storage backend and a PDF renderer")
	}
	type lockedRow struct {
		Status   string     `db:"status"`
		ClientID uuid.UUID  `db:"client_id"`
		DueDate  *time.Time `db:"due_date"`
	}
	row, err := one[lockedRow](ctx, b, `SELECT status::text AS status, client_id, due_date
		FROM invoices WHERE id = {:id} FOR UPDATE`, dbx.Params{"id": id})
	if err != nil {
		return nil, err
	}
	if row.Status != "ready_for_review" {
		return nil, ErrWrongState
	}

	var issuedAt time.Time
	if err := b.NewQuery("SELECT now()").WithContext(ctx).Row(&issuedAt); err != nil {
		return nil, err
	}
	issuedAt = issuedAt.UTC()
	issueDate := dateOnly(issuedAt)

	// Due date: issue date + payment_terms days when the client has one;
	// otherwise keep the existing derived value.
	dueDate := row.DueDate
	ruleSet, err := (RuleSets{}).Get(ctx, b, row.ClientID)
	if err != nil {
		return nil, err
	}
	if ruleSet != nil {
		for _, rule := range ruleSet.Rules.V {
			if rule.Type != "payment_terms" {
				continue
			}
			days := 0
			if rule.Days != nil {
				days = *rule.Days
			}
			d := issueDate.AddDate(0, 0, days)
			dueDate = &d
		}
	}

	year := issuedAt.Year()
	var last int
	if err := b.NewQuery(`INSERT INTO invoice_counters (year, last) VALUES ({:year}, 1)
		ON CONFLICT (year) DO UPDATE SET last = invoice_counters.last + 1
		RETURNING last`).WithContext(ctx).Bind(dbx.Params{"year": year}).Row(&last); err != nil {
		return nil, err
	}
	number := fmt.Sprintf("%d/%04d", year, last)
	storageKey := fmt.Sprintf("invoices/%s/invoice.pdf", id)

	var dueArg any
	if dueDate != nil {
		dueArg = *dueDate
	}
	if _, err := b.NewQuery(`UPDATE invoices SET
		number = {:number}, status = 'issued', issued_at = {:issued}, due_date = {:due},
		pdf_key = {:pdf_key}, updated_at = now()
		WHERE id = {:id}`).WithContext(ctx).Bind(dbx.Params{
		"id": id, "number": number, "issued": issuedAt, "due": dueArg, "pdf_key": storageKey,
	}).Execute(); err != nil {
		return nil, err
	}

	inv, err := r.Get(ctx, b, id)
	if err != nil {
		return nil, err
	}
	data, err := r.renderDataFor(ctx, b, inv)
	if err != nil {
		return nil, err
	}
	tmpl, err := r.templateFor(ctx, b, inv)
	if err != nil {
		return nil, err
	}
	data.ApplyTemplate(tmpl)
	pdfBytes, err := renderer.Render(RenderInvoiceHTML(*data))
	if err != nil {
		return nil, err
	}
	if _, err := store.Put(ctx, storageKey, bytes.NewReader(pdfBytes)); err != nil {
		return nil, err
	}
	return inv, nil
}

// MarkPaid marks an issued invoice paid with the given date.
func (r Invoices) MarkPaid(ctx context.Context, b dbx.Builder, id uuid.UUID, paidAt time.Time) (*Invoice, error) {
	if err := transitionState(ctx, b, id, "issued", `status = 'paid', paid_at = {:paid}`,
		dbx.Params{"id": id, "paid": paidAt}); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, id)
}

// MarkUnpaid returns a paid invoice to issued and clears paid_at.
func (r Invoices) MarkUnpaid(ctx context.Context, b dbx.Builder, id uuid.UUID) (*Invoice, error) {
	if err := transitionState(ctx, b, id, "paid", `status = 'issued', paid_at = NULL`,
		dbx.Params{"id": id}); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, id)
}

func transitionState(ctx context.Context, b dbx.Builder, id uuid.UUID, from, set string, params dbx.Params) error {
	var updated uuid.UUID
	err := b.NewQuery("UPDATE invoices SET " + set + `, updated_at = now()
		WHERE id = {:id} AND status = {:from} RETURNING id`).
		WithContext(ctx).Bind(withParam(params, "from", from)).Row(&updated)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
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

func withParam(p dbx.Params, k string, v any) dbx.Params {
	out := dbx.Params{}
	for kk, vv := range p {
		out[kk] = vv
	}
	out[k] = v
	return out
}

// PDF returns the PDF for GET /invoices/{id}/pdf: the stored file for issued
// and paid invoices, rendered on demand (without storing) for all others.
func (r Invoices) PDF(ctx context.Context, b dbx.Builder, id uuid.UUID,
	store storage.Storage, renderer invoicepdf.PDFRenderer) (data []byte, filename string, err error) {
	inv, err := r.Get(ctx, b, id)
	if err != nil {
		return nil, "", err
	}
	name := id.String()
	if inv.Number != nil && strings.TrimSpace(*inv.Number) != "" {
		name = *inv.Number
	}
	filename = name + ".pdf"

	if (inv.Status == "issued" || inv.Status == "paid") && inv.PDFKey != nil && *inv.PDFKey != "" {
		if store == nil {
			return nil, "", errors.New("store: PDF storage is not configured")
		}
		rc, err := store.Get(ctx, *inv.PDFKey)
		if err == nil {
			defer rc.Close()
			buf, err := io.ReadAll(rc)
			if err != nil {
				return nil, "", err
			}
			return buf, filename, nil
		}
		if !errors.Is(err, storage.ErrNotFound) {
			return nil, "", err
		}
		// Stored file missing: fall through to an on-demand render.
	}
	if renderer == nil {
		return nil, "", errors.New("store: PDF renderer is not configured")
	}
	info, err := r.renderDataFor(ctx, b, inv)
	if err != nil {
		return nil, "", err
	}
	tmpl, err := r.templateFor(ctx, b, inv)
	if err != nil {
		return nil, "", err
	}
	info.ApplyTemplate(tmpl)
	pdfBytes, err := renderer.Render(RenderInvoiceHTML(*info))
	if err != nil {
		return nil, "", err
	}
	return pdfBytes, filename, nil
}
