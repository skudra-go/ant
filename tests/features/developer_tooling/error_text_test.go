package developer_tooling

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// A unique-violation driver message quotes the conflicting value on MySQL,
// MariaDB and SQL Server. The default logger must keep that value out even
// though the statement failed (#424).
//
// The conflict is raised by an UPDATE rather than an INSERT: on MariaDB and SQL
// Server an INSERT ... RETURNING/OUTPUT duplicate can surface while rows are
// read, which #423 covers and which the logging interceptor does not yet see as
// a failed statement on main. An UPDATE fails at Exec on every dialect, so this
// test is valid across the whole dialect matrix. PostgreSQL and SQLite keep the
// value out of the one-line error anyway.
func TestFailedStatementErrorTextDoesNotLeakValues(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		secret := "dup-secret@example.com"

		var logs bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logs, nil))
		db := fixture.Open[fixture.AppDB](t, target, ant.WithLogger(logger))

		first := &fixture.User{Name: "a", Email: secret, Age: 1}
		second := &fixture.User{Name: "b", Email: "other@example.com", Age: 2}

		require.NoError(t, db.Users.Insert(ctx, first))
		require.NoError(t, db.Users.Insert(ctx, second))

		_, err := db.Users.Where(ant.Eq(&Users.ID, second.ID)).
			Update(ctx, ant.Set(&Users.Email, secret))
		require.Error(t, err)

		out := logs.String()
		require.Contains(t, out, "level=ERROR")

		require.NotContains(
			t,
			out,
			secret,
			"the driver error text must not carry the bound value to the log",
		)
	})
}

// A field pointer that is not from a probe compiles, so ant reports it when the
// query runs. The error says which function got it, what it got, and what to
// pass instead, in the query's model:
//
//	ant: pointer is not a field of a probe from ant.Fields: ant.Gt got a *int;
//	pass a field of a probe from ant.Fields[User](), not a field of a local
//	variable or a copy
//
// errors.Is(err, ant.ErrNotProbe) matches it, as it matches every probe
// mistake's sentinel: ErrWrongModel, ErrNotColumn, ErrNotRelation, ErrKeyType.
func TestNonProbeErrorSaysWhatToPass(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		var u fixture.User

		//antvet:ignore a field of a local variable, on purpose: the example shows the error
		_, err := db.Users.Where(ant.Gt(&u.Age, 18)).All(t.Context())

		require.ErrorIs(t, err, ant.ErrNotProbe)

		require.EqualError(
			t,
			err,
			"ant: pointer is not a field of a probe from ant.Fields: ant.Gt got a *int; "+
				"pass a field of a probe from ant.Fields[User](), "+
				"not a field of a local variable or a copy",
		)
	})
}
