package handlers

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/labstack/echo/v5"
	"github.com/riverqueue/river"

	"gyver/internal/apperr"
	"gyver/internal/billing"
	"gyver/internal/db"
	"gyver/internal/repository"
)

// RegisterBillingRuns mounts /billing-runs. The POST enqueues a River job on
// the given client (the server falls back to an insert-only client when only
// the DB is wired, as in tests).
func RegisterBillingRuns(e *echo.Echo, d *db.DB, rc *river.Client[*sql.Tx]) {
	r := repository.BillingRuns{}

	e.GET("/billing-runs", func(c *echo.Context) error {
		page, err := parsePage(c)
		if err != nil {
			return err
		}
		out, err := r.List(c.Request().Context(), d.X, page)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})

	e.POST("/billing-runs", func(c *echo.Context) error {
		ctx := c.Request().Context()
		run, err := billing.StartRun(ctx, d, rc, "manual", nil)
		if err != nil {
			var running *repository.BillingRunRunningError
			if errors.As(err, &running) {
				return &apperr.Error{
					Status:  http.StatusConflict,
					Code:    "billing_run_running",
					Message: "A billing run is already queued or running",
					Details: map[string]string{"billing_run_id": running.ID.String()},
				}
			}
			return mapErr(err)
		}
		return c.JSON(http.StatusAccepted, run)
	})

	e.GET("/billing-runs/:id", func(c *echo.Context) error {
		id, err := parseID(c)
		if err != nil {
			return err
		}
		run, err := r.Get(c.Request().Context(), d.X, id)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, run)
	})
}
