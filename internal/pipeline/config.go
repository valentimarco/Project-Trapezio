package pipeline

import (
	"time"

	"gyver/internal/config"
)

// Config gathers the pipeline's global constants: the stage job timeouts,
// the batch sizes and the sampling knobs. One place to tune in prod.
//
// Defaults are the design values; ChunkRows and CommitBatch come from the
// process env (config.Config). Main builds it once with ConfigFrom and
// passes it down through Deps.CfgPipeline.
type Config struct {
	// Stage job timeouts (river.WorkerDefaults.Timeout), below the River
	// rescuer threshold (jobs.New raises it to 2h).
	StageJobTimeout   time.Duration // split, resolve, diff, commit
	ProfileJobTimeout time.Duration // one LLM call per unknown sheet
	ChunkJobTimeout   time.Duration // one chunk's rows

	// Sizing.
	ChunkRows   int // data rows per CSV chunk (env CHUNK_ROWS)
	CommitBatch int // import_records per commit batch tx (env COMMIT_BATCH)
	ApplyBatch  int // C1 step 4: entities per apply batch
	CreateBatch int // C1 step 2: creates per batch

	// LLM.
	LLMAttempts     int // in-job retries on a failed completion
	PromptCellRunes int // max runes per cell inside the prompt

	// Sampling (profile stage, sample.go).
	SampleHeadRows        int // raw rows kept as they are
	DetectRows            int // rows scanned for the header row
	SampleRows            int // reservoir rows on a normal sheet
	SampleRowsWide        int // reservoir rows on a wide sheet
	WideColumnCount       int // "wide" threshold
	DistinctPerColumn     int // distinct values kept per column
	DistinctSeenCap       int // seen-set growth cap per column
	RowsBetweenHeartbeats int

	// Events: throttle for the commit phase's per-batch gyver_progress.
	EventEvery time.Duration
}

// Defaults are the design values; see Config.
func Defaults() Config {
	return Config{
		StageJobTimeout:       30 * time.Minute,
		ProfileJobTimeout:     90 * time.Minute,
		ChunkJobTimeout:       5 * time.Minute,
		ChunkRows:             5000,
		CommitBatch:           1000,
		ApplyBatch:            1000,
		CreateBatch:           1000,
		LLMAttempts:           3,
		PromptCellRunes:       80,
		SampleHeadRows:        10,
		DetectRows:            50,
		SampleRows:            20,
		SampleRowsWide:        10,
		WideColumnCount:       150,
		DistinctPerColumn:     5,
		DistinctSeenCap:       1000,
		RowsBetweenHeartbeats: 10000,
		EventEvery:            time.Second,
	}
}

// ConfigFrom builds the pipeline Config from the process env config.
func ConfigFrom(cfg config.Config) Config {
	c := Defaults()
	if cfg.ChunkRows > 0 {
		c.ChunkRows = cfg.ChunkRows
	}
	if cfg.CommitBatch > 0 {
		c.CommitBatch = cfg.CommitBatch
	}
	return c
}

// orDefaults resolves a zero Pipeline (tests building stage Deps by hand)
// to the design defaults; production always sets it via ConfigFrom.
func (c Config) orDefaults() Config {
	if c == (Config{}) {
		return Defaults()
	}
	return c
}
