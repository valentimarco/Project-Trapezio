// Package telemetry wraps the PostHog client: allow-listed product events,
// LLM generation events, HTTP/slog/River error capture.
//
// Convention: error messages must put row values (cell contents, names,
// amounts) inside quotes, e.g. fmt.Errorf("invalid RAL %q", v), so the
// exception scrubber can remove them before anything leaves the process.
package telemetry

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/posthog/posthog-go/v2"

	"gyver/internal/config"
)

// Client is a PostHog client for one process. It is safe to use when no API
// key is configured (everything becomes a no-op).
type Client struct {
	ph             posthog.Client
	service        string
	captureContent bool
}

// New builds the client. With an empty API key the client is disabled.
func New(cfg config.Config, service string) (*Client, error) {
	pc := posthog.Config{
		Endpoint: cfg.PostHogHost,
		Disabled: cfg.PostHogAPIKey == "",
		DefaultEventProperties: posthog.NewProperties().
			Set("service", service).
			Set("version", cfg.Version).
			Set("env", cfg.Env),
		BeforeSend: beforeSend,
	}
	key := cfg.PostHogAPIKey
	if key == "" {
		// An empty key already yields a noop client, but the SDK logs an error
		// for it; a placeholder with Disabled keeps the no-key setup quiet.
		key = "disabled"
	}
	ph, err := posthog.NewWithConfig(key, pc)
	if err != nil {
		return nil, err
	}
	return &Client{ph: ph, service: service, captureContent: cfg.PostHogLLMCaptureContent}, nil
}

// Close flushes and closes the client, bounded by ctx.
func (c *Client) Close(ctx context.Context) error {
	done := make(chan error, 1)
	go func() { done <- c.ph.Close() }()
	select {
	case err := <-done:
		if err == posthog.ErrSDKDisabled {
			return nil
		}
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) distinctID(ctx context.Context) string {
	if rc, ok := posthog.RequestContextFromContext(ctx); ok && rc.DistinctId != "" {
		return rc.DistinctId
	}
	return "service-" + c.service
}

// Capture enqueues a product event. Properties not on the allow-list are
// dropped before sending. Errors are logged, never returned. props is an
// open map by design — each event carries its own properties — and is
// request/job-scoped: it is copied into the PostHog message on this call.
func (c *Client) Capture(ctx context.Context, event string, props map[string]any) {
	p := posthog.NewProperties()
	for k, v := range props {
		p.Set(k, v)
	}
	err := posthog.EnqueueWithContext(ctx, c.ph, posthog.Capture{
		DistinctId: c.distinctID(ctx),
		Event:      event,
		Properties: p,
	})
	if err != nil && err != posthog.ErrSDKDisabled {
		slog.Debug("telemetry capture failed", "event", event, "err", err)
	}
}

// AIGeneration describes one LLM call ($ai_generation).
type AIGeneration struct {
	TraceID, Model, Provider  string
	InputTokens, OutputTokens int
	Latency                   time.Duration
	HTTPStatus, Retries       int
	SchemaValid               bool
	Input, Output             any
}

// buildAIMessage builds the $ai_generation event. Input/Output are only
// included when captureContent is true.
func buildAIMessage(distinctID string, g AIGeneration, captureContent bool) posthog.Capture {
	p := posthog.NewProperties().
		Set("$ai_trace_id", g.TraceID).
		Set("$ai_model", g.Model).
		Set("$ai_provider", g.Provider).
		Set("$ai_input_tokens", g.InputTokens).
		Set("$ai_output_tokens", g.OutputTokens).
		Set("$ai_latency", g.Latency.Seconds()).
		Set("$ai_http_status", g.HTTPStatus).
		Set("$ai_is_error", g.HTTPStatus >= 400 || g.HTTPStatus == 0).
		Set("retries", g.Retries).
		Set("schema_valid", g.SchemaValid)
	if captureContent {
		p.Set("$ai_input", g.Input).Set("$ai_output", g.Output)
	}
	return posthog.Capture{DistinctId: distinctID, Event: "$ai_generation", Properties: p}
}

// CaptureAI sends an $ai_generation event through the AI lane.
func (c *Client) CaptureAI(ctx context.Context, g AIGeneration) {
	msg := buildAIMessage(c.distinctID(ctx), g, c.captureContent)
	err := posthog.EnqueueAIWithContext(ctx, c.ph, msg)
	if err != nil && err != posthog.ErrSDKDisabled {
		slog.Debug("telemetry ai capture failed", "err", err)
	}
}

// EchoMiddleware attaches PostHog request context and captures panics.
func (c *Client) EchoMiddleware() echo.MiddlewareFunc {
	return echo.WrapMiddleware(func(next http.Handler) http.Handler {
		return posthog.NewRequestContextMiddleware(next, posthog.WithCapturePanics(c.ph))
	})
}

// SlogHandler wraps next so error-level records become PostHog exceptions.
func (c *Client) SlogHandler(next slog.Handler) slog.Handler {
	return posthog.NewSlogCaptureHandler(next, c.ph,
		posthog.WithMinCaptureLevel(slog.LevelWarn),
		posthog.WithDistinctIDFn(func(ctx context.Context, _ slog.Record) string {
			return c.distinctID(ctx)
		}))
}

// WithImport attaches the uploading user's ids so captures made while
// processing an import (e.g. in workers) land on that person/session.
func WithImport(ctx context.Context, distinctID, sessionID string) context.Context {
	return posthog.WithRequestContext(ctx, posthog.RequestContext{DistinctId: distinctID, SessionId: sessionID})
}
