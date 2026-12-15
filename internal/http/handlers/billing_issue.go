package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"gyver/internal/apperr"
	"gyver/internal/db"
	"gyver/internal/invoicepdf"
	"gyver/internal/repository"
	"gyver/internal/storage"

	"github.com/labstack/echo/v5"
)

// RegisterInvoiceIssue mounts the rendering and issuing endpoints:
// preview, PDF, issue (POST /invoices/{id}/send) and the paid flag.
func RegisterInvoiceIssue(e *echo.Echo, d *db.DB, store storage.Storage, renderer invoicepdf.PDFRenderer) {
	r := repository.Invoices{}

	e.GET("/invoices/:id/preview", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		ctx := c.Request().Context()
		data, err := r.RenderData(ctx, d.X, id)
		if err != nil {
			return mapErr(err)
		}
		tmpl, err := r.TemplateForInvoice(ctx, d.X, id)
		if err != nil {
			return mapErr(err)
		}
		data.ApplyTemplate(tmpl)
		return c.HTML(http.StatusOK, repository.RenderInvoiceHTML(*data))
	})

	e.GET("/invoices/:id/pdf", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		pdf, filename, err := r.PDF(c.Request().Context(), d.X, id, store, renderer)
		if err != nil {
			return mapErr(err)
		}
		filename = strings.ReplaceAll(filename, `"`, "")
		filename = strings.ReplaceAll(filename, "\r", " ")
		filename = strings.ReplaceAll(filename, "\n", " ")
		c.Response().Header().Set("Content-Disposition",
			fmt.Sprintf(`attachment; filename="%s"`, filename))
		return c.Blob(http.StatusOK, "application/pdf", pdf)
	})

	// Issue only: no email and no delivery job in this round. The number is
	// assigned, issued_at/due_date are set, the PDF is rendered once and
	// stored, and the invoice becomes issued; delivery.status stays not_sent
	// and no invoice_sent notification is emitted.
	e.POST("/invoices/:id/send", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		var inv *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			inv, err = r.Issue(c.Request().Context(), tx.X, id, store, renderer)
			return err
		})
		if errors.Is(err, repository.ErrWrongState) {
			return apperr.Conflict("wrong_state", "Only a ready-for-review invoice can be issued")
		}
		if err != nil {
			return mapErr(err)
		}
		emitChanged(c.Request().Context(), d, "invoices", id)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusAccepted, inv)
	})

	e.POST("/invoices/:id/mark-paid", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		in, err := bindInput[markPaidInput](c)
		if err != nil {
			return err
		}
		paidAt, err := time.Parse("2006-01-02", in.PaidAt)
		if err != nil {
			return fieldError("paid_at", "datetime", "must be a date formatted YYYY-MM-DD")
		}
		var inv *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			inv, err = r.MarkPaid(c.Request().Context(), tx.X, id, paidAt)
			return err
		})
		if errors.Is(err, repository.ErrWrongState) {
			return apperr.Conflict("wrong_state", "Only an issued invoice can be marked paid")
		}
		if err != nil {
			return mapErr(err)
		}
		emitChanged(c.Request().Context(), d, "invoices", id)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusOK, inv)
	})

	e.POST("/invoices/:id/mark-unpaid", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		var inv *repository.Invoice
		err = d.WithTx(c.Request().Context(), func(tx *db.Tx) error {
			var err error
			inv, err = r.MarkUnpaid(c.Request().Context(), tx.X, id)
			return err
		})
		if errors.Is(err, repository.ErrWrongState) {
			return apperr.Conflict("wrong_state", "Only a paid invoice can be marked unpaid")
		}
		if err != nil {
			return mapErr(err)
		}
		emitChanged(c.Request().Context(), d, "invoices", id)
		emitChanged(c.Request().Context(), d, "dashboard")
		return c.JSON(http.StatusOK, inv)
	})
}

type markPaidInput struct {
	PaidAt string `json:"paid_at" validate:"required,datetime=2006-01-02"`
}

func (in *markPaidInput) Normalize() {
	in.PaidAt = strings.TrimSpace(in.PaidAt)
}
