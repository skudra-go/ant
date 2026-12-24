// Package exec defines the seam between ant and database/sql.
package exec

import (
	"context"
	"database/sql"
)

// Rows is the row set a QueryContext returns. *sql.Rows satisfies it; the
// observing executor may return a wrapper that reports an error arriving while
// the rows are read (#423). It is the internal observation seam; the public
// schema.Querier still uses the concrete *sql.Rows.
type Rows interface {
	Next() bool
	Scan(dest ...any) error
	Close() error
	Err() error
	Columns() ([]string, error)
	ColumnTypes() ([]*sql.ColumnType, error)
}

// Executor is the part of *sql.DB, *sql.Tx, and *sql.Conn that ant uses to
// run statements. QueryContext returns Rows rather than the concrete
// *sql.Rows so an executor can wrap the rows and finalize observation when
// reading finishes.
type Executor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (Rows, error)
}

// The concrete database/sql handles return *sql.Rows, whose method set does
// not match an interface return, so adapt them at the few boundaries that
// pass one as an Executor.
type dbExecutor struct {
	db   *sql.DB
	read Reader
}

// DB adapts a *sql.DB to Executor. Its queries go past database/sql when a Reader
// is registered for its driver. A stale statement is run again, which is safe here
// and not on the other executors, whose connection may be in a transaction that the
// failure ended.
func DB(db *sql.DB) Executor { return dbExecutor{db, ReaderOf(db)} }

func (e dbExecutor) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	result, err := e.db.ExecContext(ctx, query, args...)

	for range e.reruns(err) {
		if result, err = e.db.ExecContext(ctx, query, args...); !Stale(err) {
			break
		}
	}

	return result, err
}

func (e dbExecutor) QueryContext(ctx context.Context, query string, args ...any) (Rows, error) {
	rows, err := e.query(ctx, query, args)

	for range e.reruns(err) {
		if rows, err = e.query(ctx, query, args); !Stale(err) {
			break
		}
	}

	return rows, err
}

func (e dbExecutor) query(ctx context.Context, query string, args []any) (Rows, error) {
	if rows, ok, err := e.read.onPool(ctx, e.db, query, args); ok {
		return rows, err
	}

	return e.db.QueryContext(ctx, query, args...)
}

type txExecutor struct{ tx *sql.Tx }

// Tx adapts a *sql.Tx to Executor.
func Tx(tx *sql.Tx) Executor { return txExecutor{tx} }

func (e txExecutor) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	return e.tx.ExecContext(ctx, query, args...)
}

func (e txExecutor) QueryContext(ctx context.Context, query string, args ...any) (Rows, error) {
	return e.tx.QueryContext(ctx, query, args...)
}

type connExecutor struct{ conn *sql.Conn }

// Conn adapts a *sql.Conn to Executor.
func Conn(conn *sql.Conn) Executor { return connExecutor{conn} }

func (e connExecutor) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	return e.conn.ExecContext(ctx, query, args...)
}

func (e connExecutor) QueryContext(ctx context.Context, query string, args ...any) (Rows, error) {
	return e.conn.QueryContext(ctx, query, args...)
}

var (
	_ Executor = dbExecutor{}
	_ Executor = txExecutor{}
	_ Executor = connExecutor{}
)
