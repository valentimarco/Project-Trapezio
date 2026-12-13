package parse

import "strings"

var (
	boolTrue  = map[string]bool{"sì": true, "si": true, "yes": true, "y": true, "x": true, "true": true, "1": true, "vero": true}
	boolFalse = map[string]bool{"no": true, "n": true, "false": true, "0": true, "falso": true}
)

// boolean parses a truthy/falsy cell. Matching is case-insensitive; the
// Italian accented forms are matched by their lowercase form.
func boolean(raw string) (Value, *Issue) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case boolTrue[s]:
		return true, nil
	case boolFalse[s]:
		return false, nil
	default:
		return nil, &Issue{Code: IssueUnparseable, Message: "not a yes/no value: " + raw}
	}
}
