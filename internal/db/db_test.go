package db_test

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"gyver/internal/db"
	"gyver/internal/db/dbtest"
)

func TestMain(m *testing.M) { dbtest.Main(m) }

func count(t *testing.T, d *db.DB) int {
	t.Helper()
	var n int
	if err := d.SQL.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Open must size the pool explicitly: jobs hold a Tx while other code acquires
// from the same pool, so an on-demand pool can self-deadlock.
func TestOpen_PoolLimits(t *testing.T) {
	d, err := db.Open(context.Background(), dbtest.URL(), 7)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	cfg := d.Pool.Config()
	if cfg.MaxConns != 7 {
		t.Errorf("MaxConns = %d, want 7", cfg.MaxConns)
	}
	if cfg.MaxConnIdleTime != 5*time.Minute {
		t.Errorf("MaxConnIdleTime = %v, want 5m", cfg.MaxConnIdleTime)
	}
	if cfg.MaxConnLifetime != time.Hour {
		t.Errorf("MaxConnLifetime = %v, want 1h", cfg.MaxConnLifetime)
	}
	// maxConns <= 0 keeps pgxpool's own default (greater of 4 or NumCPU).
	d2, err := db.Open(context.Background(), dbtest.URL(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if want := int32(max(4, runtime.NumCPU())); d2.Pool.Config().MaxConns != want {
		t.Errorf("MaxConns = %d, want default %d", d2.Pool.Config().MaxConns, want)
	}
}

func TestWithTx_CommitAndRollback(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	if _, err := d.SQL.Exec(`CREATE TABLE t (id int)`); err != nil {
		t.Fatal(err)
	}
	err := d.WithTx(ctx, func(tx *db.Tx) error {
		_, err := tx.X.NewQuery(`INSERT INTO t (id) VALUES ({:id})`).Bind(map[string]any{"id": 1}).Execute()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, d); n != 1 {
		t.Fatalf("want 1 got %d", n)
	}
	boom := errors.New("boom")
	err = d.WithTx(ctx, func(tx *db.Tx) error {
		if _, err := tx.X.NewQuery(`INSERT INTO t (id) VALUES ({:id})`).Bind(map[string]any{"id": 2}).Execute(); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
	if n := count(t, d); n != 1 {
		t.Fatalf("want 1 got %d", n)
	}
}

func TestWithTx_PanicRollsBack(t *testing.T) {
	d := dbtest.New(t)
	if _, err := d.SQL.Exec(`CREATE TABLE t (id int)`); err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic")
			}
		}()
		_ = d.WithTx(context.Background(), func(tx *db.Tx) error {
			_, _ = tx.SQL.Exec(`INSERT INTO t (id) VALUES (1)`)
			panic("x")
		})
	}()
	if n := count(t, d); n != 0 {
		t.Fatalf("want 0 got %d", n)
	}
}

func TestIsUnique(t *testing.T) {
	d := dbtest.New(t)
	if _, err := d.SQL.Exec(`CREATE TABLE u (name text, CONSTRAINT u_name UNIQUE (name))`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec(`INSERT INTO u VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	_, err := d.SQL.Exec(`INSERT INTO u VALUES ('a')`)
	if err == nil {
		t.Fatal("expected error")
	}
	if !db.IsUnique(err, "u_name") {
		t.Fatalf("IsUnique false: %v", err)
	}
	if db.IsUnique(err, "other") {
		t.Fatal("wrong constraint matched")
	}
	if db.PgCode(err) != "23505" {
		t.Fatalf("code %q", db.PgCode(err))
	}
}
