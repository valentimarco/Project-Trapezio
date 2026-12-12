// Package dbtest provides per-test databases cloned from a shared template.
//
// Tests run against a Postgres the developer already runs: the compose stack's
// postgres (published on localhost:5432) or whatever TEST_DATABASE_URL points
// at. There is no container management here on purpose — the binary should not
// carry (or start) test infrastructure. If no database answers, tests fail
// fast with instructions instead of silently skipping.
//
// Per package, Main prepares gyver_template from the repo-root migrations, then
// New clones it per test (dropped again in t.Cleanup). If the template was
// built from older migrations it is dropped and rebuilt; a session advisory
// lock keeps parallel test packages from cloning while that happens.
package dbtest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gyver/internal/db"
)

const templateName = "gyver_template"

// Session advisory lock around template preparation and cloning: parallel test
// packages share one Postgres, and only one may rebuild or clone the template
// at a time (a concurrent CREATE DATABASE ... TEMPLATE fails while the source
// has active backends, or mid-drop).
const (
	lockSQL   = "SELECT pg_advisory_lock(hashtext('gyver_dbtest_template'))"
	unlockSQL = "SELECT pg_advisory_unlock(hashtext('gyver_dbtest_template'))"
)

var (
	baseURL       string // test database URL, from TEST_DATABASE_URL or the default
	migrationsDir string // repo-root migrations directory
)

// Main checks connectivity to the test database (failing fast with
// instructions when none answers), prepares the template database and runs the
// tests.
func Main(m *testing.M) {
	baseURL = os.Getenv("TEST_DATABASE_URL")
	if baseURL == "" {
		baseURL = "postgres://gyver:gyver@localhost:5432/gyver?sslmode=disable"
	}
	migrationsDir = migrationsPath()
	os.Exit(run(m))
}

func run(m *testing.M) int {
	ctx := context.Background()
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	admin, err := db.Open(pingCtx, baseURL, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, noDatabaseMsg(err))
		return 1
	}
	defer admin.Close()
	if err := admin.Ping(pingCtx); err != nil {
		fmt.Fprintln(os.Stderr, noDatabaseMsg(err))
		return 1
	}
	if err := prepareTemplate(ctx, admin); err != nil {
		fmt.Fprintln(os.Stderr, "dbtest: template:", err)
		return 1
	}
	return m.Run()
}

func noDatabaseMsg(err error) string {
	return fmt.Sprintf("dbtest: no test database: run `docker compose up -d postgres` or set TEST_DATABASE_URL (url: %s, err: %v)", baseURL, err)
}

func prepareTemplate(ctx context.Context, admin *db.DB) error {
	latest, err := latestMigrationVersion(migrationsDir)
	if err != nil {
		return err
	}
	// Re-check staleness inside the lock so parallel packages serialize:
	// the second one sees the fresh template the first built and does nothing.
	conn, err := admin.SQL.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() {
		// The session lock lives on this connection: release it before it
		// returns to the pool, or it would be held until the pool closes.
		_, _ = conn.ExecContext(ctx, unlockSQL)
		_ = conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, lockSQL); err != nil {
		return fmt.Errorf("advisory lock: %w", err)
	}

	exists := false
	var one int
	err = conn.QueryRowContext(ctx, `SELECT 1 FROM pg_database WHERE datname = $1`, templateName).Scan(&one)
	switch {
	case err == sql.ErrNoRows: // build it below
	case err != nil:
		return err
	default:
		exists = true
	}

	applied := int64(0)
	if exists {
		applied, err = templateVersion(ctx)
		if err != nil {
			return err
		}
	}
	if exists && applied == latest {
		return nil
	}
	// Missing or stale (built from older migrations): drop and rebuild.
	if exists {
		if _, err := conn.ExecContext(ctx, "DROP DATABASE "+templateName+" WITH (FORCE)"); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "CREATE DATABASE "+templateName); err != nil {
		return err
	}
	tpl, err := db.Open(ctx, urlFor(templateName), 0)
	if err != nil {
		return err
	}
	defer tpl.Close()
	return db.Migrate(ctx, tpl.SQL, migrationsDir)
}

