package repository

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func datePtr(t *testing.T, s string) *time.Time {
	t.Helper()
	parsed, err := time.Parse(dateLayout, s)
	if err != nil {
		t.Fatal(err)
	}
	return &parsed
}

func TestFormatEuro(t *testing.T) {
	cases := map[string]string{
		"0":          "€ 0,00",
		"5250.00":    "€ 5.250,00",
		"1000":       "€ 1.000,00",
		"100.25":     "€ 100,25",
		"1234567.89": "€ 1.234.567,89",
		"999.5":      "€ 999,50",
	}
	for in, want := range cases {
		d, err := decimal.NewFromString(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := FormatEuro(d); got != want {
			t.Errorf("FormatEuro(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderInvoiceHTML_AllMarkersEscapedAndCharges(t *testing.T) {
	number := "2026/0042"
	start := datePtr(t, "2026-03-01")
	issued := datePtr(t, "2026-03-16")
	due := datePtr(t, "2026-04-15")
	amount := decimal.RequireFromString("5250.00")
	manual := decimal.RequireFromString("100.25")
	data := RenderData{
		BodyHTML: `<h1><span data-field="agency.name"></span></h1>` +
			`<p>Logo: <span data-field="agency.logo"></span></p>` +
			`<p>Client: <span data-field="client.name"></span></p>` +
			`<p>Number: <span data-field="invoice.number"></span></p>` +
			`<p>Issued: <span data-field="invoice.issued_at"></span></p>` +
			`<p>Due: <span data-field="invoice.due_date"></span></p>` +
			`<p>Total: <span data-field="invoice.total"></span></p>` +
			`<p>Start: <span data-field="placement.start_date"></span></p>` +
			`<p>Candidate: <span data-field="candidate.full_name"></span></p>` +
			`<p>CRM: <span data-field="fields.crm_id"></span></p>` +
			`<p>Cost: <span data-field="fields.cost_center"></span></p>` +
			`<p>Unknown: <span data-field="bogus.key"></span></p>` +
			`<div data-block="charges"></div>`,
		TemplateFields: []TemplateField{
			{Key: "crm_id", Label: "CRM id", Input: "text"},
			{Key: "cost_center", Label: "Cost <center>", Input: "text"},
		},
		AgencyName:         `Gyver & Co <x>`,
		LogoDataURL:        `data:image/png;base64,AAA`,
		ClientName:         `Acme "S.p.A." <b>`,
		Number:             &number,
		IssuedAt:           issued,
		DueDate:            due,
		Total:              amount,
		HasPlacement:       true,
		PlacementStartDate: start,
		CandidateFullName:  `Ada <Lovelace> & Co`,
		Fields: map[string]string{
			"crm_id": `<script>alert("x")</script>`,
		},
		Charges: []RenderCharge{
			{Description: `Fee <line>`, Amount: &amount},
			{Description: "Pending line", Amount: nil},
			{Description: "Adjustment", Amount: &manual},
		},
	}
	html := RenderInvoiceHTML(data)

	if !strings.HasPrefix(html, "<!doctype html>") || !strings.Contains(html, "<style>") ||
		!strings.Contains(html, "@media print") || !strings.HasSuffix(html, "</body></html>") {
		t.Fatalf("not a complete HTML document: %q", html[:min(len(html), 120)])
	}
	wantParts := []string{
		"Gyver &amp; Co &lt;x&gt;",
		`<img src="data:image/png;base64,AAA" alt="Agency logo">`,
		`Acme &#34;S.p.A.&#34; &lt;b&gt;`,
		"2026/0042",
		"2026-03-16",
		"2026-04-15",
		"€ 5.250,00",
		"2026-03-01",
		"Ada &lt;Lovelace&gt; &amp; Co",
		`&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;`,
		`<mark>[Cost &lt;center&gt;]</mark>`,
		"<td>—</td>",
		"<td>€ 100,25</td>",
		"Fee &lt;line&gt;",
	}
	for _, part := range wantParts {
		if !strings.Contains(html, part) {
			t.Errorf("missing %q in rendered HTML:\n%s", part, html)
		}
	}
	if strings.Contains(html, "data-field=") || strings.Contains(html, "data-block=") {
		t.Errorf("unreplaced marker in rendered HTML:\n%s", html)
	}
	tableStart := strings.Index(html, "<table>")
	tableEnd := strings.Index(html, "</table>")
	if tableStart < 0 || tableEnd < tableStart {
		t.Fatalf("missing charges table:\n%s", html)
	}
	if strings.Contains(html[tableStart:tableEnd], "Total") {
		t.Errorf("charges table must not include a total row:\n%s", html[tableStart:tableEnd])
	}
}

func TestRenderInvoiceHTML_EmptyValuesAndDashes(t *testing.T) {
	data := RenderData{
		BodyHTML: `<span data-field="agency.logo"></span>` +
			`<span data-field="invoice.number"></span>` +
			`<span data-field="invoice.issued_at"></span>` +
			`<span data-field="invoice.due_date"></span>` +
			`<span data-field="invoice.total"></span>` +
			`<span data-field="placement.start_date"></span>` +
			`<span data-field="candidate.full_name"></span>` +
			`<span data-field="fields.undeclared"></span>` +
			`<span data-field="unknown"></span>` +
			`<div data-block="charges"></div>`,
		Fields: map[string]string{"undeclared": "   "},
	}
	html := RenderInvoiceHTML(data)
	for _, want := range []string{
		"(assigned on issue)",
		"€ 0,00",
		"<mark>[undeclared]</mark>",
		"<tr><th>Description</th><th>Amount</th></tr></table>",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in %s", want, html)
		}
	}
	if strings.Contains(html, "<img") {
		t.Errorf("empty logo produced an img: %s", html)
	}
	if got := strings.Count(html, "—"); got != 5 { // issued, due, placement start, candidate, unknown
		t.Errorf("dashes = %d, want 5 in %s", got, html)
	}
}

func TestRenderData_ApplyTemplateFallback(t *testing.T) {
	var data RenderData
	data.ApplyTemplate(nil)
	if data.BodyHTML != fallbackTemplateBody || data.TemplateFields == nil {
		t.Fatalf("fallback template not applied: %+v", data)
	}
	html := RenderInvoiceHTML(data)
	if strings.Contains(html, "data-field=") || strings.Contains(html, "data-block=") {
		t.Fatalf("fallback markers left: %s", html)
	}
}
