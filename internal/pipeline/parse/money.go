package parse

import (
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

var (
	// 1.234 / 1,234 / 1.234.567: full thousands groups of three digits.
	thousandsRe = regexp.MustCompile(`^[+-]?\d{1,3}([.,]\d{3})+$`)
	// A bare number with at most one decimal separator.
	validNumberRe = regexp.MustCompile(`^[+-]?\d+(\.\d+)?$`)

	// Currency symbols, the EUR literal and every space variant (regular,
	// non-breaking, narrow no-break) carry no meaning in a money cell.
	moneyNoiseRe = regexp.MustCompile(`(?i)[€$]|eur|[\s\x{00a0}\x{202f}]`)
)

// money parses a currency amount. Values are never handled as float64: the
// separators are normalized by hand and the string goes straight into
// decimal.NewFromString. The result carries exactly 2 decimal places. A
// negative amount is out_of_range; anything unparsable is unparseable.
func money(opts map[string]any, raw string) (Value, *Issue) {
	locale := "it"
	if l, ok := optString(opts, "locale"); ok && l != "" {
		locale = l
	}

	s := moneyNoiseRe.ReplaceAllString(strings.TrimSpace(raw), "")
	// A k/K suffix means thousands ("35k" -> 35000), independent of locale.
	mult := decimal.NewFromInt(1)
	if len(s) > 1 && (strings.HasSuffix(s, "k") || strings.HasSuffix(s, "K")) {
		mult = decimal.NewFromInt(1000)
		s = s[:len(s)-1]
	}
	if s == "" {
		return nil, &Issue{Code: IssueUnparseable, Message: "not a money amount: " + raw}
	}

	num, ok := normalizeNumber(s, locale)
	if !ok {
		return nil, &Issue{Code: IssueUnparseable, Message: "not a money amount: " + raw}
	}
	d, err := decimal.NewFromString(num)
	if err != nil {
		return nil, &Issue{Code: IssueUnparseable, Message: "not a money amount: " + raw}
	}
	d = d.Mul(mult)
	if d.Sign() < 0 {
		return nil, &Issue{Code: IssueOutOfRange, Message: "money cannot be negative: " + raw}
	}
	return d.Round(2), nil
}

// normalizeNumber turns a separator-carrying number into a plain decimal
// string with '.' as the only separator, according to the locale's
// conventions: in `it` the decimal separator is ',' and '.' groups thousands;
// in `en` the decimal separator is '.' and ',' groups thousands.
func normalizeNumber(s, locale string) (string, bool) {
	dots := strings.Count(s, ".")
	commas := strings.Count(s, ",")

	switch {
	case dots > 0 && commas > 0:
		// Both present: '.' is thousands, ',' is decimal (1.234.567,89 and
		// 1,234,567.89 normalize the same way).
		s = strings.ReplaceAll(s, ".", "")
		s = strings.ReplaceAll(s, ",", ".")
	case commas > 0:
		if locale == "en" {
			// ',' may only group thousands.
			if !thousandsRe.MatchString(s) {
				return "", false
			}
			s = strings.ReplaceAll(s, ",", "")
		} else {
			// ',' is the decimal separator; more than one is malformed.
			if commas != 1 {
				return "", false
			}
			s = strings.Replace(s, ",", ".", 1)
		}
	case dots > 0:
		if locale == "en" {
			// '.' is the decimal separator; more than one is malformed.
			if dots != 1 {
				return "", false
			}
		} else if thousandsRe.MatchString(s) {
			// '.' groups thousands (35.000 -> 35000); a lone dot with fewer
			// than three digits after it is a decimal point (35000.5).
			s = strings.ReplaceAll(s, ".", "")
		}
	}

	if !validNumberRe.MatchString(s) {
		return "", false
	}
	return s, true
}
