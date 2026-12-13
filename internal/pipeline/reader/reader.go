// Package reader opens spreadsheets and CSV files as row iterators with raw
// cell values: a date cell surfaces as its Excel serial number string, so the
// deterministic parsers see exactly what the file holds.
package reader

import (
	"fmt"
	"strings"
)

// Workbook is one opened file. Call Close once with it.
type Workbook interface {
	// Sheets lists the sheet names in file order. A CSV file has exactly one
	// sheet, named after the file.
	Sheets() []string
	// Rows opens one sheet for iteration. Each returned Rows must be Closed.
	Rows(sheet string) (Rows, error)
	Close() error
}

// Rows iterates one sheet row by row. Values returns the row's raw cell
// values; empty cells in the tail shorten the slice.
//
// After Next returns false, call Values exactly once more: it reports a
// mid-file parse error, if any (reaching the end of the file is not an
// error). Closing without that call discards the error.
type Rows interface {
	Next() bool
	Values() ([]string, error)
	Close() error
}

// Open opens path as a workbook. ext is one of xlsx | xlsm | csv.
func Open(path, ext string) (Workbook, error) {
	switch strings.ToLower(ext) {
	case "xlsx", "xlsm":
		return openXLSX(path)
	case "csv":
		return openCSV(path)
	default:
		return nil, fmt.Errorf("reader: unsupported extension %q (want xlsx, xlsm or csv)", ext)
	}
}
