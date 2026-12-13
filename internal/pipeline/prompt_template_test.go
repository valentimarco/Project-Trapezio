package pipeline

import (
	"strings"
	"testing"
)

// The prompt template renders with the real catalog and parser rules and
// leaves no placeholder behind: production (Build) and the smoke tool render
// the same embedded file, so a template regression is visible here.
func TestPromptTemplateRenders(t *testing.T) {
	if strings.TrimSpace(promptMD) == "" {
		t.Fatal("embedded prompt template is empty")
	}
	if !strings.Contains(promptMD, "{{catalog}}") {
		t.Fatal("template lost its {{catalog}} placeholder")
	}
	rendered := sheetSystemPrompt()
	if strings.Contains(rendered, "{{") {
		t.Fatalf("rendered prompt still holds a placeholder: %.80s", rendered)
	}
	if !strings.Contains(rendered, "client.fee_percentage") {
		t.Fatal("rendered prompt lost the catalog")
	}
	if !strings.Contains(rendered, "Parser meanings:") ||
		!strings.Contains(rendered, "A decimal rate or share") {
		t.Fatal("rendered prompt lost the parser semantics")
	}
}
