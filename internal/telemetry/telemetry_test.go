package telemetry

import (
	"context"
	"strings"
	"testing"

	"github.com/posthog/posthog-go/v2"

	"gyver/internal/config"
)

func TestNew_NoKeyIsDisabled(t *testing.T) {
	c, err := New(config.Config{}, "api")
	if err != nil {
		t.Fatal(err)
	}
	c.Capture(context.Background(), "x", map[string]any{"rows": 1})
	c.CaptureAI(context.Background(), AIGeneration{Model: "m"})
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAllowList_DropsRowData(t *testing.T) {
	in := posthog.Capture{Event: "e", Properties: posthog.NewProperties().
		Set("import_job_id", "x").Set("ral", "35000").Set("client_name", "Acme").Set("$session_id", "s")}
	out := beforeSend(in).(posthog.Capture)
	if _, ok := out.Properties["import_job_id"]; !ok {
		t.Error("import_job_id dropped")
	}
	if _, ok := out.Properties["$session_id"]; !ok {
		t.Error("$session_id dropped")
	}
	for _, k := range []string{"ral", "client_name"} {
		if _, ok := out.Properties[k]; ok {
			t.Errorf("%s kept", k)
		}
	}
}

func TestAllowList_PipelineProperties(t *testing.T) {
	in := posthog.Capture{Event: "import_committed", Properties: posthog.NewProperties().
		Set("stage", "resolve").Set("sheets", 3).Set("duplicate_of", "u").
		Set("committed", 12).Set("dropped", 1)}
	out := beforeSend(in).(posthog.Capture)
	for _, k := range []string{"stage", "sheets", "duplicate_of", "committed", "dropped"} {
		if _, ok := out.Properties[k]; !ok {
			t.Errorf("%s dropped", k)
		}
	}
}

// TestAllowList_DiffAndFailureProperties: the import_diffed counters, the
// scope of the run and the import_failed stage key all pass.
func TestAllowList_DiffAndFailureProperties(t *testing.T) {
	in := posthog.Capture{Event: "import_diffed", Properties: posthog.NewProperties().
		Set("scope", "stale").Set("records", 9).Set("within_file", 4).
		Set("db_vs_file", 2).Set("blocked", 1).Set("stale", 3).Set("stale_matches", 2).
		Set("duration_ms", 120)}
	out := beforeSend(in).(posthog.Capture)
	for _, k := range []string{"scope", "records", "within_file", "db_vs_file",
		"blocked", "stale", "stale_matches", "duration_ms"} {
		if _, ok := out.Properties[k]; !ok {
			t.Errorf("%s dropped", k)
		}
	}
	in = posthog.Capture{Event: "import_failed", Properties: posthog.NewProperties().
		Set("stage", "chunk").Set("import_job_id", "x")}
	out = beforeSend(in).(posthog.Capture)
	if _, ok := out.Properties["stage"]; !ok {
		t.Error("stage dropped on import_failed")
	}
}

func TestCaptureAI_ContentSwitch(t *testing.T) {
	g := AIGeneration{Model: "m", Input: "in", Output: "out"}
	off := buildAIMessage("d", g, false)
	if _, ok := off.Properties["$ai_input"]; ok {
		t.Error("input present")
	}
	if _, ok := off.Properties["$ai_output"]; ok {
		t.Error("output present")
	}
	on := buildAIMessage("d", g, true)
	if on.Properties["$ai_input"] != "in" || on.Properties["$ai_output"] != "out" {
		t.Error("content missing")
	}
}

func exc(value string) posthog.Exception {
	return posthog.Exception{DistinctId: "d", ExceptionList: []posthog.ExceptionItem{{Type: "E", Value: value}}}
}

func TestAllowList_ScrubsExceptionText(t *testing.T) {
	out := beforeSend(exc(`invalid RAL "35000" for Acme, row 12345, mail a.b@x.it`)).(posthog.Exception)
	want := `invalid RAL "…" for Acme, row #, mail <email>`
	if got := out.ExceptionList[0].Value; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestAllowList_TruncatesLongException(t *testing.T) {
	out := beforeSend(exc(strings.Repeat("é", 1000))).(posthog.Exception)
	if n := len([]rune(out.ExceptionList[0].Value)); n != 300 {
		t.Errorf("len %d", n)
	}
}

func TestAllowList_DropsPersonDataKeys(t *testing.T) {
	in := posthog.Capture{Event: "e", Groups: posthog.NewGroups().Set("company", "acme"),
		Properties: posthog.NewProperties().Set("$set", map[string]any{"email": "a"}).
			Set("$set_once", 1).Set("$groups", 1).Set("$unset", 1).Set("$ai_input", "x").Set("$ai_output", "y").
			Set("$ai_model", "m").Set("$session_id", "s")}
	out := beforeSend(in).(posthog.Capture)
	for _, k := range []string{"$set", "$set_once", "$groups", "$unset", "$ai_input", "$ai_output"} {
		if _, ok := out.Properties[k]; ok {
			t.Errorf("%s kept", k)
		}
	}
	for _, k := range []string{"$ai_model", "$session_id"} {
		if _, ok := out.Properties[k]; !ok {
			t.Errorf("%s dropped", k)
		}
	}
	if out.Groups != nil {
		t.Error("groups kept")
	}
}

func TestAllowList_AIContentOnlyOnGeneration(t *testing.T) {
	g := AIGeneration{Input: "in", Output: "out"}
	on := beforeSend(buildAIMessage("d", g, true)).(posthog.Capture)
	if on.Properties["$ai_input"] != "in" || on.Properties["$ai_output"] != "out" {
		t.Error("content dropped on $ai_generation")
	}
	off := beforeSend(buildAIMessage("d", g, false)).(posthog.Capture)
	if _, ok := off.Properties["$ai_input"]; ok {
		t.Error("content present with switch off")
	}
}

func TestAllowList_DropsIdentify(t *testing.T) {
	if beforeSend(posthog.Identify{DistinctId: "d"}) != nil {
		t.Error("identify not dropped")
	}
}
