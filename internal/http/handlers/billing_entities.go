package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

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

// boolQuery parses an optional true/false query parameter (400 if malformed).
func boolQuery(c *echo.Context, name string) (*bool, error) {
	switch s := c.QueryParam(name); s {
	case "":
		return nil, nil
	case "true":
		v := true
		return &v, nil
	case "false":
		v := false
		return &v, nil
	default:
		return nil, apperr.BadRequest(name + " must be true or false")
	}
}

type fillInput struct {
	Values []repository.FillValue `json:"values"`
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

func mapInvoiceMutationErr(err error, wrongStateMsg string) error {
	var ife *repository.InvoiceFieldErrors
	if errors.As(err, &ife) {
		return apperr.Validation(ife.Fields)
	}
	if errors.Is(err, repository.ErrWrongState) {
		return apperr.Conflict("wrong_state", wrongStateMsg)
	}
	if errors.Is(err, repository.ErrNotFound) {
		return apperr.NotFound("not found")
	}
	return mapBillingErr(err)
}

type invoicePlacementsInput struct {
	PlacementIDs []uuid.UUID `json:"placement_ids"`
}

func registerInvoices(e *echo.Echo, d *db.DB) {
	r := repository.Invoices{}
	e.POST("/invoices", func(c *echo.Context) error {
		var in repository.ManualInvoiceInput
		if err := validate.Bind(c, &in); err != nil {
			return err
		}
		if err := validate.Struct(&in); err != nil {
			return err
		}
		var m *repository.Invoice
		err := d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			m, err = r.CreateManual(c.Request().Context(), tx.X, in)
			return err
		})
		if err != nil {
			return mapInvoiceMutationErr(err, "Only a blocked or ready-for-review invoice can be changed")
		}
		emitChanged(c.Request().Context(), d, "invoices", m.ID)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusCreated, m)
	})
	e.GET("/invoices", func(c *echo.Context) error {
		page, err := parsePage(c)
		if err != nil {
			return err
		}
		f := repository.InvoiceFilter{
			Status:         c.QueryParam("status"),
			DeliveryStatus: c.QueryParam("delivery_status"),
			Q:              c.QueryParam("q"),
		}
		if f.Status != "" && !repository.ValidInvoiceStatus(f.Status) {
			return apperr.BadRequest("status must be blocked, ready_for_review, issued or paid")
		}
		if f.DeliveryStatus != "" && !repository.ValidDeliveryStatus(f.DeliveryStatus) {
			return apperr.BadRequest("delivery_status must be not_sent, queued, sent or failed")
		}
		if f.ClientID, err = uuidQuery(c, "client_id"); err != nil {
			return err
		}
		if f.Overdue, err = boolQuery(c, "overdue"); err != nil {
			return err
		}
		if f.HasMissing, err = boolQuery(c, "has_missing"); err != nil {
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
		emitChanged(c.Request().Context(), d, "invoices", m.ID)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusOK, m)
	})
	e.DELETE("/invoices/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			return r.Delete(c.Request().Context(), tx.X, id)
		})
		if errors.Is(err, repository.ErrWrongState) {
			return apperr.Conflict("wrong_state", "Only a blocked or ready-for-review invoice can be deleted")
		}
		if err != nil {
			return mapErr(err)
		}
		emitChanged(c.Request().Context(), d, "invoices", id)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.NoContent(http.StatusNoContent)
	})
	e.POST("/invoices/:id/fill", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		var in fillInput
		if err := validate.Bind(c, &in); err != nil {
			return err
		}
		if len(in.Values) == 0 {
			return fieldError("values", "required", "At least one value is required")
		}
		for i, v := range in.Values {
			if v.Key == "" {
				return fieldError(fmt.Sprintf("values[%d].key", i), "required", "A key is required")
			}
		}
		var m *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			m, err = r.Fill(c.Request().Context(), tx.X, id, in.Values)
			return err
		})
		var fe *repository.FillError
		if errors.As(err, &fe) {
			return fieldError(fe.Field, fe.Rule, fe.Message)
		}
		if errors.Is(err, repository.ErrWrongState) {
			return apperr.Conflict("wrong_state", "Only a blocked or ready-for-review invoice can be filled")
		}
		if err != nil {
			return mapErr(err)
		}
		emitChanged(c.Request().Context(), d, "invoices", m.ID)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusOK, m)
	})
	e.POST("/invoices/:id/placements", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		var in invoicePlacementsInput
		if err := validate.Bind(c, &in); err != nil {
			return err
		}
		if len(in.PlacementIDs) == 0 {
			return fieldError("placement_ids", "required", "At least one placement is required")
		}
		var m *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			m, err = r.AddPlacements(c.Request().Context(), tx.X, id, in.PlacementIDs)
			return err
		})
		if err != nil {
			return mapInvoiceMutationErr(err, "Only a blocked or ready-for-review invoice can add candidates")
		}
		emitChanged(c.Request().Context(), d, "invoices", m.ID)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusOK, m)
	})
	e.DELETE("/invoices/:id/placements/:placementId", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		placementID, err := uuid.Parse(c.Param("placementId"))
		if err != nil {
			return apperr.NotFound("The placement is not on this invoice")
		}
		var m *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			m, err = r.RemovePlacement(c.Request().Context(), tx.X, id, placementID)
			return err
		})
		if errors.Is(err, repository.ErrNotFound) {
			return apperr.NotFound("The placement is not on this invoice")
		}
		if err != nil {
			return mapInvoiceMutationErr(err, "Only a blocked or ready-for-review invoice can change its candidates")
		}
		emitChanged(c.Request().Context(), d, "invoices", m.ID)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusOK, m)
	})
	e.POST("/invoices/:id/charges", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		in, err := bindInput[repository.ChargeInput](c)
		if err != nil {
			return err
		}
		var m *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			m, err = r.AddCharge(c.Request().Context(), tx.X, id, in)
			return err
		})
		if err != nil {
			return mapInvoiceMutationErr(err, "Only a blocked or ready-for-review invoice can change its lines")
		}
		emitChanged(c.Request().Context(), d, "invoices", m.ID)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusCreated, m)
	})
	e.PUT("/invoices/:id/charges/:chargeId", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		chargeID, err := uuid.Parse(c.Param("chargeId"))
		if err != nil {
			return apperr.NotFound("The charge is not on this invoice")
		}
		in, err := bindInput[repository.ChargeInput](c)
		if err != nil {
			return err
		}
		var m *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			m, err = r.UpdateCharge(c.Request().Context(), tx.X, id, chargeID, in)
			return err
		})
		if err != nil {
			return mapInvoiceMutationErr(err, "Only a blocked or ready-for-review invoice can change its lines")
		}
		emitChanged(c.Request().Context(), d, "invoices", m.ID)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusOK, m)
	})
	e.DELETE("/invoices/:id/charges/:chargeId", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		chargeID, err := uuid.Parse(c.Param("chargeId"))
		if err != nil {
			return apperr.NotFound("The charge is not on this invoice")
		}
		reason := strings.TrimSpace(c.QueryParam("audit_reason"))
		if reason == "" {
			return apperr.BadRequest("audit_reason is required")
		}
		if utf8.RuneCountInString(reason) > 1000 {
			return fieldError("audit_reason", "max", "is too long")
		}
		var m *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			m, err = r.DeleteCharge(c.Request().Context(), tx.X, id, chargeID, reason)
			return err
		})
		if err != nil {
			return mapInvoiceMutationErr(err, "Only a manual line on a blocked or ready-for-review invoice can be removed")
		}
		emitChanged(c.Request().Context(), d, "invoices", m.ID)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusOK, m)
	})
	e.POST("/invoices/:id/charges/:chargeId/reset", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		chargeID, err := uuid.Parse(c.Param("chargeId"))
		if err != nil {
			return apperr.NotFound("The charge is not on this invoice")
		}
		var m *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			m, err = r.ResetCharge(c.Request().Context(), tx.X, id, chargeID)
			return err
		})
		if err != nil {
			return mapInvoiceMutationErr(err, "Only an overridden computed line on a blocked or ready-for-review invoice can be reset")
		}
		emitChanged(c.Request().Context(), d, "invoices", m.ID)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusOK, m)
	})
}
