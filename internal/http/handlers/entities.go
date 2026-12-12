// Package handlers holds the REST handlers for the core entities.
package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"gyver/internal/apperr"
	"gyver/internal/db"
	"gyver/internal/http/validate"
	"gyver/internal/repository"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/pocketbase/dbx"
)

// Register mounts /clients, /candidates and /account-managers.
func Register(e *echo.Echo, d *db.DB) {
	c, ca, am := repository.Clients{}, repository.Candidates{}, repository.AccountManagers{}
	mount(e, d, "/clients", resource[repository.Client, repository.ClientInput]{c.List, c.Get, c.Create, c.Update, c.Delete})
	mount(e, d, "/candidates", resource[repository.Candidate, repository.CandidateInput]{ca.List, ca.Get, ca.Create, ca.Update, ca.Delete})
	mount(e, d, "/account-managers", resource[repository.AccountManager, repository.AccountManagerInput]{am.List, am.Get, am.Create, am.Update, am.Delete})
	registerBilling(e, d)
}

type resource[M, In any] struct {
	list   func(context.Context, dbx.Builder, repository.ListFilter, repository.Page) (repository.List[M], error)
	get    func(context.Context, dbx.Builder, uuid.UUID) (*M, error)
	create func(context.Context, dbx.Builder, In) (*M, error)
	update func(context.Context, dbx.Builder, uuid.UUID, In) (*M, error)
	delete func(context.Context, dbx.Builder, uuid.UUID) error
}

// normalizer is implemented by *In.
type normalizer[In any] interface {
	*In
	Normalize()
}

func mount[M, In any, P normalizer[In]](e *echo.Echo, d *db.DB, path string, r resource[M, In]) {
	bind := bindInput[In, P]
	e.GET(path, func(c *echo.Context) error {
		page, err := parsePage(c)
		if err != nil {
			return err
		}
		out, err := r.list(c.Request().Context(), d.X, repository.ListFilter{Q: c.QueryParam("q")}, page)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})
	e.GET(path+"/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		m, err := r.get(c.Request().Context(), d.X, id)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, m)
	})
	e.POST(path, func(c *echo.Context) error {
		in, err := bind(c)
		if err != nil {
			return err
		}
		m, err := r.create(c.Request().Context(), d.X, in)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusCreated, m)
	})
	e.PUT(path+"/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		in, err := bind(c)
		if err != nil {
			return err
		}
		m, err := r.update(c.Request().Context(), d.X, id, in)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, m)
	})
	e.DELETE(path+"/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		if err := r.delete(c.Request().Context(), d.X, id); err != nil {
			return mapErr(err)
		}
		return c.NoContent(http.StatusNoContent)
	})
}

// bindInput strictly decodes, normalizes and validates a request body.
func bindInput[In any, P normalizer[In]](c *echo.Context) (In, error) {
	var in In
	if err := validate.Bind(c, &in); err != nil {
		return in, err
	}
	P(&in).Normalize()
	return in, validate.Struct(&in)
}

func parseID(c *echo.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return uuid.Nil, apperr.NotFound("not found")
	}
	return id, nil
}

func parsePage(c *echo.Context) (repository.Page, error) {
	p := repository.Page{Limit: repository.DefaultLimit}
	if s := c.QueryParam("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return p, apperr.BadRequest("limit must be a positive integer")
		}
		p.Limit = n
	}
	if s := c.QueryParam("offset"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return p, apperr.BadRequest("offset must be a non-negative integer")
		}
		p.Offset = n
	}
	return p.Normalize(), nil
}

// mapErr translates repository/database errors into API errors. It is for reads and
// deletes (and writes without foreign keys): a foreign-key violation (23503)
// means the row is still referenced, so 409 in_use. Writes that carry foreign
// keys must use mapWriteErr, where 23503 means a dangling reference (422).
func mapErr(err error) error {
	var ae *apperr.Error
	switch {
	case errors.As(err, &ae):
		return err
	case errors.Is(err, repository.ErrNotFound):
		return apperr.NotFound("not found")
	}
	switch db.PgCode(err) {
	case "23503", "23001": // foreign key (NO ACTION / RESTRICT): still referenced
		return apperr.Conflict("in_use", "resource is referenced by other records")
	case "23505":
		return apperr.Conflict("duplicate", "a record with the same unique value already exists")
	case "23514":
		return apperr.Validation([]validate.FieldError{{Rule: "check", Message: "violates a data constraint"}})
	}
	return err
}

// mapWriteErr is mapErr for inserts/updates: 23503 is a reference to a row that
// does not exist, reported as 422 invalid_reference naming the field.
func mapWriteErr(err error) error {
	if code := db.PgCode(err); code == "23503" || code == "23001" {
		field := strings.TrimSuffix(strings.TrimPrefix(db.PgConstraint(err), "placements_"), "_fkey")
		field = strings.TrimPrefix(strings.TrimPrefix(field, "subscriptions_"), "invoices_")
		return refError(field)
	}
	return mapErr(err)
}
