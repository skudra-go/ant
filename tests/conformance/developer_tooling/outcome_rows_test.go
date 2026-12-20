package developer_tooling

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// counts records each statement's SQL and the row count After was given.
type counts struct {
	mu     sync.Mutex
	seen   []counted
	refuse error
}

type counted struct {
	sql  string
	rows int64
	ok   bool
}

func (c *counts) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	return ctx, c.refuse
}

func (c *counts) After(_ context.Context, s *ant.Statement, o ant.Outcome) {
	c.mu.Lock()
	defer c.mu.Unlock()

	rows, ok := o.Rows()
	c.seen = append(c.seen, counted{s.SQL, rows, ok})
}

func (c *counts) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.seen = nil
}

func (c *counts) all() []counted {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]counted{}, c.seen...)
}

func openCounted(
	t *testing.T,
	target testdb.Target,
	interceptors ...ant.Interceptor,
) *fixture.AppDB {
	t.Helper()

	options := []ant.Option{}

	for _, i := range interceptors {
		options = append(options, ant.WithInterceptor(i))
	}

	app, err := ant.Open[fixture.AppDB](t.Context(), target.Dialect, target.DSN, options...)
	require.NoError(t, err)
	t.Cleanup(func() { app.Close() })

	return app
}

// The INSERTs of an InsertMany count the rows they wrote on every database:
// with RETURNING or OUTPUT the rows are read back, and on MySQL, which inserts
// one row per statement, the driver reports them (#598).
func TestConformanceOutcomeRowsOfInsertMany(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		seen := &counts{}
		app := openCounted(t, target, seen)

		users := []*fixture.User{
			{Name: "ana", Email: "ana@example.com"},
			{Name: "ben", Email: "ben@example.com"},
			{Name: "cy", Email: "cy@example.com"},
		}
		inserted, err := app.Users.InsertMany(ctx, users)
		require.NoError(t, err)
		require.EqualValues(t, 3, inserted)

		var written int64

		for _, c := range seen.all() {
			if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(c.sql)), "INSERT") {
				continue
			}

			require.True(t, c.ok, c.sql)

			written += c.rows
		}

		require.EqualValues(t, 3, written)
	})
}

// Only INSERT, UPDATE, DELETE and MERGE report affected rows. SQLite repeats
// the count of its last write after CREATE TABLE, and PostgreSQL counts a
// SELECT run with Exec (#598).
func TestConformanceOutcomeRowsOnlyForWrites(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		seen := &counts{}
		app := openCounted(t, target, seen)
		fixture.SeedUsers(t, app, "alice", 30, "bob", 25)

		_, err := app.Users.AllRows().Update(ctx, ant.Set(&fixture.Users.Age, 60))
		require.NoError(t, err)

		seen.reset()

		_, err = ant.Raw[any](app, `CREATE TABLE outcome_rows (x INT)`).Exec(ctx)
		require.NoError(t, err)

		_, err = ant.Raw[any](app, `SELECT name FROM users`).Exec(ctx)
		require.NoError(t, err)

		statements := seen.all()
		require.Len(t, statements, 2)

		for _, c := range statements {
			require.False(t, c.ok, c.sql)
		}
	})
}

// A statement an interceptor refuses has no count for the interceptors before
// it.
func TestConformanceOutcomeRowsOfARefusedStatement(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		first := &counts{}
		refuser := &counts{refuse: errors.New("read-only mode")}
		app := openCounted(t, target, first, refuser)

		_, err := app.Users.All(t.Context())
		require.ErrorContains(t, err, "read-only mode")

		statements := first.all()
		require.Len(t, statements, 1)
		require.False(t, statements[0].ok)
	})
}
