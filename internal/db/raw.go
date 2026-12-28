package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/faaaaq/whydah/internal/db/migrations"
)

type queryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Raw is a thin database/sql wrapper that rebinds `?` placeholders for
// PostgreSQL, matching the Node db.raw interface used throughout the core.
type Raw struct {
	db      *sql.DB
	q       queryer
	dialect migrations.Dialect
}

// NewRaw wraps an open database handle. driver follows config DB driver names
// ("sqlite" or "postgres").
func NewRaw(handle *sql.DB, driver string) *Raw {
	return &Raw{db: handle, q: handle, dialect: migrations.DialectFromDriverName(driver)}
}

func (r *Raw) rebind(query string) string {
	return migrations.BindPlaceholders(query, r.dialect)
}

// Exec runs a statement with positional arguments.
func (r *Raw) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return r.q.ExecContext(ctx, r.rebind(query), args...)
}

// Query runs a query returning rows.
func (r *Raw) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return r.q.QueryContext(ctx, r.rebind(query), args...)
}

// QueryRow runs a query returning at most one row.
func (r *Raw) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return r.q.QueryRowContext(ctx, r.rebind(query), args...)
}

// Tx runs fn inside a transaction, passing a Raw bound to the transaction.
func (r *Raw) Tx(ctx context.Context, fn func(tx *Raw) error) error {
	if r.db == nil {
		return errors.New("db: nested transaction not supported")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txRaw := &Raw{q: tx, dialect: r.dialect}
	if err := fn(txRaw); err != nil {
		return err
	}
	return tx.Commit()
}
