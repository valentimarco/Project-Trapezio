package parse

import (
	"regexp"
	"strings"
	"unicode"
)

var emailRe = regexp.MustCompile(`^[a-z0-9._%+\-]+@[a-z0-9\-]+(\.[a-z0-9\-]+)*\.[a-z]{2,}$`)

// emailList splits a cell on ',', ';' or whitespace, lowercases each address
// and rejects the whole value with unparseable if any address is invalid.
func emailList(raw string) (Value, *Issue) {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || unicode.IsSpace(r)
	})
	emails := make([]string, 0, len(fields))
	for _, f := range fields {
		e := strings.ToLower(strings.TrimSpace(f))
		if !emailRe.MatchString(e) {
			return nil, &Issue{Code: IssueUnparseable, Message: "not a valid email address: " + f}
		}
		emails = append(emails, e)
	}
	return emails, nil
}
