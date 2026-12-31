package developer_tooling

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	_ "github.com/skudra-go/ant/dialect/mysql"
	_ "github.com/skudra-go/ant/dialect/postgres"
	_ "github.com/skudra-go/ant/dialect/sqlite"
	_ "github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/migrate"
)

// refused is an app's own error, with a code of its own.
type refused struct{ code int }

func (e refused) Error() string { return fmt.Sprintf("payment refused (%d)", e.code) }
func (e refused) Code() int     { return e.code }

// slow is an app's own error with the methods of net.Error.
type slow struct{}

func (slow) Error() string   { return "still thinking" }
func (slow) Timeout() bool   { return true }
func (slow) Temporary() bool { return true }

// The error of a transaction's callback is the app's own, and its code is not one
// of SQLite's, which every dialect being imported once made it: 5 was "busy", so a
// callback that charged a card and returned it was run again.
func TestAnAppsErrorIsNotADrivers(t *testing.T) {
	_, notThere := os.Open("no such file")
	_, _, notAnAddress := net.ParseCIDR("10.0.0")

	foreign := map[string]error{
		"net.Error":      slow{},
		"a missing file": notThere,
		"not an address": notAnAddress,
		"half a body":    fmt.Errorf("decode request: %w", io.ErrUnexpectedEOF),
		"a file's error": fs.ErrPermission,
		"a pointer's":    &refused{5},
	}

	for _, code := range []int{1, 5, 261, 275, 517, 773, 787, 1299, 1555, 2067} {
		foreign[fmt.Sprintf("code %d", code)] = refused{code}
	}

	for name, err := range foreign {
		for how, err := range map[string]error{
			"bare":    err,
			"wrapped": fmt.Errorf("charge: %w", err),
			"joined":  errors.Join(errors.New("charge"), err),
		} {
			t.Run(name+"/"+how, func(t *testing.T) {
				require.Equal(t, ant.KindInternal, ant.KindOf(err))
				require.Empty(t, ant.SQLState(err))
				require.Empty(t, ant.ConstraintName(err))
				require.Nil(t, ant.ConstraintColumns(err))
				require.False(t, ant.IsRetryable(err))
			})
		}
	}
}

func TestTxRunsOnceWhenTheAppRefuses(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		type DB struct{ ant.Context }

		db, err := ant.Wrap[DB](target.Dialect, target.DB)
		require.NoError(t, err)

		for _, reason := range []error{
			refused{5},
			fmt.Errorf("charge: %w", refused{517}),
			errors.Join(refused{261}, slow{}),
		} {
			runs := 0
			err = db.Tx(
				t.Context(),
				func(tx *DB) error {
					runs++

					return reason
				},
				ant.Attempts(3),
			)
			require.ErrorIs(t, err, reason)
			require.Equal(t, 1, runs, "%v", reason)
		}
	})
}

// otherDriverError is the error of a driver ant doesn't know.
type otherDriverError struct{ number string }

func (e *otherDriverError) Error() string { return "other driver: error " + e.number }

func init() {
	dialect.RegisterErrors(func(err error) string {
		if e, ok := errors.AsType[*otherDriverError](err); ok {
			return strings.TrimPrefix(e.number, "X")
		}

		return ""
	})

	dialect.RegisterViolations(func(err error) (dialect.Violation, bool) {
		e, ok := errors.AsType[*otherDriverError](err)

		return dialect.Violation{Name: "the_name"}, ok && e.number == "X23505"
	})
}

// other opens the target through a driver whose errors ant can't read: they hold a
// number of their own, and nothing of the error the real driver gave.
func other(t *testing.T, target testdb.Target) *sql.DB {
	t.Helper()

	db := sql.OpenDB(otherConnector{target.DB.Driver(), target.DSN})

	t.Cleanup(func() { db.Close() })

	return db
}

type otherConnector struct {
	driver driver.Driver
	dsn    string
}

// Driver is no driver ant knows, as that of a wrapper isn't.
func (c otherConnector) Driver() driver.Driver { return otherDriver{} }

type otherDriver struct{}

func (otherDriver) Open(string) (driver.Conn, error) { return nil, driver.ErrBadConn }

func (c otherConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.driver.Open(c.dsn)

	return otherConn{conn}, err
}

type otherConn struct{ driver.Conn }

func hide(err error) error {
	if err == nil || errors.Is(err, driver.ErrSkip) {
		return err
	}

	return &otherDriverError{"X" + dialect.StateOf(err)}
}

