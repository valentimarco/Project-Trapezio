package reader_test

import (
	"regexp"
	"testing"

	"gyver/internal/pipeline/reader"
)

// The committed fixtures live at the repo root: three levels up from this
// package directory.
const bestXLSX = "../../../testdata/fixtures/best.xlsx"

// Raw cell values: a date column must surface as the Excel serial number
// string, not as a formatted date, so the deterministic parsers see exactly
// what the file holds.
func TestReader_XLSXRawValues(t *testing.T) {
	wb, err := reader.Open(bestXLSX, "xlsx")
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()

	sheets := wb.Sheets()
	if len(sheets) == 0 {
		t.Fatal("no sheets")
	}
	if sheets[0] != "Closing Q1" {
		t.Fatalf("first sheet = %q, want Closing Q1", sheets[0])
	}

	rows, err := wb.Rows(sheets[0])
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	if !rows.Next() {
		t.Fatal("no header row")
	}
	hdr, err := rows.Values()
	if err != nil {
		t.Fatal(err)
	}
	if len(hdr) == 0 {
		t.Fatal("empty header row")
	}

	if !rows.Next() {
		t.Fatal("no data row")
	}
	vals, err := rows.Values()
	if err != nil {
		t.Fatal(err)
	}
	// Excel serials for 2024–2026 dates are 5-digit numbers (45292..46023+).
	re := regexp.MustCompile(`^\d{5}$`)
	found := false
	for _, v := range vals {
		if re.MatchString(v) {
			found = true
		}
	}
	if !found {
		t.Fatalf("no date serial value in row 2: %q", vals)
	}
}

func TestReader_XLSXSecondSheet(t *testing.T) {
	wb, err := reader.Open(bestXLSX, "xlsx")
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()

	if len(wb.Sheets()) < 2 {
		t.Fatalf("want at least 2 sheets, got %v", wb.Sheets())
	}
	rows, err := wb.Rows(wb.Sheets()[1])
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal("second sheet has no header row")
	}
}

func TestReader_UnsupportedExt(t *testing.T) {
	if _, err := reader.Open(bestXLSX, "xls"); err == nil {
		t.Fatal("want error for unsupported extension")
	}
}
