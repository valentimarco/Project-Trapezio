package pipeline

import (
	"testing"
	"time"

	"gyver/internal/config"
)

// The pipeline constants live in one Config so prod tuning touches one
// place; the defaults are the design values.
func TestConfigDefaults(t *testing.T) {
	c := ConfigFrom(config.Config{})
	if c.StageJobTimeout != 30*time.Minute {
		t.Errorf("StageJobTimeout = %v, want 30m", c.StageJobTimeout)
	}
	if c.ProfileJobTimeout != 90*time.Minute {
		t.Errorf("ProfileJobTimeout = %v, want 90m", c.ProfileJobTimeout)
	}
	if c.ChunkJobTimeout != 5*time.Minute {
		t.Errorf("ChunkJobTimeout = %v, want 5m", c.ChunkJobTimeout)
	}
	if c.ChunkRows != 5000 {
		t.Errorf("ChunkRows = %d, want 5000", c.ChunkRows)
	}
	if c.CommitBatch != 1000 {
		t.Errorf("CommitBatch = %d, want 1000", c.CommitBatch)
	}
	if c.ApplyBatch != 1000 {
		t.Errorf("ApplyBatch = %d, want 1000", c.ApplyBatch)
	}
	if c.LLMAttempts != 3 {
		t.Errorf("LLMAttempts = %d, want 3", c.LLMAttempts)
	}
	if c.PromptCellRunes != 80 {
		t.Errorf("PromptCellRunes = %d, want 80", c.PromptCellRunes)
	}
	if c.SampleHeadRows != 10 {
		t.Errorf("SampleHeadRows = %d, want 10", c.SampleHeadRows)
	}
	if c.SampleRows != 20 || c.SampleRowsWide != 10 {
		t.Errorf("SampleRows = %d/%d, want 20/10", c.SampleRows, c.SampleRowsWide)
	}
	if c.RowsBetweenHeartbeats != 10000 {
		t.Errorf("RowsBetweenHeartbeats = %d, want 10000", c.RowsBetweenHeartbeats)
	}
	if c.EventEvery != time.Second {
		t.Errorf("EventEvery = %v, want 1s", c.EventEvery)
	}
}

// ChunkRows/CommitBatch come from the process config's env-backed values.
func TestConfigFromProcessEnv(t *testing.T) {
	c := ConfigFrom(config.Config{ChunkRows: 777, CommitBatch: 88})
	if c.ChunkRows != 777 || c.CommitBatch != 88 {
		t.Fatalf("env-backed fields = %d/%d, want 777/88", c.ChunkRows, c.CommitBatch)
	}
}
