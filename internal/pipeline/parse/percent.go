package parse

import (
	"strings"

	"github.com/shopspring/decimal"
)

// percent parses a percentage. With scale `whole` a bare number already is a
// percentage (20 -> 20.00, 0.5 -> 0.50). Under any other scale — `auto`,
// `fraction`, none, or a name the LLM made up — a bare number is a fraction
// of one when it does not exceed 1 (0.125 -> 12.50) and a whole percentage
// otherwise (12.5 -> 12.50): a fraction of one never exceeds 1, and real
// sheets mix the two (a percent-formatted cell stores 0.125, a typed one
// 12.5). An explicit `%` sign marks the value as a whole percentage under any
// scale (20% -> 20.00). A result above 100 — or a negative one — is
// out_of_range.
// The result carries exactly 2 decimal places and is never computed through
// float64.
func percent(opts map[string]any, raw string) (Value, *Issue) {
	scale, _ := optString(opts, "scale")

	s := strings.TrimSpace(raw)
	explicit := strings.HasSuffix(s, "%")
	if explicit {
		s = strings.TrimSpace(strings.TrimSuffix(s, "%"))
	}
	// Excel raw values use '.', but a stray decimal comma is normalized.
	if strings.Count(s, ",") == 1 && !strings.Contains(s, ".") {
		s = strings.Replace(s, ",", ".", 1)
	}

	d, err := decimal.NewFromString(s)
	if err != nil {
		return nil, &Issue{Code: IssueUnparseable, Message: "not a percentage: " + raw}
	}
	if !explicit {
		// Under "whole" the number already is a percentage. Otherwise a
		// fraction of one can never exceed 1, so a bare number above 1
		// must be a typed whole percentage.
		if scale != "whole" && !d.GreaterThan(decimal.NewFromInt(1)) {
			d = d.Mul(decimal.NewFromInt(100))
		}
	}
	if d.GreaterThan(decimal.NewFromInt(100)) {
		return nil, &Issue{Code: IssueOutOfRange, Message: "percentage above 100: " + raw}
	}
	if d.Sign() < 0 {
		return nil, &Issue{Code: IssueOutOfRange, Message: "percentage cannot be negative: " + raw}
	}
	return d.Round(2), nil
}
