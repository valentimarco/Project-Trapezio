package handlers

import (
	"errors"
	"net/http"

	"gyver/internal/apperr"
	"gyver/internal/db"
	"gyver/internal/http/validate"
	"gyver/internal/repository"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
)

// registerBilling mounts /placements, /subscriptions (full CRUD) and /invoices
// (read plus audited PATCH).
func registerBilling(e *echo.Echo, d *db.DB) {
	registerPlacements(e, d)
	registerSubscriptions(e, d)
	registerInvoices(e, d)
}

// mapBillingErr is mapWriteErr plus the repository's missing-reference error
// and the placement role duplicate error/unique-index fallback.
func mapBillingErr(err error) error {
	var re *repository.RefError
	if errors.As(err, &re) {
		return refError(re.Field)
	}
	if errors.Is(err, repository.ErrDuplicateRole) ||
		db.IsUnique(err, "placements_client_candidate_role_uniq") {
		return apperr.Conflict("duplicate", "This candidate already has this role at this client")
	}
	return mapWriteErr(err)
}

func refError(field string) error {
	return &apperr.Error{Status: http.StatusUnprocessableEntity, Code: "invalid_reference",
		Message: "referenced record does not exist",
		Details: []validate.FieldError{{Field: field, Rule: "exists", Message: "referenced record does not exist"}}}
}

func fieldError(field, rule, msg string) error {
	return apperr.Validation([]validate.FieldError{{Field: field, Rule: rule, Message: msg}})
}

// uuidQuery parses an optional uuid query parameter (400 if malformed).
func uuidQuery(c *echo.Context, name string) (*uuid.UUID, error) {
	s := c.QueryParam(name)
	if s == "" {
		return nil, nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return nil, apperr.BadRequest(name + " must be a UUID")
	}
	return &id, nil
}

func registerPlacements(e *echo.Echo, d *db.DB) {
	r := repository.Placements{}
	e.GET("/placements", func(c *echo.Context) error {
		page, err := parsePage(c)
		if err != nil {
			return err
		}
		f := repository.PlacementFilter{}
		if f.ClientID, err = uuidQuery(c, "client_id"); err != nil {
			return err
		}
		if f.CandidateID, err = uuidQuery(c, "candidate_id"); err != nil {
			return err
		}
		switch c.QueryParam("active") {
		case "", "false":
		case "true":
			f.Active = true
		default:
			return apperr.BadRequest("active must be true or false")
		}
		switch c.QueryParam("unbilled") {
		case "", "false":
		case "true":
			f.Unbilled = true
		default:
			return apperr.BadRequest("unbilled must be true or false")
		}
		out, err := r.List(c.Request().Context(), d.X, f, page)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})
	e.GET("/placements/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		m, err := r.Get(c.Request().Context(), d.X, id)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, m)
	})
	bind := func(c *echo.Context, create bool) (repository.PlacementInput, error) {
		in, err := bindInput[repository.PlacementInput](c)
		if err == nil && in.Role != nil && *in.Role == "" {
			err = fieldError("role", "min", "must not be blank")
		}
		if err == nil && create {
			var ferrs []validate.FieldError
			if in.Role == nil {
				ferrs = append(ferrs, validate.FieldError{Field: "role", Rule: "required", Message: "is required"})
			}
			if in.RAL == nil {
				ferrs = append(ferrs, validate.FieldError{Field: "ral", Rule: "required", Message: "is required"})
			}
			if len(ferrs) > 0 {
				err = apperr.Validation(ferrs)
			}
		}
		if err == nil && !in.DateOrderOK() {
			err = fieldError("end_date", "gtefield", "must not be before start_date")
		}
		return in, err
	}
	e.POST("/placements", func(c *echo.Context) error {
		in, err := bind(c, true)
		if err != nil {
			return err
		}
		var m *repository.Placement
		// One transaction: the client's percentage is read (and locked) and copied atomically.
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) (err error) {
			m, err = r.Create(c.Request().Context(), tx.X, in)
			return err
		})
		if err != nil {
			return mapBillingErr(err)
		}
		return c.JSON(http.StatusCreated, m)
	})
	e.PUT("/placements/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		in, err := bind(c, false)
		if err != nil {
			return err
		}
		m, err := r.Update(c.Request().Context(), d.X, id, in)
		if err != nil {
			return mapBillingErr(err)
		}
		return c.JSON(http.StatusOK, m)
	})
	e.DELETE("/placements/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		if err := r.Delete(c.Request().Context(), d.X, id); err != nil {
			return mapErr(err) // 23503 on delete = still referenced by an invoice charge: 409 in_use
		}
		return c.NoContent(http.StatusNoContent)
	})
}

