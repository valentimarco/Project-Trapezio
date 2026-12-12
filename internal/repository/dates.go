package repository

import (
	"time"
)

// fmtDate renders an optional date as YYYY-MM-DD.
func fmtDate(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format(dateLayout)
	return &s
}

// parseDate parses an optional YYYY-MM-DD string.
func parseDate(s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	t, err := time.Parse(dateLayout, *s)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// RefError reports a reference (foreign key) to a row that does not exist.
type RefError struct{ Field string }

func (e *RefError) Error() string { return "store: " + e.Field + " references a missing record" }
