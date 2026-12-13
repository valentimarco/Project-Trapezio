package reader

import (
	"fmt"

	"github.com/xuri/excelize/v2"
)

// xlsxWorkbook wraps an excelize file. excelize opens files by path, which is
// why the storage interface exposes Path for local backends.
type xlsxWorkbook struct {
	f *excelize.File
}

func openXLSX(path string) (Workbook, error) {
	f, err := excelize.OpenFile(path, excelize.Options{RawCellValue: true})
	if err != nil {
		return nil, fmt.Errorf("reader: open %s: %w", path, err)
	}
	return &xlsxWorkbook{f: f}, nil
}

func (w *xlsxWorkbook) Sheets() []string { return w.f.GetSheetList() }

func (w *xlsxWorkbook) Rows(sheet string) (Rows, error) {
	r, err := w.f.Rows(sheet)
	if err != nil {
		return nil, fmt.Errorf("reader: rows of sheet %q: %w", sheet, err)
	}
	return &xlsxRows{r: r}, nil
}

func (w *xlsxWorkbook) Close() error {
	return w.f.Close()
}

type xlsxRows struct {
	r *excelize.Rows
}

func (r *xlsxRows) Next() bool { return r.r.Next() }

// Values returns the current row's raw cell values. RawCellValue keeps dates
// as serial number strings and numbers unformatted.
func (r *xlsxRows) Values() ([]string, error) {
	return r.r.Columns(excelize.Options{RawCellValue: true})
}

func (r *xlsxRows) Close() error { return r.r.Close() }
