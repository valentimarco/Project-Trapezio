package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"

	"github.com/pressly/goose/v3"
	"github.com/riverqueue/river/riverdriver/riverdatabasesql"
	"github.com/riverqueue/river/rivermigrate"
)

// Migrate applies the SQL migrations found in dir (goose), then River's own
// tables. dir lives outside the binary on purpose: migrations run once via the
// one-shot compose service, so embedding them would copy them into every
// build for nothing.
func Migrate(ctx context.Context, sqlDB *sql.DB, dir string) error {
	// goose's own "no migrations found" error does not name the directory; stat
	// first so a misconfigured MIGRATIONS_DIR produces a clear message.
	if st, err := os.Stat(dir); err != nil {
		return fmt.Errorf("db: migrations dir %q: %w", dir, err)
	} else if !st.IsDir() {
		return fmt.Errorf("db: migrations dir %q: not a directory", dir)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, os.DirFS(dir),
		// Our slog default, not goose's std-log fallback (whose output is
		// double-formatted inside slog's text handler).
		goose.WithSlog(slog.Default()))
	if err != nil {
		return fmt.Errorf("db: goose provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("db: goose up: %w", err)
	}
	rm, err := rivermigrate.New(riverdatabasesql.New(sqlDB), nil)
	if err != nil {
		return fmt.Errorf("db: river migrator: %w", err)
	}
	if _, err := rm.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return fmt.Errorf("db: river migrate: %w", err)
	}
	return nil
}
