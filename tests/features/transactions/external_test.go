package transactions

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// UseTx joins a transaction started elsewhere, such as by other libraries. The
// caller decides how it ends.
func TestUseTx(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		ctx := t.Context()
		tx, err := db.DB().BeginTx(ctx, nil)
		require.NoError(t, err)
		bound, err := ant.UseTx(db, tx)
		require.NoError(t, err)

		require.NoError(
			t,
			bound.Users.Insert(ctx, &fixture.User{Name: "Temp", Email: "temp@example.com"}),
		)

		require.NoError(t, tx.Rollback())

		count, err := db.Users.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, count)
	})
}

// signups holds the application's context, as a repository built at startup does.
type signups struct{ db *fixture.AppDB }

func (s signups) add(ctx context.Context, user *fixture.User) error {
	return s.db.Users.Insert(ctx, user)
}

// Code that holds db joins a transaction started elsewhere through its ctx: bind a
// context to the transaction with UseTx, and the ctx to that with InTx.
func TestUseTxForCodeThatHoldsDB(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		ctx := t.Context()
		users := signups{db}

		tx, err := db.DB().BeginTx(ctx, nil)
		require.NoError(t, err)

		defer tx.Rollback()

		bound, err := ant.UseTx(db, tx)
		require.NoError(t, err)

		inTx := ant.InTx(ctx, bound)
		require.NoError(
			t,
			users.add(inTx, &fixture.User{Name: "Temp", Email: "temp@example.com"}),
		)

		// The transaction sees the row through db too.
		count, err := db.Users.Count(inTx)
		require.NoError(t, err)
		require.EqualValues(t, 1, count)

		require.NoError(t, tx.Rollback())

		count, err = db.Users.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, count)
	})
}

// A framework may hand libraries its transaction as a handle that runs
// statements, not as a *sql.Tx. UseExecutor joins it the same way (#370).
type frameworkTx struct{ tx *sql.Tx }

func (f frameworkTx) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	return f.tx.ExecContext(ctx, query, args...)
}

func (f frameworkTx) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (*sql.Rows, error) {
	return f.tx.QueryContext(ctx, query, args...)
}

func TestUseExecutor(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		ctx := t.Context()
		tx, err := db.DB().BeginTx(ctx, nil)
		require.NoError(t, err)

		// In a framework, this is its transaction callback's handle.
		bound, err := ant.UseExecutor(db, frameworkTx{tx})
		require.NoError(t, err)

		require.NoError(
			t,
			bound.Users.Insert(ctx, &fixture.User{Name: "Temp", Email: "temp@example.com"}),
		)

		require.NoError(t, tx.Rollback())

		count, err := db.Users.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, count)
	})
}

// A second context type can join the same transaction, which is how two parts of
// a program with different contexts commit together.
type OtherDB struct {
	ant.Context
	Posts ant.Table[fixture.Post]
}

func TestShareATransaction(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[fixture.AppDB](t, target)
		other := fixture.Open[OtherDB](t, target)
		alice, _, _ := fixture.Seed(t, db)

		err := db.Tx(ctx, func(tx *fixture.AppDB) error {
			shared := ant.CurrentTx(tx)
			require.NotNil(t, shared)
			joined, err := ant.UseTx(other, shared)
			require.NoError(t, err)

			require.NoError(
				t,
				joined.Posts.Insert(ctx, &fixture.Post{UserID: alice.ID, Title: "together"}),
			)

			return ant.ErrNotFound // rolls back both
		})
		require.ErrorIs(t, err, ant.ErrNotFound)
		count, err := other.Posts.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, count)

		t.Run("outside a transaction there is none", func(t *testing.T) {
			require.Nil(t, ant.CurrentTx(db))
		})
	})
}

// UseConn keeps everything on one connection, for a session setting or lock.
func TestUseConn(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		db := fixture.Open[fixture.AppDB](t, target)
		ctx := t.Context()
		conn, err := db.DB().Conn(ctx)
		require.NoError(t, err)

		defer conn.Close()

		bound, err := ant.UseConn(db, conn)
		require.NoError(t, err)

		session := sessionValue[target.Name]

		for _, statement := range session.set {
			_, err = ant.Raw[any](bound, statement).Exec(ctx)
			require.NoError(t, err)
		}

		name, err := ant.Raw[string](bound, session.get).First(ctx)
		require.NoError(t, err)
		require.Equal(t, "ant-test", *name)

		t.Run("transactions stay on it", func(t *testing.T) {
			require.NoError(t, bound.Tx(ctx, func(tx *fixture.AppDB) error {
				name, err := ant.Raw[string](tx, session.get).First(ctx)
				require.NoError(t, err)
				require.Equal(t, "ant-test", *name)

				return nil
			}))
		})

		for _, statement := range session.reset {
			_, err = ant.Raw[any](bound, statement).Exec(ctx)
			require.NoError(t, err)
		}
	})
}

// sessionValue is, for each database, how to keep a value in the session: the
// statements that set it, the query that reads it back, and what clears it.
var sessionValue = map[string]sessionSetting{
	"postgres": {
		set:   []string{"SET application_name = 'ant-test'"},
		get:   "SHOW application_name",
		reset: []string{"RESET application_name"},
	},
	"mysql":   mysqlSession,
	"mariadb": mysqlSession,
	"sqlite": {
		set: []string{
			"CREATE TEMP TABLE ant_session (name TEXT)",
			"INSERT INTO ant_session VALUES ('ant-test')",
		},
		get:   "SELECT name FROM ant_session",
		reset: []string{"DROP TABLE ant_session"},
	},
	"sqlserver": {
		set:   []string{"EXEC sp_set_session_context N'ant_name', N'ant-test'"},
		get:   "SELECT CAST(SESSION_CONTEXT(N'ant_name') AS nvarchar(50))",
		reset: []string{"EXEC sp_set_session_context N'ant_name', NULL"},
	},
}

type sessionSetting struct {
	set   []string
	get   string
	reset []string
}

var mysqlSession = sessionSetting{
	set:   []string{"SET @ant_name = 'ant-test'"},
	get:   "SELECT @ant_name",
	reset: []string{"SET @ant_name = NULL"},
}
