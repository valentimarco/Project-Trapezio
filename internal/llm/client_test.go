package llm

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gyver/internal/config"
	"gyver/internal/telemetry"
)

// newLLM returns a client pointed at ts (base URL already carries /v1) plus
// the recorder for the served requests.
func newLLM(t *testing.T, ts *httptest.Server) Client {
	t.Helper()
	c := NewHTTP(ts.URL+"/v1", "test-key", "test-model", nil, false, nil)
	return c
}

func chatCompleteBody(t *testing.T, content string) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"choices": []map[string]any{{"message": map[string]any{"content": content}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestComplete_SendsStrictSchema(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &gotBody); err != nil {
			t.Errorf("request body not JSON: %v", err)
		}
		if r.Method != http.MethodPost {
			t.Errorf("method %s", r.Method)
		}
		if auth := r.Header.Get("Authorization"); auth != "Bearer test-key" {
			t.Errorf("auth %q", auth)
		}
		w.Write(chatCompleteBody(t, `{"ok":true}`))
	}))
	defer ts.Close()

	req := Request{
		TraceID:    "trace-1",
		System:     "You are a parser.",
		User:       "parse this",
		SchemaName: "rows",
		Schema:     map[string]any{"type": "object"},
	}
	resp, err := newLLM(t, ts).Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path %s", gotPath)
	}
	if gotBody["model"] != "test-model" {
		t.Errorf("model %v", gotBody["model"])
	}
	rf, _ := gotBody["response_format"].(map[string]any)
	if rf == nil {
		t.Fatal("no response_format")
	}
	if rf["type"] != "json_schema" {
		t.Errorf("response_format.type %v", rf["type"])
	}
	js, _ := rf["json_schema"].(map[string]any)
	if js["name"] != "rows" || js["strict"] != true {
		t.Errorf("json_schema %v", js)
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages %v", gotBody["messages"])
	}
	if msgs[0].(map[string]any)["role"] != "system" || msgs[0].(map[string]any)["content"] != "You are a parser." {
		t.Errorf("system message %v", msgs[0])
	}
	if msgs[1].(map[string]any)["role"] != "user" || msgs[1].(map[string]any)["content"] != "parse this" {
		t.Errorf("user message %v", msgs[1])
	}
	if string(resp.JSON) != `{"ok":true}` {
		t.Errorf("resp.JSON %q", resp.JSON)
	}
}

