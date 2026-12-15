// Package config loads process configuration from environment variables.
package config

import "github.com/caarlos0/env/v11"

type Config struct {
	DatabaseURL string `env:"DATABASE_URL,required,notEmpty"`
	HTTPAddr    string `env:"HTTP_ADDR" envDefault:":8080"`
	DataDir     string `env:"DATA_DIR" envDefault:"/data"`
	// ChromeBin is the optional path to a headless Chromium/Chrome binary
	// used to render invoice PDFs. Empty falls back to the pure-Go renderer.
	ChromeBin string `env:"CHROME_BIN"`
	// MigrationsDir points at the goose SQL migrations. They live outside the
	// binary (run once via the one-shot compose service), so the binary reads
	// them from a path instead of an embed.
	MigrationsDir string `env:"MIGRATIONS_DIR" envDefault:"./migrations"`

	CORSOrigins    []string `env:"CORS_ORIGINS" envDefault:"http://localhost:3000"`
	UploadMaxBytes int64    `env:"UPLOAD_MAX_BYTES" envDefault:"2147483648"`

	LLMBaseURL string `env:"LLM_BASE_URL"`
	LLMAPIKey  string `env:"LLM_API_KEY"`
	LLMModel   string `env:"LLM_MODEL"`
	// LLMTemperature is the sampling temperature sent with every LLM call.
	// Unset means the field is omitted from the request and the server's own
	// default applies; 0 is a real value (deterministic extraction) and is
	// sent as such.
	LLMTemperature *float64 `env:"LLM_TEMPERATURE"`
	// LLMRequireParameters sends OpenRouter's provider.require_parameters
	// flag: the request fails loudly when no endpoint for the model
	// supports every parameter sent (strict JSON schema above all), instead
	// of the schema being silently ignored by an endpoint without it.
	LLMRequireParameters bool `env:"LLM_REQUIRE_PARAMETERS"`

	// LogLevel is the minimum slog level of the process's text handler
	// (debug | info | warn | error). River's logger is slog.Default(), so
	// this governs job lifecycle logs too (job errored, retrying, stuck).
	LogLevel string `env:"LOG_LEVEL" envDefault:"info"`

	PostHogAPIKey            string `env:"POSTHOG_API_KEY"`
	PostHogHost              string `env:"POSTHOG_HOST" envDefault:"https://eu.i.posthog.com"`
	PostHogLLMCaptureContent bool   `env:"POSTHOG_LLM_CAPTURE_CONTENT" envDefault:"true"`

	Env     string `env:"APP_ENV" envDefault:"dev"`
	Version string `env:"APP_VERSION" envDefault:"dev"`

	ChunkWorkers int `env:"CHUNK_WORKERS" envDefault:"8"`
	// ChunkRows is the number of data rows per CSV chunk the split job writes
	// (design: 5,000 per chunk).
	ChunkRows int `env:"CHUNK_ROWS" envDefault:"5000"`
	// CommitBatch is how many import_records one commit transaction writes
	// (design: 1,000 short transactions per commit, locks held for
	// milliseconds).
	CommitBatch int `env:"COMMIT_BATCH" envDefault:"1000"`
	// DBMaxConns caps the pgx pool size. Jobs hold a transaction while other
	// code acquires from the same pool, so the pool must be sized up front
	// (see db.Open); the default must cover the default queue's 10 workers
	// plus the chunks queue plus headroom.
	DBMaxConns int `env:"DB_MAX_CONNS" envDefault:"32"`

	// BillingRunAfterImport enqueues a billing run (trigger import_commit)
	// when an import commit completes. Off by default (decision 5).
	BillingRunAfterImport bool `env:"BILLING_RUN_AFTER_IMPORT" envDefault:"false"`
}

// Load parses the environment into a Config.
func Load() (Config, error) {
	return env.ParseAs[Config]()
}
