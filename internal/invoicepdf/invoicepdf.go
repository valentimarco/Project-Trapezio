// Package invoicepdf renders an invoice's HTML document into PDF bytes.
//
// The default renderer is a small pure-Go fallback (fpdf) that needs no
// browser and is used in tests and when CHROME_BIN is unset. When CHROME_BIN
// points at a Chromium/Chrome binary, the optional headless-Chromium renderer
// (chromedp) prints the template HTML faithfully instead.
package invoicepdf

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/go-pdf/fpdf"
)

// PDFRenderer turns a complete HTML document into PDF bytes.
type PDFRenderer interface {
	Render(html string) ([]byte, error)
}

// New picks the Chromium renderer when chromeBin is set and the pure-Go
// fallback otherwise.
func New(chromeBin string) PDFRenderer {
	if strings.TrimSpace(chromeBin) != "" {
		return ChromiumRenderer{ChromeBin: strings.TrimSpace(chromeBin)}
	}
	return FallbackRenderer{}
}

// ChromiumRenderer prints the HTML with headless Chromium through chromedp.
// It is only selected when CHROME_BIN is configured.
type ChromiumRenderer struct {
	ChromeBin string
}

func (r ChromiumRenderer) Render(htmlDoc string) ([]byte, error) {
	if strings.TrimSpace(r.ChromeBin) == "" {
		return nil, fmt.Errorf("invoicepdf: CHROME_BIN is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts,
		chromedp.ExecPath(r.ChromeBin),
		chromedp.Flag("headless", "new"),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	tabCtx, cancelTab := chromedp.NewContext(allocCtx)
	defer cancelTab()

	dataURL := "data:text/html;charset=utf-8;base64," +
		base64.StdEncoding.EncodeToString([]byte(htmlDoc))
	if err := chromedp.Do(tabCtx,
		chromedp.Navigate(dataURL),
		chromedp.WaitReady(chromedp.CSS("body")),
	); err != nil {
		return nil, fmt.Errorf("invoicepdf: load HTML: %w", err)
	}
	pdf, err := chromedp.Run(tabCtx, chromedp.PrintToPDF(
		chromedp.PDFPaper(chromedp.PaperA4),
		chromedp.PDFPrintBackground(),
	))
	if err != nil {
		return nil, fmt.Errorf("invoicepdf: print to PDF: %w", err)
	}
	return pdf, nil
}

// FallbackRenderer draws the visible invoice content (paragraphs and tables)
// with fpdf. It is pure Go and does not need an external browser.
type FallbackRenderer struct{}

func (FallbackRenderer) Render(htmlDoc string) ([]byte, error) {
	blocks := extractBlocks(htmlDoc)
	if len(blocks) == 0 {
		blocks = []pdfBlock{{text: "Invoice"}}
	}
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(15, 15, 15)
	pdf.SetAutoPageBreak(true, 15)
	pdf.AddPage()
	tr := pdf.UnicodeTranslatorFromDescriptor("")
	const bottom = 280.0
	ensure := func(h float64) {
		if pdf.GetY()+h > bottom {
			pdf.AddPage()
		}
	}
	for _, b := range blocks {
		if b.table != nil {
			drawTable(pdf, tr, b.table, ensure)
			pdf.Ln(3)
			continue
		}
		style, size, lineH := "", 11.0, 6.0
		if b.heading {
			style, size, lineH = "B", 14.0, 8.0
		}
		pdf.SetFont("Helvetica", style, size)
		ensure(lineH)
		pdf.MultiCell(0, lineH, tr(b.text), "", "L", false)
		pdf.Ln(2)
	}
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, fmt.Errorf("invoicepdf: write PDF: %w", err)
	}
	return buf.Bytes(), nil
}

func drawTable(pdf *fpdf.Fpdf, tr func(string) string, rows [][]string, ensure func(float64)) {
	cols := 0
	for _, row := range rows {
		if len(row) > cols {
			cols = len(row)
		}
	}
	if cols == 0 {
		return
	}
	pageW, _ := pdf.GetPageSize()
	left, _, right, _ := pdf.GetMargins()
	colW := (pageW - left - right) / float64(cols)
	if colW < 10 {
		colW = 10
	}
	const lineH = 6.0
	for ri, row := range rows {
		ensure(lineH + 1)
		style := ""
		if ri == 0 {
			style = "B"
		}
		pdf.SetFont("Helvetica", style, 9)
		for ci := 0; ci < cols; ci++ {
			text := ""
			if ci < len(row) {
				text = tr(row[ci])
			}
			align := "L"
			if ci > 0 && ci == cols-1 {
				align = "R"
			}
			pdf.CellFormat(colW, lineH, text, "1", 0, align, false, 0, "")
		}
		pdf.Ln(lineH)
	}
}

type pdfBlock struct {
	text    string
	heading bool
	table   [][]string
}

func extractBlocks(htmlDoc string) []pdfBlock {
	doc, err := htmlParse(htmlDoc)
	if err != nil || doc == nil {
		return nil
	}
	var blocks []pdfBlock
	var inline strings.Builder
	flush := func() {
		text := strings.Join(strings.Fields(inline.String()), " ")
		if text != "" {
			blocks = append(blocks, pdfBlock{text: text})
		}
		inline.Reset()
	}
	var walk func(*htmlNode)
	walk = func(n *htmlNode) {
		if n.Type == htmlElementNode {
			switch n.Data {
			case "script", "style", "head", "title", "meta", "link":
				return
			case "table":
				flush()
				if rows := tableRows(n); len(rows) > 0 {
					blocks = append(blocks, pdfBlock{table: rows})
				}
				return
			case "br":
				inline.WriteString(" ")
				return
			case "h1", "h2", "h3", "h4", "h5", "h6":
				flush()
				if text := strings.Join(strings.Fields(nodeText(n)), " "); text != "" {
					blocks = append(blocks, pdfBlock{text: text, heading: true})
				}
				return
			case "p", "div", "li", "ul", "ol", "section", "article", "header",
				"footer", "main", "blockquote", "pre", "hr", "body", "html":
				flush()
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c)
				}
				flush()
				return
			}
		}
		if n.Type == htmlTextNode {
			inline.WriteString(n.Data)
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	flush()
	return blocks
}

func tableRows(table *htmlNode) [][]string {
	var rows [][]string
	var findRows func(*htmlNode)
	findRows = func(n *htmlNode) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == htmlElementNode && c.Data == "tr" {
				var cells []string
				for cell := c.FirstChild; cell != nil; cell = cell.NextSibling {
					if cell.Type == htmlElementNode && (cell.Data == "td" || cell.Data == "th") {
						cells = append(cells, strings.Join(strings.Fields(nodeText(cell)), " "))
					}
				}
				if len(cells) > 0 {
					rows = append(rows, cells)
				}
				continue
			}
			if c.Type == htmlElementNode && c.Data != "table" {
				findRows(c)
			}
		}
	}
	findRows(table)
	return rows
}

func nodeText(n *htmlNode) string {
	if n.Type == htmlTextNode {
		return n.Data
	}
	if n.Type == htmlElementNode && (n.Data == "script" || n.Data == "style") {
		return ""
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(nodeText(c))
	}
	return b.String()
}
