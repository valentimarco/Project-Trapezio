package parse

import (
	"regexp"
	"strings"
)

var wsRe = regexp.MustCompile(`\s+`)

// text trims the value and collapses internal whitespace runs to one space.
func text(raw string) string {
	return strings.TrimSpace(wsRe.ReplaceAllString(raw, " "))
}
