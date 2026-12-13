package parse

import (
	"strings"

	"github.com/shopspring/decimal"
)

// parseInt parses a whole number. Excel raw integer cells arrive as "42";
// float-notation integers like "42.0" are accepted, fractional values are not.
func parseInt(raw string) (Value, *Issue) {
	d, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil {
		return nil, &Issue{Code: IssueUnparseable, Message: "not an integer: " + raw}
	}
	if !d.IsInteger() {
		return nil, &Issue{Code: IssueUnparseable, Message: "not an integer: " + raw}
	}
	i := d.BigInt().Int64()
	return i, nil
}
