package parse

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// defaultDateFormats lists every format the plan knows, in try order.
var defaultDateFormats = []string{
	"excel_serial", "yyyy-mm-dd", "dd/mm/yyyy", "mm/yyyy",
	"month_name_it yyyy", "month_name_en yyyy",
}

var monthNamesIT = map[string]time.Month{
	"gennaio": time.January, "febbraio": time.February, "marzo": time.March,
	"aprile": time.April, "maggio": time.May, "giugno": time.June,
	"luglio": time.July, "agosto": time.August, "settembre": time.September,
	"ottobre": time.October, "novembre": time.November, "dicembre": time.December,
}

var monthNamesEN = map[string]time.Month{
	"january": time.January, "february": time.February, "march": time.March,
	"april": time.April, "may": time.May, "june": time.June,
	"july": time.July, "august": time.August, "september": time.September,
	"october": time.October, "november": time.November, "december": time.December,
	"jan": time.January, "feb": time.February, "mar": time.March,
	"apr": time.April, "jun": time.June, "jul": time.July,
	"aug": time.August, "sep": time.September, "oct": time.October,
	"nov": time.November, "dec": time.December,
}

// date parses a date cell trying the known formats, configured ones first
// (see dateTryOrder). Excel serials use the 1900 system, including its
// leap-year bug: serial 1 is 1900-01-01 and the nonexistent serial 60
// (1900-02-29) is unparseable. Day components are validated against the month,
// so 31/02/2026 is unparseable rather than silently rolling over. With
// granularity `month` the day is always set to 1.
func date(opts map[string]any, raw string) (Value, *Issue) {
	configured, _ := optStrings(opts, "formats")
	formats := dateTryOrder(configured)
	granularity := "day"
	if g, ok := optString(opts, "granularity"); ok && g != "" {
		granularity = g
	}

	s := strings.TrimSpace(raw)
	for _, f := range formats {
		t, ok := parseDateWith(f, s)
		if !ok {
			continue
		}
		if granularity == "month" {
			t = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
		}
		return t, nil
	}
	return nil, &Issue{Code: IssueUnparseable, Message: "not a recognizable date: " + raw}
}

// dateTryOrder is the configured formats the parser knows, in their order,
// followed by every other known format. The known formats never overlap (each
// has its own separator or part count), so a narrower list would only reject
// valid dates — and the plan's list comes from the LLM, which invents names
// ("MM/YYYY", "%d/%m/%Y", "excel serial") that match none of them.
func dateTryOrder(configured []string) []string {
	out := make([]string, 0, len(defaultDateFormats))
	seen := make(map[string]bool, len(defaultDateFormats))
	for _, f := range slices.Concat(configured, defaultDateFormats) {
		if !seen[f] && slices.Contains(defaultDateFormats, f) {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// parseDateWith applies one named format; ok is false when the value does not
// match it.
func parseDateWith(format, s string) (time.Time, bool) {
	switch format {
	case "excel_serial":
		return parseExcelSerial(s)
	case "yyyy-mm-dd":
		parts, ok := splitNumeric(s, "-")
		if !ok || len(parts) != 3 {
			return time.Time{}, false
		}
		day, ok := atoi(parts[2])
		if !ok {
			return time.Time{}, false
		}
		return makeDay(day, parts[1], parts[0])
	case "dd/mm/yyyy":
		return parseDayMonthYear(s)
	case "mm/yyyy":
		parts, ok := splitNumeric(s, "/")
		if !ok || len(parts) != 2 {
			return time.Time{}, false
		}
		return makeDay(1, parts[0], parts[1])
	case "month_name_it yyyy":
		return parseMonthName(s, monthNamesIT)
	case "month_name_en yyyy":
		return parseMonthName(s, monthNamesEN)
	default:
		return time.Time{}, false
	}
}

// parseExcelSerial converts an Excel 1900-system serial number to a UTC date.
// Serials 1..59 map from the base 1899-12-31, serial 60 is the fake leap day
// and is rejected, and serials >= 61 map from the base 1899-12-30 so the
// sequence stays continuous.
func parseExcelSerial(s string) (time.Time, bool) {
	d, err := decimal.NewFromString(s)
	if err != nil || !d.IsInteger() {
		return time.Time{}, false
	}
	serial := d.BigInt().Int64()
	if serial < 1 || serial == 60 {
		return time.Time{}, false
	}
	base := time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	if serial > 60 {
		base = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	}
	return base.AddDate(0, 0, int(serial)), true
}

func parseDayMonthYear(s string) (time.Time, bool) {
	parts, ok := splitNumeric(s, "/")
	if !ok || len(parts) != 3 {
		return time.Time{}, false
	}
	day, ok := atoi(parts[0])
	if !ok {
		return time.Time{}, false
	}
	return makeDay(day, parts[1], parts[2])
}

// parseMonthName accepts "Marzo 2026" and "2026 Marzo", case-insensitively.
func parseMonthName(s string, names map[string]time.Month) (time.Time, bool) {
	fields := strings.Fields(s)
	if len(fields) != 2 {
		return time.Time{}, false
	}
	a, b := strings.ToLower(fields[0]), strings.ToLower(fields[1])
	_, aIsName := names[a]
	_, bIsName := names[b]
	var name, yearStr string
	switch {
	case aIsName && !bIsName:
		name, yearStr = a, b
	case bIsName && !aIsName:
		name, yearStr = b, a
	default:
		return time.Time{}, false
	}
	return makeDay(1, monthNumber(names[name]), yearStr)
}

func monthNumber(m time.Month) string {
	return strconv.Itoa(int(m))
}

// makeDay builds a UTC date from a numeric day plus month/year strings,
// rejecting impossible components (Go's time.Date would normalize 31/02 into
// March instead of failing, so the day is checked against the month's length).
func makeDay(day int, monthStr, yearStr string) (time.Time, bool) {
	month, ok := atoi(monthStr)
	if !ok || month < 1 || month > 12 {
		return time.Time{}, false
	}
	year, ok := atoi(yearStr)
	if !ok || year < 1 {
		return time.Time{}, false
	}
	if day < 1 || day > daysIn(time.Month(month), year) {
		return time.Time{}, false
	}
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC), true
}

func daysIn(m time.Month, year int) int {
	return time.Date(year, m+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// splitNumeric splits s on sep and checks every part is a run of digits.
func splitNumeric(s, sep string) ([]string, bool) {
	parts := strings.Split(s, sep)
	for _, p := range parts {
		if !allDigits(p) {
			return nil, false
		}
	}
	return parts, true
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func atoi(s string) (int, bool) {
	if !allDigits(s) {
		return 0, false
	}
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
		if n > 999999 {
			return 0, false
		}
	}
	return n, true
}
