package invoicepdf

import (
	"bytes"
	"testing"
)

func TestNewSelectsFallbackWhenChromeBinEmpty(t *testing.T) {
	if _, ok := New("").(FallbackRenderer); !ok {
		t.Fatalf("New(\"\") did not select FallbackRenderer")
	}
	if _, ok := New("   ").(FallbackRenderer); !ok {
		t.Fatalf("New(blank) did not select FallbackRenderer")
	}
	if c, ok := New("/usr/bin/chromium").(ChromiumRenderer); !ok || c.ChromeBin != "/usr/bin/chromium" {
		t.Fatalf("New(path) = %#v", New("/usr/bin/chromium"))
	}
}

func TestFallbackRendererProducesPDF(t *testing.T) {
	html := `<!doctype html><html><head><style>body{color:red}</style></head><body>
		<h1>Gyver Recruiting</h1>
		<p>Client: Acme S.p.A.</p>
		<p>Invoice 2026/0042</p>
		<table>
			<tr><th>Description</th><th>Amount</th></tr>
			<tr><td>Success fee</td><td>€ 5.250,00</td></tr>
		</table>
		<p><strong>Total: € 5.250,00</strong></p>
	</body></html>`
	pdf, err := FallbackRenderer{}.Render(html)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("not a PDF: %q", pdf[:min(len(pdf), 20)])
	}
	if len(pdf) < 500 {
		t.Fatalf("PDF suspiciously small: %d bytes", len(pdf))
	}
	if !bytes.Contains(pdf, []byte("/Type /Page")) {
		t.Fatalf("PDF has no page object")
	}
	// Empty/odd input still produces a valid PDF.
	pdf, err = FallbackRenderer{}.Render("")
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("empty render: %v, %q", err, pdf)
	}
}
