// The LLM prompt for one sheet's plan (design doc, Stage 1 step 7): sheet
// name and row count, the head rows as they are, the sampled rows with their
// numbers, per-column distinct values and fill rates, the other sheets' names,
// signatures and row counts, and the target field catalog. Pruned columns are
// left out and every cell is truncated to keep the prompt small.
package pipeline

import (
	_ "embed"
	"fmt"
	"strings"
	"unicode/utf8"

	"gyver/internal/pipeline/plan"
)

var (
	// maxPromptCellRunes bounds one cell inside the prompt (Defaults().PromptCellRunes).
	maxPromptCellRunes = Defaults().PromptCellRunes
	// SchemaName is the llm.Request.SchemaName of a sheet-plan completion.
	SchemaName = "plan_sheet"
)

// SheetSummary describes one of the other sheets, so the LLM can spot
// continuations.
type SheetSummary struct {
	Name      string
	Signature string // hex, first 8 bytes of the header signature ("" when none)
	Rows      int
}

// SheetInput is everything the prompt needs from one sampled sheet.
type SheetInput struct {
	Name      string
	Rows      int // data rows
	HeaderRow int // 1-based row number as seen in the file, 0 when none detected
	Head      [][]string
	Header    []string // the detected header row's cells (nil when none detected)
	Samples   []SampledRow
	Fill      []int      // per raw column, non-empty data rows
	Distinct  [][]string // per raw column, up to five distinct values
	Kept      []int      // raw column indexes kept after pruning
}

// Build renders the system and user prompt of one sheet-plan completion.
func Build(sheet SheetInput, others []SheetSummary) (system, user string) {
	system = sheetSystemPrompt()

	var b strings.Builder
	fmt.Fprintf(&b, "SHEET: %s\n", sheet.Name)
	fmt.Fprintf(&b, "DATA ROWS: %d\n", sheet.Rows)
	if sheet.HeaderRow > 0 {
		fmt.Fprintf(&b, "HEADER ROW: %d (detected; you may correct it)\n", sheet.HeaderRow)
	} else {
		b.WriteString("HEADER ROW: none detected; decide it from the rows below\n")
	}

	b.WriteString("\nHEAD ROWS (the first raw rows, as they are):\n")
	for i, row := range sheet.Head {
		fmt.Fprintf(&b, "row %d: %s\n", i+1, joinCells(row))
	}

	// When the header row sits beyond the 10-row head window its cells are
	// not visible in the head; send them explicitly (truncated like every
	// cell).
	if sheet.HeaderRow > len(sheet.Head) && len(sheet.Header) > 0 {
		fmt.Fprintf(&b, "\nHEADER ROW (row %d): %s\n", sheet.HeaderRow, joinCells(sheet.Header))
	}

	if len(sheet.Samples) > 0 {
		b.WriteString("\nSAMPLED ROWS (whole rows picked across the sheet):\n")
		for _, s := range sheet.Samples {
			fmt.Fprintf(&b, "row %d: %s\n", s.RowNumber, joinCells(s.Values))
		}
	}

	if len(sheet.Kept) > 0 {
		b.WriteString("\nCOLUMNS (empty columns are hidden):\n")
		headers := headerCells(sheet)
		for _, idx := range sheet.Kept {
			fill := 0
			if idx < len(sheet.Fill) {
				fill = sheet.Fill[idx]
			}
			pct := 0
			if sheet.Rows > 0 {
				pct = fill * 100 / sheet.Rows
			}
			fmt.Fprintf(&b, "- [%d] %q (fill %d/%d = %d%%)", idx, truncate(headers[idx]), fill, sheet.Rows, pct)
			if idx < len(sheet.Distinct) && len(sheet.Distinct[idx]) > 0 {
				vals := make([]string, len(sheet.Distinct[idx]))
				for i, v := range sheet.Distinct[idx] {
					vals[i] = truncate(v)
				}
				fmt.Fprintf(&b, ": %s", strings.Join(vals, ", "))
			}
			b.WriteString("\n")
		}
	}

	if len(others) > 0 {
		b.WriteString("\nOTHER SHEETS in this file:\n")
		for _, o := range others {
			fmt.Fprintf(&b, "- %s (signature %s, %d rows)\n", o.Name, orNone(o.Signature), o.Rows)
		}
	}

	return system, b.String()
}

// promptMD is the fixed instruction half of the completion, kept as an
// editable markdown template ({{catalog}} fills from the plan package).
//
//go:embed prompt.md
var promptMD string

// sheetSystemPrompt renders the embedded template: the placeholders are
// plain-substituted (the catalog is a plain comma list, not JSON).
func sheetSystemPrompt() string {
	catalog := strings.Join(targetStrings(), ", ")
	out := strings.ReplaceAll(promptMD, "{{catalog}}", catalog)
	return out
}

func targetStrings() []string {
	targets := plan.AllTargets()
	out := make([]string, len(targets))
	for i, t := range targets {
		out[i] = string(t)
	}
	return out
}

// headerCells returns the header text per raw column index: the detected
// header row's cells when known, else the row at that position inside the
// head, or "" where the header row has no cell.
func headerCells(sheet SheetInput) []string {
	if len(sheet.Header) > 0 {
		out := append([]string(nil), sheet.Header...)
		for len(out) < len(sheet.Fill) {
			out = append(out, "")
		}
		return out
	}
	out := make([]string, 0, len(sheet.Fill))
	if sheet.HeaderRow >= 1 && sheet.HeaderRow <= len(sheet.Head) {
		out = append(out, sheet.Head[sheet.HeaderRow-1]...)
	}
	for len(out) < len(sheet.Fill) {
		out = append(out, "")
	}
	return out
}

// joinCells renders one row's cells, truncated, pipe-separated.
func joinCells(row []string) string {
	if len(row) == 0 {
		return "(empty)"
	}
	cells := make([]string, len(row))
	for i, v := range row {
		cells[i] = truncate(v)
	}
	return strings.Join(cells, " | ")
}

// truncate cuts s to maxPromptCellRunes runes.
func truncate(s string) string {
	if utf8.RuneCountInString(s) <= maxPromptCellRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxPromptCellRunes-1]) + "…"
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
