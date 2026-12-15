package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gyver/internal/db"

	"github.com/google/uuid"
	"github.com/pocketbase/dbx"
)

// TemplateField is one custom field declared by an invoice template.
type TemplateField struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Input    string `json:"input"`
	Required bool   `json:"required"`
}

// InvoiceTemplate is a row of invoice_templates plus its computed clients_count.
type InvoiceTemplate struct {
	ID           uuid.UUID                 `db:"id" json:"id"`
	Name         string                    `db:"name" json:"name"`
	BodyHTML     string                    `db:"body_html" json:"body_html"`
	Fields       db.JSONB[[]TemplateField] `db:"fields" json:"fields"`
	IsDefault    bool                      `db:"is_default" json:"is_default"`
	ClientsCount int                       `db:"clients_count" json:"clients_count"`
	CreatedAt    time.Time                 `db:"created_at" json:"created_at"`
	UpdatedAt    time.Time                 `db:"updated_at" json:"updated_at"`
}

// InvoiceTemplateInput is the validated body of POST/PUT /invoice-templates.
// IsDefault is nil when the key was omitted.
type InvoiceTemplateInput struct {
	Name      string
	BodyHTML  string
	Fields    []TemplateField
	IsDefault *bool
}

// ErrCannotUnsetDefault is returned when an update tries to clear the default
// flag directly. Making another template default clears it instead.
var ErrCannotUnsetDefault = errors.New("store: the default template cannot be un-set")

// TemplateInUseError reports why a template cannot be deleted.
type TemplateInUseError struct {
	Default      bool
	Clients      int
	OpenInvoices int
}

func (e *TemplateInUseError) Error() string { return "store: template is in use" }

// CatalogField is one entry of the template field catalogue.
type CatalogField struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Group  string `json:"group"`
	Kind   string `json:"kind"`
	Sample string `json:"sample"`
}

// TemplateCatalog is the static field catalogue served by
// GET /invoice-templates/catalog; it mirrors the frontend's fixtureCatalog.
var TemplateCatalog = []CatalogField{
	{Key: "agency.name", Label: "Agency name", Group: "agency", Kind: "field", Sample: "Gyver Recruiting"},
	{Key: "agency.logo", Label: "Agency logo", Group: "agency", Kind: "field", Sample: "https://gyver.example/logo.png"},
	{Key: "client.name", Label: "Client name", Group: "client", Kind: "field", Sample: "Acme S.p.A."},
	{Key: "invoice.number", Label: "Invoice number", Group: "invoice", Kind: "field", Sample: "2026/0042"},
	{Key: "invoice.issued_at", Label: "Issue date", Group: "invoice", Kind: "field", Sample: "2026-03-16"},
	{Key: "invoice.due_date", Label: "Due date", Group: "invoice", Kind: "field", Sample: "2026-04-15"},
	{Key: "invoice.total", Label: "Invoice total", Group: "invoice", Kind: "field", Sample: "€ 5.250,00"},
	{Key: "placement.start_date", Label: "Placement start date", Group: "placement", Kind: "field", Sample: "2026-03-01"},
	{Key: "candidate.full_name", Label: "Candidate", Group: "candidate", Kind: "field", Sample: "Anna Bianchi"},
	{Key: "charges", Label: "Charges table", Group: "invoice", Kind: "block", Sample: "The invoice charges table"},
}

// Templates is the invoice_templates repository.
type Templates struct{}

const templateColumns = `t.id, t.name, t.body_html, t.fields, t.is_default, t.created_at, t.updated_at,
	CASE WHEN t.is_default THEN
		(SELECT count(*) FROM clients c
			LEFT JOIN client_rule_sets rs ON rs.client_id = c.id
			WHERE rs.template_id IS NULL OR rs.template_id = t.id)
	ELSE
		(SELECT count(*) FROM client_rule_sets rs WHERE rs.template_id = t.id)
	END AS clients_count`

const templateFrom = ` FROM invoice_templates t`

func (r Templates) List(ctx context.Context, b dbx.Builder, p Page) (List[InvoiceTemplate], error) {
	p = p.Normalize()
	out := List[InvoiceTemplate]{Items: []InvoiceTemplate{}}
	if err := b.NewQuery("SELECT count(*)" + templateFrom).WithContext(ctx).Row(&out.Total); err != nil {
		return out, err
	}
	err := b.NewQuery("SELECT " + templateColumns + templateFrom +
		" ORDER BY t.created_at, t.id LIMIT {:limit} OFFSET {:offset}").
		WithContext(ctx).Bind(dbx.Params{"limit": p.Limit, "offset": p.Offset}).All(&out.Items)
	if out.Items == nil {
		out.Items = []InvoiceTemplate{}
	}
	for i := range out.Items {
		if out.Items[i].Fields.V == nil {
			out.Items[i].Fields.V = []TemplateField{}
		}
	}
	return out, err
}

