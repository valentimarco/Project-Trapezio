// Command smokellm replays the pipeline's real sheet-plan prompt against a
// live LLM (manual smoke test; the e2e uses the Fake client instead). It
// samples every sheet exactly like the profile job does, sends the prompt
// with the strict JSON schema, and prints the reply, its validation
// warnings and the final Sheet plan per sheet.
//
// Usage: smokellm [-file x.xlsx] [-sheet name] [-base http://host/v1]
// Environment: LLM_BASE_URL, LLM_API_KEY, LLM_MODEL, LLM_TEMPERATURE as in
// production; a nil temperature is omitted from the request.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"gyver/internal/pipeline"
	"gyver/internal/pipeline/plan"
	"gyver/internal/pipeline/reader"
)

type chatRequest struct {
	Model          string         `json:"model"`
	Temperature    *float64       `json:"temperature,omitempty"`
	Provider       *providerPrefs `json:"provider,omitempty"`
	Messages       []chatMessage  `json:"messages"`
	ResponseFormat responseFormat `json:"response_format"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type providerPrefs struct {
	RequireParameters bool `json:"require_parameters"`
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

func main() {
	file := flag.String("file", "testdata/fixtures/best.xlsx", "workbook path")
	only := flag.String("sheet", "", "plan only this sheet")
	base := flag.String("base", "", "LLM base URL (default LLM_BASE_URL)")
	model := flag.String("model", "", "model (default LLM_MODEL)")
	apiKey := flag.String("key", "", "API key (default LLM_API_KEY)")
	requireParams := flag.Bool("require-params", false, "send OpenRouter provider.require_parameters")
	flag.Parse()

	ctx := context.Background()
	if err := run(ctx, *file, *only, *base, *model, *apiKey, *requireParams); err != nil {
		slog.Error("smokellm", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, file, only, base, model, apiKey string, requireParams bool) error {
	ext := "xlsx"
	if file != "" && len(file) > 4 && file[len(file)-4:] == ".csv" {
		ext = "csv"
	}
	wb, err := reader.Open(file, ext)
	if err != nil {
		return err
	}
	defer wb.Close()

	seed := uint64(1) // fixed: reproducible sampling
	noop := func(context.Context) error { return nil }

	names := wb.Sheets()
	type summary struct {
		name string
		sig  string
		rows int
	}
	var inputs []pipeline.SheetInput
	sigs := map[string]string{}
	rowCount := map[string]int{}

	for _, name := range names {
		if only != "" && name != only {
			continue
		}
		rows, err := wb.Rows(name)
		if err != nil {
			return err
		}
		res, err := pipeline.Pass(ctx, rows, seed, noop)
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		if res.HeaderRow < 0 || res.RowCount == 0 {
			fmt.Printf("== %s: no LLM call (header_row=%d, data_rows=%d, any_content=%v)\n",
				name, res.HeaderRow, res.RowCount, res.AnyContent)
			continue
		}
		sig := pipeline.Signature(res.Header)
		sigs[name] = fmt.Sprintf("%x", sig[:8])
		rowCount[name] = res.RowCount
		inputs = append(inputs, pipeline.SheetInput{
			Name:      name,
			Rows:      res.RowCount,
			HeaderRow: res.HeaderRow + 1,
			Head:      res.Head,
			Header:    res.Header,
			Samples:   res.Rows,
			Fill:      res.Fill,
			Distinct:  res.Distinct,
			Kept:      pipeline.KeptColumns(res),
		})
	}

	// Refresh summaries: sigs and row counts known for every LLM sheet.
	var all []pipeline.SheetSummary
	for _, in := range inputs {
		all = append(all, pipeline.SheetSummary{
			Name: in.Name, Signature: sigs[in.Name], Rows: rowCount[in.Name],
		})
	}

	baseURL := base
	if baseURL == "" {
		baseURL = os.Getenv("LLM_BASE_URL")
	}
	modelName := model
	if modelName == "" {
		modelName = os.Getenv("LLM_MODEL")
	}
	if apiKey == "" {
		apiKey = os.Getenv("LLM_API_KEY")
	}
	var temperature *float64
	if v := os.Getenv("LLM_TEMPERATURE"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fmt.Errorf("LLM_TEMPERATURE %q: %w", v, err)
		}
		temperature = &f
	}

	client := &http.Client{Timeout: 120 * time.Second}
	schema := plan.LLMSchema()

	for i, in := range inputs {
		others := append([]pipeline.SheetSummary(nil), all[:i]...)
		others = append(others, all[i+1:]...)
		system, user := pipeline.Build(in, others)
		fmt.Printf("== %s (rows=%d, header_row=%d, prompt=%d+%d runes)\n",
			in.Name, in.Rows, in.HeaderRow, len([]rune(system)), len([]rune(user)))

		p, raw, err := complete(ctx, client, baseURL, modelName, apiKey, temperature, requireParams, system, user, schema)
		if err != nil {
			fmt.Printf("   LLM ERROR: %v\n", err)
			continue
		}
		fmt.Printf("   RAW: %s\n", raw)
		warnings := plan.Validate(&p, len(in.Header))
		for _, w := range warnings {
			fmt.Printf("   WARNING: %s\n", w)
		}
		out, _ := json.MarshalIndent(p, "   ", " ")
		fmt.Printf("   PLAN: %s\n\n", string(out))
	}
	return nil
}

func complete(ctx context.Context, client *http.Client, base, model, apiKey string, temperature *float64, requireParams bool, system, user string, schema map[string]any) (plan.Sheet, string, error) {
	payload := chatRequest{
		Model:       model,
		Temperature: temperature,
		Messages: []chatMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		ResponseFormat: responseFormat{
			Type: "json_schema",
			JSONSchema: jsonSchema{
				Name:   pipeline.SchemaName,
				Schema: schema,
				Strict: true,
			},
		},
	}
	if requireParams {
		payload.Provider = &providerPrefs{RequireParameters: true}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return plan.Sheet{}, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(base, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return plan.Sheet{}, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return plan.Sheet{}, "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return plan.Sheet{}, "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return plan.Sheet{}, "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(b), 400))
	}
	var chat struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &chat); err != nil {
		return plan.Sheet{}, "", fmt.Errorf("reply not JSON: %w (%s)", err, truncate(string(b), 400))
	}
	if len(chat.Choices) == 0 {
		return plan.Sheet{}, "", fmt.Errorf("no choices: %s", truncate(string(b), 400))
	}
	content := chat.Choices[0].Message.Content
	var p plan.Sheet
	if err := json.Unmarshal([]byte(content), &p); err != nil {
		return plan.Sheet{}, content, fmt.Errorf("content not valid plan JSON: %w", err)
	}
	return p, content, nil
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
