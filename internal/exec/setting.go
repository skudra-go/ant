package exec

import (
	"context"
	"database/sql"
	"errors"
	"sync"
)

// Setting runs, on an executor whose statements are those of one transaction, what
// gives the transaction its settings. It returns the error of a value that ctx does
// not have before it runs anything.
type Setting func(ctx context.Context, to Executor) error

// Starter begins transactions: a pool or one connection.
type Starter interface {
	BeginTx(ctx context.Context, options *sql.TxOptions) (*sql.Tx, error)
}

// setting runs each statement in a transaction of its own that has the settings, so
// that no connection goes back to the pool with them.
type setting struct {
	db  *sql.DB // nil on one connection
	on  *sql.Conn
	set Setting
}

// SettingDB is DB for a pool whose every statement needs set.
func SettingDB(db *sql.DB, set Setting) Executor { return setting{db: db, set: set} }

// SettingConn is Conn for a connection whose every statement needs set.
func SettingConn(conn *sql.Conn, set Setting) Executor { return setting{on: conn, set: set} }

// begin starts a transaction with the settings. Done ends it: it commits, unless
// failed is an error, and gives the connection back.
func (s setting) begin(
	ctx context.Context,
) (tx *sql.Tx, conn *sql.Conn, done func(failed error) error, err error) {
	conn = s.on
	release := func() error { return nil }

	if conn == nil {
		if conn, err = s.db.Conn(ctx); err != nil {
			return nil, nil, nil, err
		}

		release = conn.Close
	}

	tx, err = conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, nil, join(err, release())
	}

	done = func(failed error) error {
		if failed != nil {
			failed = nil

			// A transaction that ended with its context has no rollback to do.
			if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
				failed = err
			}

			return join(failed, release())
		}

		return join(tx.Commit(), release())
	}

	if err := s.set(ctx, Tx(tx)); err != nil {
		return nil, nil, nil, join(err, done(err))
	}

	return tx, conn, done, nil
}

// join is errors.Join that returns a lone error as it is.
func join(err, other error) error {
	switch {
	case err == nil:
		return other
	case other == nil:
		return err
	}

	return errors.Join(err, other)
}

// again runs f, and once more for each open connection while the statement is stale,
// as DB does: the transaction that failed was f's own.
func (s setting) again(f func() error) error {
	err := f()

	if s.db == nil {
		return err
	}

	for range (dbExecutor{db: s.db}).reruns(err) {
		if err = f(); !Stale(err) {
			break
		}
	}

	return err
}

func (s setting) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (result sql.Result, err error) {
	err = s.again(func() error {
		tx, _, done, err := s.begin(ctx)
		if err != nil {
			return err
		}

		result, err = tx.ExecContext(ctx, query, args...)

		return join(err, done(err))
	})
	if err != nil {
		return nil, err
	}

	return result, nil
}

func (s setting) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (rows Rows, err error) {
	err = s.again(func() error {
		tx, conn, done, err := s.begin(ctx)
		if err != nil {
			return err
		}

		read, ok, err := ReaderOf(s.db).InTx(ctx, conn, query, args)
		if !ok {
			read, err = tx.QueryContext(ctx, query, args...)
		}

		if err != nil {
			return join(err, done(err))
		}

		rows = &settingRows{Rows: read, done: done}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return rows, nil
}

// settingRows are the rows of a transaction of their own, which ends when they are
// closed. The statement may be a write that returns its rows, so an error of the
// commit is one of Close.
type settingRows struct {
	Rows
	done func(error) error
	once sync.Once
	err  error
}

func (r *settingRows) Close() error {
	r.once.Do(func() {
		err := r.Rows.Close()

		failed := err
		if failed == nil {
			failed = r.Err()
		}

		r.err = join(err, r.done(failed))
	})

	return r.err
}

// settingTx gives a transaction that began elsewhere its settings before the first
// statement ant runs in it.
type settingTx struct {
	Executor
	set  Setting
	mu   sync.Mutex
	done bool
}

// SettingTx returns to, an executor of one transaction, with set run first.
func SettingTx(to Executor, set Setting) Executor { return &settingTx{Executor: to, set: set} }

func (s *settingTx) ready(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.done {
		return nil
	}

	err := s.set(ctx, s.Executor)
	s.done = err == nil

	return err
}

func (s *settingTx) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	if err := s.ready(ctx); err != nil {
		return nil, err
	}

	return s.Executor.ExecContext(ctx, query, args...)
}

func (s *settingTx) QueryContext(ctx context.Context, query string, args ...any) (Rows, error) {
	if err := s.ready(ctx); err != nil {
		return nil, err
	}

	return s.Executor.QueryContext(ctx, query, args...)
}
