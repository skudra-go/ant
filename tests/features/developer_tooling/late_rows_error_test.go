package developer_tooling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// requireOutcomeErr asserts that at least one interceptor After outcome for the
// reset statement carried a non-nil error. The late-row bug (#423) fired
// After with Err == nil before the rows were read, even though the statement
// later failed.
func requireOutcomeErr(t *testing.T, rec *recorder) {
	t.Helper()

	for _, o := range rec.done {
		if o.Err != nil {
			return
		}
	}

	t.Fatalf("interceptor After saw no error outcome; outcomes=%+v", rec.done)
}

// A failure raised while rows are read must reach After as Outcome.Err even
// though QueryContext already returned rows. A scan conversion failure is the
// dialect-independent case; the PostgreSQL division error arrives with a later
// row and is the driver-level shape the audit reported.
func TestInterceptorReportsErrorsArrivingDuringRows(t *testing.T) {
	testdb.ForOnly(t, nil, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		rec := &recorder{}
		db := fixture.Open[fixture.AppDB](t, target, ant.WithInterceptor(rec))

		t.Run("scan failure", func(t *testing.T) {
			rec.reset()

			_, err := ant.Raw[int](db, `SELECT 'not-an-int'`).All(ctx)
			require.Error(t, err)
			requireOutcomeErr(t, rec)
		})

		if target.Name == "postgres" {
			t.Run("error on a later row", func(t *testing.T) {
				rec.reset()

				_, err := ant.Raw[int](
					db,
					`SELECT 1/(n-3) AS v FROM generate_series(1,5) AS n`,
				).All(ctx)
				require.Error(t, err)
				requireOutcomeErr(t, rec)
			})
		}
	})
}

// An insert whose duplicate-key error is reported while the RETURNING/OUTPUT
// rows are read (MariaDB and SQL Server) must still reach After. On the other
// dialects the same error is returned from Exec/QueryContext directly and is
// already reported; this guards the shared outcome contract everywhere.
func TestInterceptorReportsLateWriteError(t *testing.T) {
	testdb.ForOnly(t, nil, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		rec := &recorder{}
		db := fixture.Open[fixture.AppDB](t, target, ant.WithInterceptor(rec))

		require.NoError(t, db.Users.Insert(
			ctx,
			&fixture.User{Name: "dup", Email: "dup@example.com"},
		))

		rec.reset()

		err := db.Users.Insert(ctx, &fixture.User{Name: "dup2", Email: "dup@example.com"})
		require.Error(t, err)
		requireOutcomeErr(t, rec)
	})
}
