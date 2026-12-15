package handlers

import (
	"net/http"
	"time"

	"gyver/internal/db"
	"gyver/internal/repository"

	"github.com/labstack/echo/v5"
)

// registerReports mounts the read-only report endpoints:
// /reports/subscriptions-due and /reports/chase-list.
func registerReports(e *echo.Echo, d *db.DB) {
	reports := repository.Reports{}

	e.GET("/reports/subscriptions-due", func(c *echo.Context) error {
		page, err := parsePage(c)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		period := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		if s := c.QueryParam("period_start"); s != "" {
			parsed, err := time.Parse("2006-01-02", s)
			if err != nil {
				return fieldError("period_start", "datetime", "must be a date formatted YYYY-MM-DD")
			}
			period = parsed
		}
		out, err := reports.SubscriptionsDue(c.Request().Context(), d.X, period, page)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})

	e.GET("/reports/chase-list", func(c *echo.Context) error {
		page, err := parsePage(c)
		if err != nil {
			return err
		}
		out, err := reports.ChaseList(c.Request().Context(), d.X, page)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})
}
