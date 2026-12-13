// Plan types: the per-sheet import plan the LLM proposes and the user edits,
// plus the live preview that runs the plan's parsers on sampled rows.
package plan

import (
	"gyver/internal/pipeline/parse"
)

// Column maps one spreadsheet column onto a catalog target.
type Column struct {
	Index  int    `json:"index"`
	Header string `json:"header"`
	Target Target `json:"target"`
	Parser Parser `json:"parser"`
	// ParserOptions is schema-flexible by design: the LLM picks the parser
	// and its free-form options (date formats, name orders, ...) per column,
	// so the key set is whatever the plan proposes and the parsers read.
	ParserOptions map[string]any `json:"parser_options"`
	Confidence    float64        `json:"confidence"`
	Rationale     string         `json:"rationale"`
}

// Sheet is the plan for one spreadsheet sheet.
type Sheet struct {
	Name           string            `json:"name"`
	Role           SheetRole         `json:"role"`
	ContinuationOf *string           `json:"continuation_of"`
	HeaderRow      int               `json:"header_row"`
	SkipReason     *string           `json:"skip_reason"`
	Columns        []Column          `json:"columns"`
	Defaults       map[Target]string `json:"defaults,omitempty"`
}

// PreviewCell is one cell of a preview row: the raw value, the parsed value,
// or the issue the parser raised.
type PreviewCell struct {
	Index  int          `json:"index"`
	Header string       `json:"header"`
	Target Target       `json:"target"`
	Parser Parser       `json:"parser"`
	Raw    string       `json:"raw"`
	Value  parse.Value  `json:"value"`
	Issue  *parse.Issue `json:"issue"`
}

// PreviewRow is one row of the live preview, one cell per planned column.
type PreviewRow []PreviewCell

// AllParsers returns the parser catalog in its canonical order.
func AllParsers() []Parser {
	return []Parser{
		ParserText, ParserInt, ParserMoney, ParserPercent,
		ParserDate, ParserBool, ParserEmailList, ParserFullName,
	}
}

// AllRoles returns the sheet roles in their canonical order.
func AllRoles() []SheetRole {
	return []SheetRole{RoleRecords, RoleContinuation, RoleSkip}
}

// EmptyPlan builds the fallback plan used when the LLM fails after its
// retries: every column is ignored and the user maps them in review.
func EmptyPlan(headers []string) Sheet {
	columns := make([]Column, len(headers))
	for i, header := range headers {
		columns[i] = Column{
			Index:         i,
			Header:        header,
			Target:        Ignore,
			Parser:        ParserText,
			ParserOptions: map[string]any{},
		}
	}
	return Sheet{
		Role:     RoleRecords,
		Columns:  columns,
		Defaults: map[Target]string{},
	}
}

// ColumnPlanOnly strips the sheet-level defaults, for persisting a confirmed
// plan in import_mappings: mappings are reused only for column layouts, while
// defaults stay on import_sheets.plan.
func ColumnPlanOnly(s Sheet) Sheet {
	s.Defaults = nil
	return s
}

// Preview parses sampled data rows through the plan's parsers, one cell per
// column: the parsed value, or the issue raised. Ignore columns carry the raw
// value only. Rows are data rows after the header, aligned to the sheet's
// columns; a missing trailing cell parses as an empty value.
func Preview(s Sheet, rows [][]string) []PreviewRow {
	out := make([]PreviewRow, 0, len(rows))
	for _, row := range rows {
		cells := make(PreviewRow, 0, len(s.Columns))
		for _, c := range s.Columns {
			raw := ""
			if c.Index >= 0 && c.Index < len(row) {
				raw = row[c.Index]
			}
			cell := PreviewCell{
				Index:  c.Index,
				Header: c.Header,
				Target: c.Target,
				Parser: c.Parser,
				Raw:    raw,
			}
			if c.Target != Ignore {
				cell.Value, cell.Issue = parse.Run(c.Parser, c.ParserOptions, raw)
			}
			cells = append(cells, cell)
		}
		out = append(out, cells)
	}
	return out
}
