package handlers

import (
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"gyver/internal/apperr"
)

// SQLSTATE 23001 (restrict_violation) means the row is still referenced,
// exactly like 23503: both map to 409 in_use, never a raw 500.
func TestMapErr_RestrictViolationIsInUse(t *testing.T) {
	err := mapErr(&pgconn.PgError{Code: "23001", Message: "restrict"})
	ae, ok := err.(*apperr.Error)
	if !ok {
		t.Fatalf("mapped %T %v", err, err)
	}
	if ae.Status != 409 || ae.Code != "in_use" {
		t.Fatalf("got %d %s", ae.Status, ae.Code)
	}
}
