package developer_tooling

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// pairedRecorder records each After outcome together with the statement SQL it
// belongs to, so an assertion can name the failing statement rather than accept
// any earlier error.
type pairedRecorder struct {
	mu       sync.Mutex
	outcomes []pairedOutcome
}

type pairedOutcome struct {
	sql string
	err error
}

func (r *pairedRecorder) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	return ctx, nil
}

func (r *pairedRecorder) After(_ context.Context, s *ant.Statement, o ant.Outcome) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.outcomes = append(r.outcomes, pairedOutcome{sql: s.SQL, err: o.Err})
}

func (r *pairedRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.outcomes = nil
}

// sawInsertError reports whether an INSERT into users finished with an error.
func (r *pairedRecorder) sawInsertError() bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, o := range r.outcomes {
		sql := strings.ToLower(o.sql)
		if o.err != nil && strings.Contains(sql, "insert into") && strings.Contains(sql, "users") {
			return true
		}
	}

	return false
}

// Every write reach must finalize its interceptor outcome with the failure, not
// only the single-row Table.Insert the main late-write test exercises:
// InsertMany, the tracker's SaveChanges, and an insert inside a transaction all
// route through the observing executor (#423 review, M1).
func TestInterceptorReportsErrorsOnWriteReaches(t *testing.T) {
	testdb.ForOnly(t, nil, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		rec := &pairedRecorder{}
		db := fixture.Open[fixture.AppDB](
			t, target, ant.WithInterceptor(rec), ant.WithTracking(true),
		)

		require.NoError(t, db.Users.Insert(ctx, &fixture.User{
			Name:  "seed",
			Email: "taken@example.com",
		}))

		t.Run("InsertMany", func(t *testing.T) {
			rec.reset()

			_, err := db.Users.InsertMany(ctx, []*fixture.User{
				{Name: "m1", Email: "m1@example.com"},
				{Name: "m2", Email: "taken@example.com"},
			})
			require.Error(t, err)

			require.True(
				t,
				rec.sawInsertError(),
				"InsertMany error did not reach the INSERT outcome",
			)
		})

		t.Run("AddSaveChanges", func(t *testing.T) {
			rec.reset()

			require.NoError(t, ant.Add(ctx, db, &fixture.User{Name: "a1", Email: "a1@example.com"}))

			require.NoError(
				t,
				ant.Add(ctx, db, &fixture.User{Name: "a2", Email: "taken@example.com"}),
			)

			err := db.SaveChanges(ctx)
			require.Error(t, err)

			require.True(
				t,
				rec.sawInsertError(),
				"SaveChanges error did not reach the INSERT outcome",
			)
		})

		t.Run("TxInsert", func(t *testing.T) {
			rec.reset()

			err := db.Tx(ctx, func(tx *fixture.AppDB) error {
				return tx.Users.Insert(ctx, &fixture.User{Name: "tx1", Email: "taken@example.com"})
			})
			require.Error(t, err)

			require.True(
				t,
				rec.sawInsertError(),
				"transaction Insert error did not reach the INSERT outcome",
			)
		})
	})
}