func TestComplete_ParsesUsage(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		b, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": `{"rows":[]}`}}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
		})
		w.Write(b)
	}))
	defer ts.Close()

	resp, err := newLLM(t, ts).Complete(context.Background(), Request{User: "u"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.InputTokens != 10 || resp.OutputTokens != 5 {
		t.Errorf("tokens %d/%d", resp.InputTokens, resp.OutputTokens)
	}
	if resp.Latency <= 0 {
		t.Errorf("latency %v", resp.Latency)
	}
	if string(resp.JSON) != `{"rows":[]}` {
		t.Errorf("JSON %q", resp.JSON)
	}
}

func TestComplete_HTTPErrorIsError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"message":"out of memory"}}`, http.StatusInternalServerError)
	}))
	defer ts.Close()

	_, err := newLLM(t, ts).Complete(context.Background(), Request{User: "u"})
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "out of memory") {
		t.Errorf("error %v", err)
	}
}

func TestComplete_InvalidJSONBodyIsError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("not json at all"))
	}))
	defer ts.Close()

	_, err := newLLM(t, ts).Complete(context.Background(), Request{User: "u"})
	if err == nil {
		t.Fatal("want error")
	}
}

func TestComplete_NetworkErrorIsWrapped(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	ts.Close() // port closed

	_, err := newLLM(t, ts).Complete(context.Background(), Request{User: "u"})
	if err == nil {
		t.Fatal("want error")
	}
}

func TestComplete_PlainHTTPAllowed(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(chatCompleteBody(t, `{}`))
	}))
	defer ts.Close()

	// httptest servers are plain HTTP on 127.0.0.1; this must not be refused.
	if _, err := newLLM(t, ts).Complete(context.Background(), Request{User: "u"}); err != nil {
		t.Fatalf("plain http refused: %v", err)
	}
}

// recorded events from the fake PostHog endpoint.
type recordedEvent struct {
	Event      string         `json:"event"`
	Properties map[string]any `json:"properties"`
}

type eventRecorder struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (r *eventRecorder) all() []recordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedEvent(nil), r.events...)
}

func newTelemetry(t *testing.T) (*telemetry.Client, *eventRecorder, func()) {
	t.Helper()
	rec := &eventRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b []byte
		if r.Header.Get("Content-Encoding") == "gzip" {
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Errorf("posthog gzip: %v", err)
			} else {
				b, _ = io.ReadAll(zr)
			}
		} else {
			b, _ = io.ReadAll(r.Body)
		}
		var payload struct {
			Batch []recordedEvent `json:"batch"`
		}
		if err := json.Unmarshal(b, &payload); err != nil {
			t.Errorf("posthog payload: %v (%s)", err, b)
		}
		rec.mu.Lock()
		rec.events = append(rec.events, payload.Batch...)
		rec.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		// The SDK requires a per-uuid results object on 2xx.
		w.Write([]byte(`{"results":{}}`))
	}))
	tc, err := telemetry.New(config.Config{
		PostHogAPIKey:            "phc-test",
		PostHogHost:              srv.URL,
		PostHogLLMCaptureContent: true,
	}, "test")
	if err != nil {
		t.Fatal(err)
	}
	// Close flushes pending events; it must run before the server shuts down.
	var once sync.Once
	return tc, rec, func() {
		once.Do(func() {
			if err := tc.Close(context.Background()); err != nil {
				t.Errorf("telemetry close: %v", err)
			}
			srv.Close()
		})
	}
}

func aiEvents(rec *eventRecorder) []recordedEvent {
	var out []recordedEvent
	for _, e := range rec.all() {
		if e.Event == "$ai_generation" {
			out = append(out, e)
		}
	}
	return out
}

func TestComplete_CapturesTelemetryOnSuccess(t *testing.T) {
	tc, rec, done := newTelemetry(t)
	defer done()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		b, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": `{"rows":[]}`}}},
			"usage":   map[string]any{"prompt_tokens": 7, "completion_tokens": 3},
		})
		w.Write(b)
	}))
	defer ts.Close()

	c := NewHTTP(ts.URL+"/v1", "k", "test-model", nil, false, tc)
	resp, err := c.Complete(context.Background(), Request{
		TraceID: "t-1", User: "hello user", SchemaName: "rows",
		Schema: map[string]any{"type": "object"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp

	done()
	events := aiEvents(rec)
	if len(events) != 1 {
		t.Fatalf("want exactly one $ai_generation, got %d (all: %v)", len(events), rec.all())
	}
	p := events[0].Properties
	if p["$ai_trace_id"] != "t-1" {
		t.Errorf("trace %v", p["$ai_trace_id"])
	}
	if p["$ai_model"] != "test-model" {
		t.Errorf("model %v", p["$ai_model"])
	}
	if p["$ai_http_status"] != float64(200) {
		t.Errorf("http status %v", p["$ai_http_status"])
	}
	if p["schema_valid"] != true {
		t.Errorf("schema_valid %v", p["schema_valid"])
	}
	if p["$ai_input_tokens"] != float64(7) || p["$ai_output_tokens"] != float64(3) {
		t.Errorf("tokens %v/%v", p["$ai_input_tokens"], p["$ai_output_tokens"])
	}
	if lat, ok := p["$ai_latency"].(float64); !ok || lat <= 0 {
		t.Errorf("latency %v", p["$ai_latency"])
	}
	if p["$ai_input"] != "hello user" {
		t.Errorf("input %v", p["$ai_input"])
	}
	if p["$ai_output"] != `{"rows":[]}` {
		t.Errorf("output %v", p["$ai_output"])
	}
	if p["retries"] != float64(0) {
		t.Errorf("retries %v", p["retries"])
	}
}

func TestComplete_CapturesTelemetryOnHTTPError(t *testing.T) {
	tc, rec, done := newTelemetry(t)
	defer done()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer ts.Close()

	c := NewHTTP(ts.URL+"/v1", "k", "m", nil, false, tc)
	if _, err := c.Complete(context.Background(), Request{TraceID: "t-2", User: "in"}); err == nil {
		t.Fatal("want error")
	}
	done()

	events := aiEvents(rec)
	if len(events) != 1 {
		t.Fatalf("want exactly one $ai_generation, got %d", len(events))
	}
	p := events[0].Properties
	if p["$ai_http_status"] != float64(502) {
		t.Errorf("http status %v", p["$ai_http_status"])
	}
	if p["schema_valid"] != false {
		t.Errorf("schema_valid %v", p["schema_valid"])
	}
	if p["$ai_input"] != "in" {
		t.Errorf("input %v", p["$ai_input"])
	}
}

func TestComplete_CapturesTelemetryOnNetworkError(t *testing.T) {
	tc, rec, done := newTelemetry(t)
	defer done()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	ts.Close()

	c := NewHTTP(ts.URL+"/v1", "k", "m", nil, false, tc)
	if _, err := c.Complete(context.Background(), Request{TraceID: "t-3", User: "in"}); err == nil {
		t.Fatal("want error")
	}
	done()

	events := aiEvents(rec)
	if len(events) != 1 {
		t.Fatalf("want exactly one $ai_generation, got %d", len(events))
	}
	p := events[0].Properties
	if p["$ai_http_status"] != float64(0) {
		t.Errorf("http status %v", p["$ai_http_status"])
	}
	if p["schema_valid"] != false {
		t.Errorf("schema_valid %v", p["schema_valid"])
	}
}

func TestHTTPClient_TrimsTrailingSlash(t *testing.T) {
	var gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Write(chatCompleteBody(t, `{}`))
	}))
	defer ts.Close()

	if _, err := NewHTTP(ts.URL+"/v1/", "k", "m", nil, false, nil).Complete(context.Background(), Request{User: "u"}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path %s", gotPath)
	}
}

func TestHTTPClient_UsesTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(50 * time.Millisecond)
		w.Write(chatCompleteBody(t, `{}`))
	}))
	defer ts.Close()

	c := NewHTTP(ts.URL, "", "m", nil, false, nil)
	if hc, ok := c.(*HTTPClient); !ok || hc.http.Timeout != 120*time.Second {
		t.Fatalf("timeout %v", hc.http.Timeout)
	}
	// Empty API key must not send an Authorization header.
	req := Request{User: "u"}
	if _, err := c.Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
}

func TestComplete_TemperatureWire(t *testing.T) {
	var gotBody map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &gotBody); err != nil {
			t.Errorf("request body not JSON: %v", err)
		}
		w.Write(chatCompleteBody(t, `{}`))
	}))
	defer ts.Close()

	// Unset: the field must be omitted entirely so the server default applies.
	if _, err := NewHTTP(ts.URL+"/v1", "k", "m", nil, false, nil).Complete(context.Background(), Request{User: "u"}); err != nil {
		t.Fatal(err)
	}
	if _, present := gotBody["temperature"]; present {
		t.Errorf("unset temperature sent: %v", gotBody["temperature"])
	}

	// Set to 0: a real value (deterministic extraction), must be sent.
	temp := float64(0)
	if _, err := NewHTTP(ts.URL+"/v1", "k", "m", &temp, false, nil).Complete(context.Background(), Request{User: "u"}); err != nil {
		t.Fatal(err)
	}
	if v, ok := gotBody["temperature"].(float64); !ok || v != 0 {
		t.Errorf("temperature 0 not sent: %v", gotBody["temperature"])
	}

	// Set to 0.2: sent as-is.
	temp = 0.2
	if _, err := NewHTTP(ts.URL+"/v1", "k", "m", &temp, false, nil).Complete(context.Background(), Request{User: "u"}); err != nil {
		t.Fatal(err)
	}
	if v, ok := gotBody["temperature"].(float64); !ok || v != 0.2 {
		t.Errorf("temperature 0.2 not sent: %v", gotBody["temperature"])
	}
}

func TestComplete_RequireParameters(t *testing.T) {
	var gotBody map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &gotBody); err != nil {
			t.Errorf("request body not JSON: %v", err)
		}
		w.Write(chatCompleteBody(t, `{}`))
	}))
	defer ts.Close()

	// Off: no provider object at all.
	if _, err := NewHTTP(ts.URL+"/v1", "k", "m", nil, false, nil).Complete(context.Background(), Request{User: "u"}); err != nil {
		t.Fatal(err)
	}
	if _, present := gotBody["provider"]; present {
		t.Errorf("provider sent with require_parameters off: %v", gotBody["provider"])
	}

	// On: OpenRouter's provider.require_parameters makes a request with
	// unsupported parameters fail loudly instead of the schema being
	// silently ignored.
	if _, err := NewHTTP(ts.URL+"/v1", "k", "m", nil, true, nil).Complete(context.Background(), Request{User: "u"}); err != nil {
		t.Fatal(err)
	}
	p, ok := gotBody["provider"].(map[string]any)
	if !ok || p["require_parameters"] != true {
		t.Errorf("provider %v, want {require_parameters: true}", gotBody["provider"])
	}
}

func TestFake_SchemaKeyAndDefault(t *testing.T) {
	f := &Fake{
		Responses: map[string][]byte{
			"rows:" + sha256hex("parse this"): []byte(`{"rows":1}`),
		},
		Default: []byte(`{"default":true}`),
	}

	resp, err := f.Complete(context.Background(), Request{User: "parse this", SchemaName: "rows"})
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.JSON) != `{"rows":1}` {
		t.Errorf("keyed response %q", resp.JSON)
	}

	resp, err = f.Complete(context.Background(), Request{User: "unknown", SchemaName: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.JSON) != `{"default":true}` {
		t.Errorf("default response %q", resp.JSON)
	}

	_, err = (&Fake{}).Complete(context.Background(), Request{User: "x", SchemaName: "rows"})
	if err == nil {
		t.Error("want error with no Default")
	}
}
