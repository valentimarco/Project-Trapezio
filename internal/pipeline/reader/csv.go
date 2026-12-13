package reader

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// A CSV file is one sheet named after the file (without extension).
type csvWorkbook struct {
	path string
	name string
}

func openCSV(path string) (Workbook, error) {
	return &csvWorkbook{path: path, name: sheetName(path)}, nil
}

func sheetName(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func (w *csvWorkbook) Sheets() []string { return []string{w.name} }

func (w *csvWorkbook) Rows(sheet string) (Rows, error) {
	if sheet != w.name {
		return nil, fmt.Errorf("reader: unknown sheet %q (want %q)", sheet, w.name)
	}
	f, err := os.Open(w.path)
	if err != nil {
		return nil, fmt.Errorf("reader: open %s: %w", w.path, err)
	}
	sep, err := sniffSeparator(w.path)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("reader: rewind %s: %w", w.path, err)
	}
	r := csv.NewReader(f)
	r.Comma = sep
	// Real exports can have ragged rows; the parsers tolerate short rows.
	r.FieldsPerRecord = -1
	return &csvRows{f: f, r: r}, nil
}

func (w *csvWorkbook) Close() error { return nil }

// sniffSeparator reads the first non-empty line and picks the most frequent
// of the three supported separators (`,` / `;` / tab); ties favor `;` first, then tab, then `,`.
func sniffSeparator(path string) (rune, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("reader: open %s: %w", path, err)
	}
	defer f.Close()
	br := bufio.NewReader(f)
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			return pickSeparator(line), nil
		}
		if err != nil {
			// Empty file or only blank lines: the default separator.
			return ',', nil
		}
	}
}

func pickSeparator(line []byte) rune {
	var semi, tab, comma int
	for _, b := range line {
		switch b {
		case ';':
			semi++
		case '\t':
			tab++
		case ',':
			comma++
		}
	}
	switch {
	case semi > 0 && semi >= tab && semi >= comma:
		return ';'
	case tab > 0 && tab >= comma:
		return '\t'
	default:
		return ','
	}
}

type csvRows struct {
	f *os.File
	r *csv.Reader

	rec []string
	err error
}

// Next advances to the next record. When it returns false, the iteration is
// over: Values then reports a mid-file parse error, if one occurred
// (io.EOF — the clean end — is reported as no error).
func (r *csvRows) Next() bool {
	r.rec, r.err = r.r.Read()
	if r.err != nil {
		if errors.Is(r.err, io.EOF) {
			r.rec, r.err = nil, nil // clean end, not an error
		}
		return false
	}
	// The BOM of the very first field would otherwise become part of the
	// first header name.
	if len(r.rec) > 0 {
		r.rec[0] = strings.TrimPrefix(r.rec[0], "\uFEFF")
	}
	return true
}

func (r *csvRows) Values() ([]string, error) { return r.rec, r.err }

func (r *csvRows) Close() error { return r.f.Close() }
