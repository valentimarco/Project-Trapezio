// Package parse turns raw Excel cell values (strings as excelize gives them
// with RawCellValue: true, so dates are serial numbers and numbers are
// unformatted) into typed values, driven by the parser names defined here and
// re-exported by the plan package. It is fully deterministic: no float
// arithmetic for money, no locale-dependent standard-library parsing.
package parse

import (
	"strings"
)

// Parser names how a column's raw cell values are turned into typed values.
// The vocabulary lives in this package, next to the parsers that implement
// it; the plan package re-exports it as plan.Parser.
type Parser string

const (
	ParserText      Parser = "text"
	ParserInt       Parser = "int"
	ParserMoney     Parser = "money"
	ParserPercent   Parser = "percent"
	ParserDate      Parser = "date"
	ParserBool      Parser = "bool"
	ParserEmailList Parser = "email_list"
	ParserFullName  Parser = "full_name"
)

// Value is one parsed cell: one of string, int64, decimal.Decimal, time.Time,
// bool, []string, or FullName.
type Value any

// Issue codes reported by the parsers.
const (
	IssueUnparseable   = "unparseable"
	IssueNameAmbiguous = "name_ambiguous"
	IssueOutOfRange    = "out_of_range"
)

// Issue is a per-cell problem: the value could not be turned into the target
// type, or it is out of the domain the target allows.
type Issue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// FullName is a person's name split into given name and surname.
type FullName struct {
	First string `json:"first_name"`
	Last  string `json:"last_name"`
}

// excelErrorCells are the literal values excelize yields for formula error
// cells. No parser accepts them.
var excelErrorCells = map[string]bool{
	"#N/A": true, "#VALUE!": true, "#DIV/0!": true,
	"#REF!": true, "#NAME?": true, "#NULL!": true, "#NUM!": true,
}

// Run parses one raw cell value. An empty or whitespace-only raw value is an
// empty cell: it returns (nil, nil) with no issue.
func Run(p Parser, opts map[string]any, raw string) (Value, *Issue) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if excelErrorCells[strings.ToUpper(trimmed)] {
		return nil, &Issue{Code: IssueUnparseable, Message: "Excel error cell " + trimmed}
	}
	switch p {
	case ParserText:
		return text(raw), nil
	case ParserInt:
		return parseInt(raw)
	case ParserMoney:
		return money(opts, raw)
	case ParserPercent:
		return percent(opts, raw)
	case ParserDate:
		return date(opts, raw)
	case ParserBool:
		return boolean(raw)
	case ParserEmailList:
		return emailList(raw)
	case ParserFullName:
		return fullName(opts, raw)
	default:
		return nil, &Issue{Code: IssueUnparseable, Message: "unknown parser " + string(p)}
	}
}

func optString(opts map[string]any, key string) (string, bool) {
	if opts == nil {
		return "", false
	}
	v, ok := opts[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

// optStrings reads a list-of-strings option; the plan may carry it as
// []string or []any.
func optStrings(opts map[string]any, key string) ([]string, bool) {
	if opts == nil {
		return nil, false
	}
	v, ok := opts[key]
	if !ok {
		return nil, false
	}
	switch items := v.(type) {
	case []string:
		return items, true
	case []any:
		out := make([]string, 0, len(items))
		for _, it := range items {
			s, ok := it.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	default:
		return nil, false
	}
}
