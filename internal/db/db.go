// Package db wraps the MySQL connection pool and transaction helpers.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// ErrNotImplemented is returned by stubs that still need their real behaviour.
var ErrNotImplemented = errors.New("not implemented")

// Open connects and waits (up to ~60s) for MySQL to accept connections.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	d, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(20)
	d.SetConnMaxLifetime(5 * time.Minute)
	var pingErr error
	for i := 0; i < 30; i++ {
		if pingErr = d.PingContext(ctx); pingErr == nil {
			return d, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return nil, fmt.Errorf("database not reachable: %w", pingErr)
}

// WithTx runs fn in a transaction at the given isolation level, committing if
// fn returns nil and rolling back otherwise.
func WithTx(ctx context.Context, d *sql.DB, level sql.IsolationLevel, fn func(tx *sql.Tx) error) error {
	tx, err := d.BeginTx(ctx, &sql.TxOptions{Isolation: level})
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Migrate executes every *.sql file in files, in filename order. Each file must
// contain exactly one (idempotent) statement.
func Migrate(ctx context.Context, d *sql.DB, files fs.FS) error {
	names, err := fs.Glob(files, "*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		body, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		if _, err := d.ExecContext(ctx, string(body)); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	return nil
}
