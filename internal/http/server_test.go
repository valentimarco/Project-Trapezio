package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gyver/internal/apperr"
	"gyver/internal/config"

	"github.com/labstack/echo/v5"
)

func do(t *testing.T, e *echo.Echo, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestHealthz_OK(t *testing.T) {
	e := NewServer(Deps{Config: config.Config{}, Health: func(context.Context) error { return nil }})
	rec := do(t, e, "/healthz")
	if rec.Code != 200 || rec.Body.String() != `{"status":"ok"}`+"\n" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

func TestHealthz_Unhealthy(t *testing.T) {
	e := NewServer(Deps{Health: func(context.Context) error { return errors.New("db down") }})
	rec := do(t, e, "/healthz")
	if rec.Code != 503 {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Body.String(); got != `{"error":{"code":"unhealthy","message":"database unavailable"}}`+"\n" {
		t.Fatalf("body = %q", got)
	}
}

func TestErrorShape_NotFound(t *testing.T) {
	e := NewServer(Deps{})
	e.GET("/t", func(c *echo.Context) error { return apperr.NotFound("x") })
	rec := do(t, e, "/t")
	if rec.Code != 404 || rec.Body.String() != `{"error":{"code":"not_found","message":"x"}}`+"\n" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

func TestErrorShape_UnknownIs500(t *testing.T) {
	e := NewServer(Deps{})
	e.GET("/t", func(c *echo.Context) error { return errors.New("secret") })
	rec := do(t, e, "/t")
	if rec.Code != 500 || rec.Body.String() != `{"error":{"code":"internal","message":"internal error"}}`+"\n" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

// Browsers need the tus and import headers readable on cross-origin responses.
func TestCORS_ExposesTusAndImportHeaders(t *testing.T) {
	e := NewServer(Deps{Config: config.Config{CORSOrigins: []string{"http://localhost:3000"}}})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	want := []string{"Location", "Upload-Offset", "Upload-Length", "Tus-Resumable", "Tus-Version", "Tus-Extension", "Tus-Max-Size", "Gyver-Import-Id"}
	if got := rec.Header().Get("Access-Control-Expose-Headers"); got != strings.Join(want, ",") {
		t.Fatalf("Access-Control-Expose-Headers = %q", got)
	}
}
