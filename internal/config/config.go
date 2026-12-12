// Package config loads process configuration from environment variables.
package config

import "github.com/caarlos0/env/v11"

type Config struct {
	DatabaseURL string `env:"DATABASE_URL,required,notEmpty"`
	HTTPAddr    string `env:"HTTP_ADDR" envDefault:":8080"`
	DataDir     string `env:"DATA_DIR" envDefault:"/data"`
	// MigrationsDir points at the goose SQL migrations. They live outside the
	// binary (run once via the one-shot compose service), so the binary reads
	// them from a path instead of an embed.
	MigrationsDir string `env:"MIGRATIONS_DIR" envDefault:"./migrations"`

	CORSOrigins    []string `env:"CORS_ORIGINS" envDefault:"http://localhost:3000"`
	UploadMaxBytes int64    `env:"UPLOAD_MAX_BYTES" envDefault:"2147483648"`

	LLMBaseURL string `env:"LLM_BASE_URL"`
	LLMAPIKey  string `env:"LLM_API_KEY"`
	LLMModel   string `env:"LLM_MODEL"`

	PostHogAPIKey            string `env:"POSTHOG_API_KEY"`
	PostHogHost              string `env:"POSTHOG_HOST" envDefault:"https://eu.i.posthog.com"`
	PostHogLLMCaptureContent bool   `env:"POSTHOG_LLM_CAPTURE_CONTENT" envDefault:"true"`

	Env     string `env:"APP_ENV" envDefault:"dev"`
	Version string `env:"APP_VERSION" envDefault:"dev"`

	ChunkWorkers int `env:"CHUNK_WORKERS" envDefault:"8"`
	// DBMaxConns caps the pgx pool size. Jobs hold a transaction while other
	// code acquires from the same pool, so the pool must be sized up front
	// (see db.Open); the default must cover the default queue's 10 workers
	// plus the chunks queue plus headroom.
	DBMaxConns int `env:"DB_MAX_CONNS" envDefault:"32"`
}

// Load parses the environment into a Config.
func Load() (Config, error) {
	return env.ParseAs[Config]()
}
