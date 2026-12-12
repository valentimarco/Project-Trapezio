// Package db provides the Postgres pool, dbx access and transactions.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pocketbase/dbx"
)

// DB bundles the pgx pool, a database/sql handle over it and the dbx wrapper.
type DB struct {
	Pool *pgxpool.Pool
	SQL  *sql.DB
	X    *dbx.DB
}

// Tx is a transaction exposed both as *sql.Tx (for River) and *dbx.Tx.
type Tx struct {
	X   *dbx.Tx
	SQL *sql.Tx
}

// Open connects to Postgres. maxConns caps the pool size (config.DBMaxConns);
// 0 or less keeps pgxpool's own default (the greater of 4 or NumCPU).
//
// The pool is sized explicitly on purpose. Jobs hold a transaction (the *sql.Tx
// handed to River) while other code acquires further connections from the same
// pool; a pool that grows only on demand can self-deadlock once every
// connection holds a Tx and the pool refuses to grow. Two rules follow:
//
//   - keep maxConns above the queue concurrency (see jobs.New's warning);
//   - code holding a Tx must not acquire from d.X or d.Pool. Pass the tx down
//     (dbx wraps it with dbx.DB.Wrap) instead of opening a new connection.
func Open(ctx context.Context, url string, maxConns int) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("db: parse config: %w", err)
	}
	if maxConns > 0 {
		cfg.MaxConns = int32(maxConns)
	}
	// Rotate connections: idle ones after 5 minutes, any after an hour. Frees
	// memory and refreshes state behind load balancers / server restarts.
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.MaxConnLifetime = time.Hour
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: open pool: %w", err)
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	return &DB{Pool: pool, SQL: sqlDB, X: dbx.NewFromDB(sqlDB, "postgres")}, nil
}

// Close closes the sql handle and the pool.
func (d *DB) Close() {
	_ = d.SQL.Close()
	d.Pool.Close()
}

// Ping checks connectivity.
func (d *DB) Ping(ctx context.Context) error { return d.Pool.Ping(ctx) }

// WithTx runs fn in a transaction, rolling back on error or panic (re-panicking).
func (d *DB) WithTx(ctx context.Context, fn func(tx *Tx) error) (err error) {
	sqlTx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("db: begin: %w", err)
	}
	done := false
	defer func() {
		if p := recover(); p != nil {
			_ = sqlTx.Rollback()
			panic(p)
		}
		if !done {
			_ = sqlTx.Rollback()
		}
	}()
	if err = fn(&Tx{X: d.X.Wrap(sqlTx), SQL: sqlTx}); err != nil {
		return err
	}
	done = true
	if err = sqlTx.Commit(); err != nil {
		return fmt.Errorf("db: commit: %w", err)
	}
	return nil
}

// PgCode returns the SQLSTATE of err, or "" if it is not a Postgres error.
func PgCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

// IsUnique reports whether err is a unique violation on the named constraint.
func IsUnique(err error, constraint string) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505" && pe.ConstraintName == constraint
}

// PgConstraint returns the violated constraint name of a Postgres error, or "".
func PgConstraint(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.ConstraintName
	}
	return ""
}