// templateVersion returns the max goose version applied to gyver_template, 0 if
// it has no goose_db_version table (present but never migrated).
func templateVersion(ctx context.Context) (int64, error) {
	tpl, err := db.Open(ctx, urlFor(templateName), 0)
	if err != nil {
		return 0, err
	}
	defer tpl.Close()
	var v int64
	err = tpl.SQL.QueryRowContext(ctx, `SELECT COALESCE(max(version_id), 0) FROM goose_db_version`).Scan(&v)
	if err != nil && db.PgCode(err) == "42P01" { // undefined_table
		return 0, nil
	}
	return v, err
}

// latestMigrationVersion reads the highest migration number from the *.sql
// filenames in dir. goose records every applied version in goose_db_version, so
// after a full Up the max recorded version equals the max filename prefix;
// comparing the two detects a stale template without a probe database.
func latestMigrationVersion(dir string) (int64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("dbtest: read migrations dir %q: %w", dir, err)
	}
	var max int64
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		digits := e.Name()
		if i := strings.Index(digits, "_"); i >= 0 {
			digits = digits[:i]
		}
		var v int64
		if _, err := fmt.Sscanf(digits, "%d", &v); err != nil {
			continue // not a goose versioned migration
		}
		if v > max {
			max = v
		}
	}
	if max == 0 {
		return 0, fmt.Errorf("dbtest: no versioned migrations found in %q", dir)
	}
	return max, nil
}

// migrationsPath returns the repo-root migrations directory, derived from this
// file's location so it is correct no matter which directory a package's tests
// run in.
func migrationsPath() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "migrations"
	}
	// dbtest.go lives at <repo>/internal/db/dbtest/dbtest.go: three levels up.
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "migrations")
}

func urlFor(name string) string {
	// baseURL looks like postgres://u:p@host:port/db?options: swap the last
	// path segment (the database name), keeping any query string.
	i := strings.LastIndex(baseURL, "/")
	if j := strings.Index(baseURL[i:], "?"); j >= 0 {
		return baseURL[:i+1] + name + baseURL[i+j:]
	}
	return baseURL[:i+1] + name
}

// URL returns the test database URL, for tests that need a raw DSN (e.g.
// checking pool construction without connecting).
func URL() string { return baseURL }

// New creates an isolated database cloned from the template; it is dropped on cleanup.
func New(t *testing.T) *db.DB {
	t.Helper()
	ctx := context.Background()
	name := "t_" + randName()

	admin, err := db.Open(ctx, baseURL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	conn, err := admin.SQL.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, unlockSQL)
		_ = conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, lockSQL); err != nil {
		t.Fatal(err)
	}
	// The template's backend may still be exiting right after prepareTemplate
	// closed it ("source database ... is being accessed by other users",
	// SQLSTATE 55006): retry briefly.
	var cloneErr error
	for i := 0; i < 10; i++ {
		_, cloneErr = conn.ExecContext(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", name, templateName))
		if cloneErr == nil || db.PgCode(cloneErr) != "55006" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if cloneErr != nil {
		t.Fatal(cloneErr)
	}
	d, err := db.Open(ctx, urlFor(name), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Close()
		dropDatabase(name)
	})
	return d
}

// Scratch returns a fresh, empty database (no migrations applied); it is
// dropped on cleanup. Use it for tests of the migrations themselves.
func Scratch(t *testing.T) *db.DB {
	t.Helper()
	ctx := context.Background()
	admin, err := db.Open(ctx, baseURL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := "s_" + randName()
	if _, err := admin.SQL.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(ctx, urlFor(name), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Close()
		dropDatabase(name)
	})
	return d
}

func randName() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func dropDatabase(name string) {
	a, err := sql.Open("pgx", baseURL)
	if err != nil {
		return
	}
	defer a.Close()
	_, _ = a.Exec(fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", name))
}
