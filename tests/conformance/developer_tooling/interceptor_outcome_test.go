package developer_tooling

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// outcomes records each statement's SQL and the error After was given.
type outcomes struct {
	mu   sync.Mutex
	seen []outcome
}

type outcome struct {
	sql string
	err error
}

func (o *outcomes) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	return ctx, nil
}

func (o *outcomes) After(_ context.Context, s *ant.Statement, out ant.Outcome) {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.seen = append(o.seen, outcome{s.SQL, out.Err})
}

// failedInserts counts the INSERT statements After was told failed, and all
// After calls.
func (o *outcomes) failedInserts() (failed, all int) {
	o.mu.Lock()
	defer o.mu.Unlock()

	for _, s := range o.seen {
		if strings.HasPrefix(strings.TrimSpace(strings.ToUpper(s.sql)), "INSERT") && s.err != nil {
			failed++
		}
	}

	return failed, len(o.seen)
}

// A failed insert reaches the interceptors as a failure on every database:
// MariaDB's RETURNING and SQL Server's OUTPUT report it while the rows are
// read, after After had already been told it succeeded (#423).
func TestConformanceInterceptorSeesAFailedInsert(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		seen := &outcomes{}

		app, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithTracking(true),
			ant.WithInterceptor(seen),
		)
		require.NoError(t, err)
		t.Cleanup(func() { app.Close() })

		require.NoError(
			t,
			app.Users.Insert(ctx, &fixture.User{Name: "ana", Email: "ana@example.com"}),
		)

		err = app.Users.Insert(ctx, &fixture.User{Name: "ana", Email: "ana@example.com"})
		require.True(t, ant.IsUniqueViolation(err), "%v", err)

		failed, _ := seen.failedInserts()
		require.Equal(t, 1, failed, "Insert")

		_, err = app.Users.InsertMany(ctx, []*fixture.User{{Name: "ana", Email: "ana@example.com"}})
		require.Error(t, err)

		failed, _ = seen.failedInserts()
		require.Equal(t, 2, failed, "InsertMany")

		s := ant.Session(app)
		require.NoError(t, ant.Add(ctx, s, &fixture.User{Name: "ana", Email: "ana@example.com"}))
		require.Error(t, s.SaveChanges(ctx))

		failed, _ = seen.failedInserts()
		require.Equal(t, 3, failed, "SaveChanges")

		// Every statement is reported once: a read that succeeds too.
		_, before := seen.failedInserts()
		_, err = app.Users.All(ctx)
		require.NoError(t, err)

		_, after := seen.failedInserts()
		require.Equal(t, before+1, after)
	})
}

// PostgreSQL reports an error on a later row while the rows are read, which
// reaches After too (#423).
func TestConformanceInterceptorSeesALateRowError(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		seen := &outcomes{}

		app, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithInterceptor(seen),
		)
		require.NoError(t, err)
		t.Cleanup(func() { app.Close() })

		_, err = ant.Raw[int](app, "SELECT 1/(n-3) AS v FROM generate_series(1,5) n").All(ctx)
		require.ErrorContains(t, err, "division by zero")

		seen.mu.Lock()
		defer seen.mu.Unlock()

		require.Len(t, seen.seen, 1)
		require.Error(t, seen.seen[0].err)
	})
}
