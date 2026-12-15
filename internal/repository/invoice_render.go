package repository

import (
	"html"
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// RenderCharge is one line of the charges table of a rendered invoice.
type RenderCharge struct {
	Description string
	Amount      *decimal.Decimal
}

// RenderData is everything the pure invoice HTML renderer needs. It is filled
// from the database by Invoices.RenderData and reused by GET preview, PDF
// rendering and template previews.
type RenderData struct {
	BodyHTML           string
	TemplateFields     []TemplateField
	AgencyName         string
	LogoDataURL        string
	ClientName         string
	Number             *string
	IssuedAt           *time.Time
	DueDate            *time.Time
	Total              decimal.Decimal
	HasPlacement       bool
	PlacementStartDate *time.Time
	CandidateFullName  string
	Fields             map[string]string
	Charges            []RenderCharge
}

// ApplyTemplate sets the body and custom fields the invoice renders with. A
// missing template falls back to a small built-in body so preview and issue
// still produce a useful document.
func (d *RenderData) ApplyTemplate(t *InvoiceTemplate) {
	if t == nil {
		d.BodyHTML = fallbackTemplateBody
		d.TemplateFields = []TemplateField{}
		return
	}
	d.BodyHTML = t.BodyHTML
	d.TemplateFields = t.Fields.V
	if d.TemplateFields == nil {
		d.TemplateFields = []TemplateField{}
	}
}

const fallbackTemplateBody = `<h1><span data-field="agency.name"></span></h1>` +
	`<p>Invoice <span data-field="invoice.number"></span></p>` +
	`<p>Client: <span data-field="client.name"></span></p>` +
	`<p>Issued: <span data-field="invoice.issued_at"></span> · Due: <span data-field="invoice.due_date"></span></p>` +
	`<div data-block="charges"></div>` +
	`<p><strong>Total: <span data-field="invoice.total"></span></strong></p>`

const (
	renderChargesBlock = `<div data-block="charges"></div>`
	renderStyles       = `body{font-family:sans-serif;padding:24px;color:#111}` +
		`mark{background:#fde68a}table{border-collapse:collapse}` +
		`td,th{border:1px solid #ccc;padding:4px 8px}` +
		`@media print{body{padding:0}}`
)

var renderFieldMarkerRe = regexp.MustCompile(`<span data-field="([^"]*)"></span>`)

// FormatEuro renders a decimal amount in the contract's Italian money style:
// 5250.00 -> "€ 5.250,00" (never float arithmetic).
func FormatEuro(d decimal.Decimal) string {
	s := d.StringFixed(2)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = strings.TrimPrefix(s, "-")
	}
	parts := strings.SplitN(s, ".", 2)
	intPart := parts[0]
	var grouped strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			grouped.WriteByte('.')
		}
		grouped.WriteRune(r)
	}
	out := "€ " + grouped.String()
	if len(parts) == 2 {
		out += "," + parts[1]
	}
	if neg {
		out = "-" + out
	}
	return out
}

func renderChargesTable(charges []RenderCharge) string {
	var b strings.Builder
	b.WriteString(`<table><tr><th>Description</th><th>Amount</th></tr>`)
	for _, ch := range charges {
		amount := "—"
		if ch.Amount != nil {
			amount = FormatEuro(*ch.Amount)
		}
		b.WriteString(`<tr><td>`)
		b.WriteString(html.EscapeString(ch.Description))
		b.WriteString(`</td><td>`)
		b.WriteString(html.EscapeString(amount))
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</table>`)
	return b.String()
}

func renderFieldValue(key string, d RenderData, labels map[string]string) string {
	dateOrDash := func(t *time.Time) string {
		if t == nil {
			return "—"
		}
		return t.Format(dateLayout)
	}
	switch {
	case key == "agency.name":
		return html.EscapeString(d.AgencyName)
	case key == "agency.logo":
		logo := strings.TrimSpace(d.LogoDataURL)
		if logo == "" {
			return ""
		}
		return `<img src="` + html.EscapeString(logo) + `" alt="Agency logo">`
	case key == "client.name":
		return html.EscapeString(d.ClientName)
	case key == "invoice.number":
		if d.Number == nil || strings.TrimSpace(*d.Number) == "" {
			return html.EscapeString("(assigned on issue)")
		}
		return html.EscapeString(*d.Number)
	case key == "invoice.issued_at":
		return html.EscapeString(dateOrDash(d.IssuedAt))
	case key == "invoice.due_date":
		return html.EscapeString(dateOrDash(d.DueDate))
	case key == "invoice.total":
		return html.EscapeString(FormatEuro(d.Total))
	case key == "placement.start_date":
		if !d.HasPlacement {
			return "—"
		}
		return html.EscapeString(dateOrDash(d.PlacementStartDate))
	case key == "candidate.full_name":
		if !d.HasPlacement || strings.TrimSpace(d.CandidateFullName) == "" {
			return "—"
		}
		return html.EscapeString(d.CandidateFullName)
	case strings.HasPrefix(key, "fields."):
		fieldKey := strings.TrimPrefix(key, "fields.")
		label := labels[fieldKey]
		if label == "" {
			label = fieldKey
		}
		if v := d.Fields[fieldKey]; strings.TrimSpace(v) != "" {
			return html.EscapeString(v)
		}
		return `<mark>[` + html.EscapeString(label) + `]</mark>`
	default:
		return "—"
	}
}

// RenderInvoiceHTML renders the template body with the invoice's real data and
// wraps it in a complete HTML document with a small print stylesheet. Every
// substituted value is HTML-escaped.
func RenderInvoiceHTML(d RenderData) string {
	labels := make(map[string]string, len(d.TemplateFields))
	for _, f := range d.TemplateFields {
		labels[f.Key] = f.Label
	}
	body := strings.ReplaceAll(d.BodyHTML, renderChargesBlock, renderChargesTable(d.Charges))
	body = renderFieldMarkerRe.ReplaceAllStringFunc(body, func(marker string) string {
		m := renderFieldMarkerRe.FindStringSubmatch(marker)
		if len(m) != 2 {
			return marker
		}
		return renderFieldValue(m[1], d, labels)
	})
	return `<!doctype html><html><head><meta charset="utf-8"><title>Invoice</title><style>` +
		renderStyles + `</style></head><body>` + body + `</body></html>`
}
