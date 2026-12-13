// Package llm calls an OpenAI-compatible chat completions endpoint for
// structured extraction. It uses its own net/http client (not openai-go)
// because the dev LLM runs on a plain-HTTP compose hostname, and it always
// requests a strict JSON schema so callers can parse the reply directly.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"gyver/internal/telemetry"
)

// timeout bounds one chat completions call.
const timeout = 120 * time.Second

// Request describes one structured completion.
type Request struct {
	TraceID    string
	System     string
	User       string
	SchemaName string
	// Schema is a JSON Schema document; map[string]any is its natural shape
	// (dynamic properties, $defs, enums) and is built once per process by
	// plan.LLMSchema.
	Schema map[string]any
}

// Response carries the parsed reply of one completion.
type Response struct {
	JSON         []byte
	InputTokens  int
	OutputTokens int
	Latency      time.Duration
}

// Client is the LLM backend. Fake satisfies it for tests.
type Client interface {
	Complete(ctx context.Context, req Request) (Response, error)
}

// HTTPClient posts to {baseURL}/chat/completions on an OpenAI-compatible
// server. Plain HTTP is allowed to any host so compose-hosted models work.
type HTTPClient struct {
	baseURL           string
	apiKey            string
	model             string
	temperature       *float64
	requireParameters bool
	telem             *telemetry.Client
	http              *http.Client
}

// NewHTTP builds the client. baseURL may carry a path (e.g. .../v1); a nil
// telemetry client disables capture. A nil temperature leaves the field out
// of the request so the server default applies; a pointer (including one to
// 0) is sent as the sampling temperature. requireParameters is OpenRouter's
// provider.require_parameters flag (harmless elsewhere; unknown fields are
// ignored).
func NewHTTP(baseURL, apiKey, model string, temperature *float64, requireParameters bool, t *telemetry.Client) Client {
	return &HTTPClient{
		baseURL:           strings.TrimRight(baseURL, "/"),
		apiKey:            apiKey,
		model:             model,
		temperature:       temperature,
		requireParameters: requireParameters,
		telem:             t,
		http:              &http.Client{Timeout: timeout},
	}
}

// chatRequest is the wire format of the completion request.
type chatRequest struct {
	Model string `json:"model"`
	// Temperature is nil (omitted from the JSON) unless configured, so the
	// server default applies; a pointer, including one to 0, is sent.
	Temperature *float64 `json:"temperature,omitempty"`
	// Provider carries OpenRouter routing preferences; nil is omitted.
	Provider       *providerPrefs `json:"provider,omitempty"`
	Messages       []chatMessage  `json:"messages"`
	ResponseFormat responseFormat `json:"response_format"`
}

// providerPrefs is the OpenRouter provider-routing object.
type providerPrefs struct {
	RequireParameters bool `json:"require_parameters"`
}

// providerFor returns the provider prefs when requireParameters is on; nil
// (omitted from the JSON) otherwise.
func providerFor(requireParameters bool) *providerPrefs {
	if !requireParameters {
		return nil
	}
	return &providerPrefs{RequireParameters: true}
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormat struct {
	Type       string     `json:"type"`
	JSONSchema jsonSchema `json:"json_schema"`
}

type jsonSchema struct {
	Name   string         `json:"name"`
	Schema map[string]any `json:"schema"`
	Strict bool           `json:"strict"`
}

// chatResponse is the subset of the OpenAI reply we consume.
type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// Complete runs one chat completions call and reports it to telemetry
// exactly once, success or failure. No retries happen here: the caller
// decides whether to try again.
func (c *HTTPClient) Complete(ctx context.Context, req Request) (Response, error) {
	start := time.Now()

	payload := chatRequest{
		Model:       c.model,
		Temperature: c.temperature,
		Provider:    providerFor(c.requireParameters),
		Messages: []chatMessage{
			{Role: "system", Content: req.System},
			{Role: "user", Content: req.User},
		},
		ResponseFormat: responseFormat{
			Type: "json_schema",
			JSONSchema: jsonSchema{
				Name:   req.SchemaName,
				Schema: req.Schema,
				Strict: true,
			},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return Response{}, fmt.Errorf("llm: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Response{}, fmt.Errorf("llm: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	httpResp, err := c.http.Do(httpReq)
	if err != nil {
		c.capture(ctx, req, telemetry.AIGeneration{
			TraceID: req.TraceID, Model: c.model, Latency: time.Since(start),
		})
		return Response{}, fmt.Errorf("llm: chat completions: %w", err)
	}
	defer httpResp.Body.Close()

	respBody, err := io.ReadAll(httpResp.Body)
	if err != nil {
		c.capture(ctx, req, telemetry.AIGeneration{
			TraceID: req.TraceID, Model: c.model, Latency: time.Since(start),
			HTTPStatus: httpResp.StatusCode,
		})
		return Response{}, fmt.Errorf("llm: read response: %w", err)
	}

	if httpResp.StatusCode < 200 || httpResp.StatusCode > 299 {
		c.capture(ctx, req, telemetry.AIGeneration{
			TraceID: req.TraceID, Model: c.model, Latency: time.Since(start),
			HTTPStatus: httpResp.StatusCode,
			Input:      req.User,
			Output:     string(respBody),
		})
		return Response{}, fmt.Errorf("llm: chat completions returned %d: %s",
			httpResp.StatusCode, truncate(string(respBody), 512))
	}

	var chat chatResponse
	if err := json.Unmarshal(respBody, &chat); err != nil {
		c.capture(ctx, req, telemetry.AIGeneration{
			TraceID: req.TraceID, Model: c.model, Latency: time.Since(start),
			HTTPStatus: httpResp.StatusCode,
			Input:      req.User,
			Output:     string(respBody),
		})
		return Response{}, fmt.Errorf("llm: parse chat completions body: %w", err)
	}
	if len(chat.Choices) == 0 {
		c.capture(ctx, req, telemetry.AIGeneration{
			TraceID: req.TraceID, Model: c.model, Latency: time.Since(start),
			HTTPStatus: httpResp.StatusCode,
			Input:      req.User,
			Output:     string(respBody),
		})
		return Response{}, fmt.Errorf("llm: chat completions returned no choices: %s",
			truncate(string(respBody), 512))
	}

	resp := Response{
		JSON:         []byte(chat.Choices[0].Message.Content),
		InputTokens:  chat.Usage.PromptTokens,
		OutputTokens: chat.Usage.CompletionTokens,
		Latency:      time.Since(start),
	}
	c.capture(ctx, req, telemetry.AIGeneration{
		TraceID: req.TraceID, Model: c.model,
		InputTokens:  resp.InputTokens,
		OutputTokens: resp.OutputTokens,
		Latency:      resp.Latency,
		HTTPStatus:   httpResp.StatusCode,
		SchemaValid:  true,
		Input:        req.User,
		Output:       string(resp.JSON),
	})
	return resp, nil
}

// capture sends one $ai_generation event. The telemetry layer gates whether
// Input/Output content actually leaves the process
// (POSTHOG_LLM_CAPTURE_CONTENT), so it is always provided here.
func (c *HTTPClient) capture(ctx context.Context, req Request, g telemetry.AIGeneration) {
	if c.telem == nil {
		return
	}
	g.Provider = "openai-compatible"
	c.telem.CaptureAI(ctx, g)
}

// truncate cuts s to at most max runes for error messages.
func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