func registerSubscriptions(e *echo.Echo, d *db.DB) {
	r := repository.Subscriptions{}
	e.GET("/subscriptions", func(c *echo.Context) error {
		page, err := parsePage(c)
		if err != nil {
			return err
		}
		f := repository.SubscriptionFilter{Status: c.QueryParam("status")}
		if f.Status != "" && f.Status != "active" && f.Status != "cancelled" {
			return apperr.BadRequest("status must be active or cancelled")
		}
		if f.ClientID, err = uuidQuery(c, "client_id"); err != nil {
			return err
		}
		out, err := r.List(c.Request().Context(), d.X, f, page)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})
	e.GET("/subscriptions/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		m, err := r.Get(c.Request().Context(), d.X, id)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, m)
	})
	bind := func(c *echo.Context) (repository.SubscriptionInput, error) {
		in, err := bindInput[repository.SubscriptionInput](c)
		switch {
		case err != nil:
		case in.StatusConflict():
			err = fieldError("status", "conflict", "cannot be active when cancelled_at is set")
		case in.CancelledBeforeStart():
			err = fieldError("cancelled_at", "gtefield", "must not be before started_at")
		}
		return in, err
	}
	e.POST("/subscriptions", func(c *echo.Context) error {
		in, err := bind(c)
		if err != nil {
			return err
		}
		m, err := r.Create(c.Request().Context(), d.X, in)
		if err != nil {
			return mapBillingErr(err)
		}
		return c.JSON(http.StatusCreated, m)
	})
	e.PUT("/subscriptions/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		in, err := bind(c)
		if err != nil {
			return err
		}
		m, err := r.Update(c.Request().Context(), d.X, id, in)
		if err != nil {
			return mapBillingErr(err)
		}
		return c.JSON(http.StatusOK, m)
	})
	e.DELETE("/subscriptions/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		if err := r.Delete(c.Request().Context(), d.X, id); err != nil {
			return mapErr(err)
		}
		return c.NoContent(http.StatusNoContent)
	})
}

func registerInvoices(e *echo.Echo, d *db.DB) {
	r := repository.Invoices{}
	e.GET("/invoices", func(c *echo.Context) error {
		page, err := parsePage(c)
		if err != nil {
			return err
		}
		f := repository.InvoiceFilter{Status: c.QueryParam("status")}
		if f.Status != "" && !repository.ValidInvoiceStatus(f.Status) {
			return apperr.BadRequest("status must be blocked, ready_for_review or issued")
		}
		if f.ClientID, err = uuidQuery(c, "client_id"); err != nil {
			return err
		}
		out, err := r.List(c.Request().Context(), d.X, f, page)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})
	e.GET("/invoices/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		m, err := r.Get(c.Request().Context(), d.X, id)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, m)
	})
	// PATCH accepts only notes, po_number and a mandatory audit_reason; unknown
	// fields are rejected with 400 by the strict decoder.
	e.PATCH("/invoices/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		in, err := bindInput[repository.InvoicePatch](c)
		if err != nil {
			return err
		}
		if in.Notes == nil && in.PONumber == nil {
			return fieldError("notes", "required", "notes or po_number is required")
		}
		var m *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) (err error) {
			m, err = r.Patch(c.Request().Context(), tx.X, id, in)
			return err
		})
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, m)
	})
}
