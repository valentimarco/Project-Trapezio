package db

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// JSONB maps a jsonb column to a Go value. It exists because pgx over
// database/sql hands jsonb to Scan as raw bytes, not as a decoded value.
// Array columns need no such wrapper: text[] scans natively into []string and
// bigint[] into []int64 through database/sql (pgx 5.13).
type JSONB[T any] struct{ V T }

// Scan implements sql.Scanner.
func (j *JSONB[T]) Scan(src any) error {
	switch s := src.(type) {
	case nil:
		var zero T
		j.V = zero
		return nil
	case []byte:
		return json.Unmarshal(s, &j.V)
	case string:
		return json.Unmarshal([]byte(s), &j.V)
	}
	return fmt.Errorf("db: JSONB cannot scan %T", src)
}

// MarshalJSON renders the value itself, so a JSONB field in an API response
// is the column's JSON, not a {"V": …} wrapper.
func (j JSONB[T]) MarshalJSON() ([]byte, error) {
	return json.Marshal(j.V)
}

// Value implements driver.Valuer.
func (j JSONB[T]) Value() (driver.Value, error) {
	b, err := json.Marshal(j.V)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}
