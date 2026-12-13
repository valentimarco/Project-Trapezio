package reader_test

import (
	"os"
	"path/filepath"
	"testing"

	"gyver/internal/pipeline/reader"
)

// A CSV is one sheet named after the file; the `;` separator is sniffed and a
// UTF-8 BOM is stripped (an Italian Excel export).
func TestReader_CSVSemicolonBOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clienti.csv")
	if err := os.WriteFile(path, []byte("\ufeffa;b\n1;2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wb, err := reader.Open(path, "csv")
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()

	if got := wb.Sheets(); len(got) != 1 || got[0] != "clienti" {
		t.Fatalf("sheets = %v, want [clienti]", got)
	}

	rows, err := wb.Rows("clienti")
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
	if len(hdr) != 2 || hdr[0] != "a" || hdr[1] != "b" {
		t.Fatalf("header = %q, want [a b]", hdr)
	}

	if !rows.Next() {
		t.Fatal("no data row")
	}
	vals, err := rows.Values()
	if err != nil {
		t.Fatal(err)
	}
	if len(vals) != 2 || vals[0] != "1" || vals[1] != "2" {
		t.Fatalf("row = %q, want [1 2]", vals)
	}

	if rows.Next() {
		t.Fatal("unexpected extra row")
	}
	// Clean end: the final Values call reports no error.
	if _, err := rows.Values(); err != nil {
		t.Fatalf("clean end reported an error: %v", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReader_CSVSniffsCommaAndTab(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		data string
		want []string
	}{
		{"comma", "h1,h2\n1,2\n", []string{"h1", "h2"}},
		{"tab", "h1\th2\n1\t2\n", []string{"h1", "h2"}},
	} {
		path := filepath.Join(dir, tc.name+".csv")
		if err := os.WriteFile(path, []byte(tc.data), 0o644); err != nil {
			t.Fatal(err)
		}
		wb, err := reader.Open(path, "csv")
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		rows, err := wb.Rows(wb.Sheets()[0])
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !rows.Next() {
			t.Fatalf("%s: no header row", tc.name)
		}
		hdr, err := rows.Values()
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(hdr) != len(tc.want) || hdr[0] != tc.want[0] || hdr[1] != tc.want[1] {
			t.Fatalf("%s: header = %q, want %q", tc.name, hdr, tc.want)
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if err := wb.Close(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
}

// After Next returns false, Values must surface a mid-file CSV parse error
// (reaching the end of the file is not one): a row iterator that swallowed
// the error would silently truncate an import.
func TestCSV_MidFileErrorSurfaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rotto.csv")
	// A bare quote inside the third record's field is a CSV parse error.
	if err := os.WriteFile(path, []byte("a,b\n1,2\n\"bad\"quote,3\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wb, err := reader.Open(path, "csv")
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()

	rows, err := wb.Rows("rotto")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	if !rows.Next() {
		t.Fatal("no header row")
	}
	if _, err := rows.Values(); err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatal("no first data row")
	}
	if _, err := rows.Values(); err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Fatal("expected iteration to stop on the parse error")
	}
	_, err = rows.Values()
	if err == nil {
		t.Fatal("mid-file parse error not surfaced after Next returned false")
	}
}
