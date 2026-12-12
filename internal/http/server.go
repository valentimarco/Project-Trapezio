// Package http wires the Echo server, middleware and error rendering.
package http

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"gyver/internal/apperr"
	"gyver/internal/config"
	"gyver/internal/db"
	"gyver/internal/events"
	"gyver/internal/http/handlers"
	"gyver/internal/telemetry"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

// Deps holds everything handlers need. Later tasks add fields.
type Deps struct {
	Config config.Config
	Health func(ctx context.Context) error
	// Telemetry is optional; nil disables request telemetry.
	Telemetry *telemetry.Client
	// Hub and DB are optional; event routes are registered only when both are set.
	Hub *events.Hub
	DB  *db.DB
}

type errorBody struct {
	Error errorPayload `json:"error"`
}

type errorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// NewServer builds the Echo instance with middleware, error handler and routes.
func NewServer(d Deps) *echo.Echo {
	e := echo.New()
	e.HTTPErrorHandler = errorHandler

	if d.Telemetry != nil {
		e.Use(d.Telemetry.EchoMiddleware()) // outermost: captures panics, then re-panics
	}
	e.Use(middleware.Recover())
	e.Use(middleware.RequestID())
	if len(d.Config.CORSOrigins) > 0 { // CORS middleware panics on an empty origin list
		e.Use(middleware.CORSWithConfig(middleware.CORSConfig{
			AllowOrigins: d.Config.CORSOrigins,
			// Browsers must be able to read the tus upload headers and the
			// import id on cross-origin responses.
			ExposeHeaders: []string{"Location", "Upload-Offset", "Upload-Length",
				"Tus-Resumable", "Tus-Version", "Tus-Extension", "Tus-Max-Size",
				"Gyver-Import-Id"},
		}))
	}
	e.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		LogMethod: true, LogURIPath: true, LogStatus: true, LogLatency: true, LogRequestID: true,
		HandleError: true,
		LogValuesFunc: func(c *echo.Context, v middleware.RequestLoggerValues) error {
			slog.Info("request",
				"method", v.Method, "path", v.URIPath, "status", v.Status,
				"latency", v.Latency, "request_id", v.RequestID)
			return nil
		},
	}))

	e.GET("/healthz", func(c *echo.Context) error {
		if d.Health != nil {
			if err := d.Health(c.Request().Context()); err != nil {
				slog.Error("health check failed", "err", err)
				return &apperr.Error{Status: http.StatusServiceUnavailable, Code: "unhealthy", Message: "database unavailable"}
			}
		}
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})
	if d.Hub != nil && d.DB != nil {
		events.Register(e, d.Hub, d.DB)
	}
	if d.DB != nil {
		handlers.Register(e, d.DB)
	}
	return e
}

func errorHandler(c *echo.Context, err error) {
	if resp, uerr := echo.UnwrapResponse(c.Response()); uerr == nil && resp.Committed {
		return
	}
	status, body := http.StatusInternalServerError, errorBody{Error: errorPayload{Code: "internal", Message: "internal error"}}

	var ae *apperr.Error
	var sc echo.HTTPStatusCoder
	switch {
	case errors.As(err, &ae):
		status = ae.Status
		body.Error = errorPayload{Code: ae.Code, Message: ae.Message, Details: ae.Details}
	case errors.As(err, &sc) && sc.StatusCode() > 0 && sc.StatusCode() < 500:
		// Framework errors (route not found, method not allowed, ...).
		status = sc.StatusCode()
		body.Error = errorPayload{
			Code:    strings.ReplaceAll(strings.ToLower(http.StatusText(status)), " ", "_"),
			Message: http.StatusText(status),
		}
	default:
		slog.Error("unhandled error", "err", err)
	}
	if jerr := c.JSON(status, body); jerr != nil {
		slog.Error("render error response", "err", jerr)
	}
}