// QueryContext and ExecContext pass a driver without them on to PrepareContext.
func (c otherConn) QueryContext(
	ctx context.Context,
	query string,
	args []driver.NamedValue,
) (driver.Rows, error) {
	q, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}

	rows, err := q.QueryContext(ctx, query, args)

	return hiding(rows), hide(err)
}

func (c otherConn) ExecContext(
	ctx context.Context,
	query string,
	args []driver.NamedValue,
) (driver.Result, error) {
	e, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}

	result, err := e.ExecContext(ctx, query, args)

	return result, hide(err)
}

func (c otherConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	stmt, err := c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)

	return otherStmt{stmt}, hide(err)
}

type otherStmt struct{ driver.Stmt }

func (s otherStmt) QueryContext(
	ctx context.Context,
	args []driver.NamedValue,
) (driver.Rows, error) {
	rows, err := s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)

	return hiding(rows), hide(err)
}

func (s otherStmt) ExecContext(
	ctx context.Context,
	args []driver.NamedValue,
) (driver.Result, error) {
	result, err := s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)

	return result, hide(err)
}

// otherRows are rows that end in an error, as those of MariaDB's RETURNING and of
// SQL Server's OUTPUT do for a row that breaks a constraint.
type otherRows struct{ driver.Rows }

func hiding(rows driver.Rows) driver.Rows {
	if rows == nil {
		return nil
	}

	return otherRows{rows}
}

func (r otherRows) Next(dest []driver.Value) error {
	err := r.Rows.Next(dest)
	if errors.Is(err, io.EOF) {
		return err
	}

	return hide(err)
}

func (c otherConn) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, options)
}

func (c otherConn) CheckNamedValue(value *driver.NamedValue) error {
	if checker, ok := c.Conn.(driver.NamedValueChecker); ok {
		return checker.CheckNamedValue(value)
	}

	return driver.ErrSkip
}

// What an app registers for a driver ant doesn't know holds in every place that
// asks what an error is, down to the migrate engine, which must tell a history
// table that isn't there from a database that failed.
func TestAnAppTeachesAntADriver(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		type Handle struct {
			ID   int64
			Name string `ant:"unique"`
		}

		type DB struct {
			ant.Context
			Handles ant.Table[Handle]
		}

		ctx := t.Context()
		files := fstest.MapFS{"versions/0001_start.sql": {Data: []byte("SELECT 1;")}}

		db, err := ant.Wrap[DB](target.Dialect, other(t, target))
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))
		require.NoError(t, db.Handles.Insert(ctx, &Handle{Name: "ann"}))

		duplicate := db.Handles.Insert(ctx, &Handle{Name: "ann"})
		require.Error(t, duplicate)

		require.True(t, ant.IsUniqueViolation(duplicate), "%v", duplicate)
		require.Equal(t, ant.KindConflict, ant.KindOf(duplicate))
		require.Equal(t, "the_name", ant.ConstraintName(duplicate))

		states, err := migrate.Status(ctx, db, migrate.Config{FS: files})
		require.NoError(t, err)
		require.Len(t, states, 1)
		require.NoError(t, migrate.Up(ctx, db, migrate.Config{FS: files}))

		runs := 0
		err = db.Tx(
			ctx,
			func(tx *DB) error {
				runs++

				if runs < 3 {
					return fmt.Errorf("a deadlock: %w", &otherDriverError{"X40P01"})
				}

				return nil
			},
			ant.Attempts(3),
		)
		require.NoError(t, err)
		require.Equal(t, 3, runs)
	})
}

// louder is an error of a driver ant knows, whose code an app reads its own way.
type louder struct{ fakeState }

// An app's function is asked before ant's own, and before the method the error has.
func TestTheLastRegisteredReaderIsAskedFirst(t *testing.T) {
	err := fmt.Errorf("run: %w", louder{fakeState{"23000"}})
	require.Equal(t, "23000", ant.SQLState(err))

	dialect.RegisterErrors(func(err error) string {
		if _, ok := errors.AsType[louder](err); ok {
			return "23000"
		}

		return ""
	})

	dialect.RegisterErrors(func(err error) string {
		if _, ok := errors.AsType[louder](err); ok {
			return "23505"
		}

		return ""
	})

	require.True(t, ant.IsUniqueViolation(err))
	require.Equal(t, "23503", ant.SQLState(fakeState{"23503"}))
}

// A driver's error that says nothing does not end the search.
func TestAnErrorWithoutACodeIsPassedOver(t *testing.T) {
	err := errors.Join(fakeState{""}, fmt.Errorf("run: %w", fakeState{"23505"}))

	require.True(t, ant.IsUniqueViolation(err))
}
