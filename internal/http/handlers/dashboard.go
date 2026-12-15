package handlers

import (
	"net/http"

	"gyver/internal/db"
	"gyver/internal/repository"

	"github.com/labstack/echo/v5"
)

func registerDashboard(e *echo.Echo, d *db.DB) {
	repo := repository.DashboardRepo{}
	e.GET("/dashboard", func(c *echo.Context) error {
		out, err := repo.Get(c.Request().Context(), d.X)
		if err != nil {
			return mapErr(err)
		}
		return c.JSON(http.StatusOK, out)
	})
}