func (r Templates) Get(ctx context.Context, b dbx.Builder, id uuid.UUID) (*InvoiceTemplate, error) {
	t, err := one[InvoiceTemplate](ctx, b, "SELECT "+templateColumns+templateFrom+" WHERE t.id = {:id}",
		dbx.Params{"id": id})
	if err != nil {
		return nil, err
	}
	if t.Fields.V == nil {
		t.Fields.V = []TemplateField{}
	}
	return t, nil
}

func (r Templates) Create(ctx context.Context, b dbx.Builder, in InvoiceTemplateInput) (*InvoiceTemplate, error) {
	var count int
	if err := b.NewQuery("SELECT count(*) FROM invoice_templates").WithContext(ctx).Row(&count); err != nil {
		return nil, err
	}
	// The first template created is always the default.
	makeDefault := count == 0
	if in.IsDefault != nil && *in.IsDefault {
		makeDefault = true
	}
	if makeDefault {
		if _, err := b.NewQuery("UPDATE invoice_templates SET is_default = false WHERE is_default").
			WithContext(ctx).Execute(); err != nil {
			return nil, err
		}
	}
	fields := in.Fields
	if fields == nil {
		fields = []TemplateField{}
	}
	var id uuid.UUID
	err := b.NewQuery(`INSERT INTO invoice_templates (name, body_html, fields, is_default)
		VALUES ({:name}, {:body}, {:fields}, {:def}) RETURNING id`).Bind(dbx.Params{
		"name": in.Name, "body": in.BodyHTML,
		"fields": db.JSONB[[]TemplateField]{V: fields}, "def": makeDefault,
	}).WithContext(ctx).Row(&id)
	if err != nil {
		return nil, err
	}
	return r.Get(ctx, b, id)
}

func (r Templates) Update(ctx context.Context, b dbx.Builder, id uuid.UUID, in InvoiceTemplateInput) (*InvoiceTemplate, error) {
	var existingDefault bool
	err := b.NewQuery("SELECT is_default FROM invoice_templates WHERE id = {:id} FOR UPDATE").
		WithContext(ctx).Bind(dbx.Params{"id": id}).Row(&existingDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	newDefault := existingDefault
	if in.IsDefault != nil {
		switch {
		case *in.IsDefault:
			newDefault = true
		case existingDefault:
			return nil, ErrCannotUnsetDefault
		default:
			newDefault = false
		}
	}
	if newDefault && !existingDefault {
		if _, err := b.NewQuery("UPDATE invoice_templates SET is_default = false WHERE is_default AND id <> {:id}").
			WithContext(ctx).Bind(dbx.Params{"id": id}).Execute(); err != nil {
			return nil, err
		}
	}
	fields := in.Fields
	if fields == nil {
		fields = []TemplateField{}
	}
	if _, err := b.NewQuery(`UPDATE invoice_templates SET name = {:name}, body_html = {:body},
		fields = {:fields}, is_default = {:def}, updated_at = now() WHERE id = {:id}`).Bind(dbx.Params{
		"id": id, "name": in.Name, "body": in.BodyHTML,
		"fields": db.JSONB[[]TemplateField]{V: fields}, "def": newDefault,
	}).WithContext(ctx).Execute(); err != nil {
		return nil, err
	}
	return r.Get(ctx, b, id)
}

func (r Templates) Delete(ctx context.Context, b dbx.Builder, id uuid.UUID) error {
	var isDefault bool
	err := b.NewQuery("SELECT is_default FROM invoice_templates WHERE id = {:id} FOR UPDATE").
		WithContext(ctx).Bind(dbx.Params{"id": id}).Row(&isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if isDefault {
		return &TemplateInUseError{Default: true}
	}
	var clients int
	if err := b.NewQuery("SELECT count(*) FROM client_rule_sets WHERE template_id = {:id}").
		WithContext(ctx).Bind(dbx.Params{"id": id}).Row(&clients); err != nil {
		return err
	}
	var openInvoices int
	if err := b.NewQuery(`SELECT count(*) FROM invoices
		WHERE template_id = {:id} AND status IN ('blocked', 'ready_for_review')`).
		WithContext(ctx).Bind(dbx.Params{"id": id}).Row(&openInvoices); err != nil {
		return err
	}
	if clients > 0 || openInvoices > 0 {
		return &TemplateInUseError{Clients: clients, OpenInvoices: openInvoices}
	}
	return del(ctx, b, "invoice_templates", id)
}
