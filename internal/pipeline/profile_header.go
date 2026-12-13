// Header row detection and the header signature. The heuristic and the
// normalization are binding (design doc, Stage 1 steps 2 and 3).
package pipeline

import (
	"crypto/sha256"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	// maxHeaderCellRunes bounds one header cell: anything longer is a note
	// line or a title, not a column name.
	maxHeaderCellRunes = 40
	// minHeaderCells: a real header names several columns; a lone filled cell
	// is a title or a note line.
	minHeaderCells = 2
)

// Detect returns the 0-based index of the header row within first, the
// sheet's leading rows (a detection window of about 50 rows), or -1 when no
// row qualifies.
//
// A row qualifies when
//   - at least 60% of the sheet's columns hold non-empty strings of at most
//     40 characters (and at least two cells do — a lone title line must not
//     pass on a 1-column sheet), and
//   - each of the next 3 rows (as far as they exist) has at least 50% of the
//     sheet's columns filled.
//
// The width is the number of columns that are non-empty in ANY of the given
// rows, not the raw row length: a wide sheet whose 30 real columns sit
// scattered over 1,000 slots must still pass, and a one-cell title row above
// a 20-column header must still fail.
func Detect(first [][]string) int {
	if len(first) == 0 {
		return -1
	}
	var mask []bool
	for _, row := range first {
		for i, cell := range row {
			for i >= len(mask) {
				mask = append(mask, false)
			}
			if strings.TrimSpace(cell) != "" {
				mask[i] = true
			}
		}
	}
	width := 0
	for _, m := range mask {
		if m {
			width++
		}
	}
	if width < minHeaderCells {
		return -1
	}

	filled := func(row []string) int {
		n := 0
		for i := 0; i < len(row) && i < len(mask); i++ {
			if mask[i] && strings.TrimSpace(row[i]) != "" {
				n++
			}
		}
		return n
	}

	for i, row := range first {
		short := 0
		for j := 0; j < len(row) && j < len(mask); j++ {
			v := strings.TrimSpace(row[j])
			if v != "" && utf8.RuneCountInString(v) <= maxHeaderCellRunes {
				short++
			}
		}
		if short < minHeaderCells || short*100 < 60*width {
			continue
		}
		shapeOK := true
		for k := 1; k <= 3 && i+k < len(first); k++ {
			if filled(first[i+k])*100 < 50*width {
				shapeOK = false
				break
			}
		}
		if shapeOK {
			return i
		}
	}
	return -1
}

// Signature hashes the headers into the layout fingerprint import_mappings is
// keyed by: SHA-256 over the headers normalized (lowercase, trimmed, accents
// stripped, whitespace collapsed) and joined with \x1f.
func Signature(headers []string) []byte {
	h := sha256.New()
	for i, header := range headers {
		if i > 0 {
			h.Write([]byte{'\x1f'})
		}
		h.Write([]byte(NormalizeHeader(header)))
	}
	return h.Sum(nil)
}

// NormalizeHeader folds one header name: trim, lowercase, strip accents
// (NFD + drop combining marks) and collapse inner whitespace.
func NormalizeHeader(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
