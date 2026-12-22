package pgxext_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/internal/pgfake"
)

// outcomes is an interceptor that keeps what each statement came to.
type outcomes struct {
	durations []time.Duration
	rows      []int64
	errs      []error
}

func (o *outcomes) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	return ctx, nil
}

func (o *outcomes) After(_ context.Context, _ *ant.Statement, out ant.Outcome) {
	n, _ := out.Rows()
	o.durations = append(o.durations, out.Duration)
	o.rows = append(o.rows, n)
	o.errs = append(o.errs, out.Err)
}

func open(t *testing.T, rows int, options ...ant.Option) (*people, *pgfake.Server) {
	t.Helper()

	result := peopleRows(rows)
	server := &pgfake.Server{
		Answer: func(query string) *pgfake.Result {
			if strings.HasPrefix(query, "SELECT") {
				return result
			}

			return nil
		},
	}

	db, err := ant.Wrap[people](
		postgres.Dialect,
		server.Open(t),
		options...,
	)
	require.NoError(t, err)

	return db, server
}

// A query in a transaction runs on its connection, between its BEGIN and COMMIT,
// and none runs once the transaction has ended.
func TestTransactionReadsThroughPgx(t *testing.T) {
	db, server := open(t, 3)
	db.DB().SetMaxOpenConns(1)

	ctx := t.Context()

	var kept *people

	require.NoError(t, db.Tx(ctx, func(tx *people) error {
		kept = tx

		for range 2 {
			all, err := tx.People.All(ctx)
			if err != nil {
				return err
			}

			require.Len(t, all, 3)
		}

		n := 0

		for _, err := range tx.People.Each(ctx) {
			if err != nil {
				return err
			}

			n++

			_, err = tx.People.All(ctx)
			require.ErrorIs(t, err, ant.ErrQueryInEach)
		}

		require.Equal(t, 3, n)

		return nil
	}))

	log := server.Log()
	require.Len(t, log, 5)
	require.Equal(t, "begin", log[0])
	require.Equal(t, "commit", log[4])

	_, err := kept.People.All(ctx)
	require.Error(t, err)
	require.Empty(t, server.Log())
	require.Zero(t, db.DB().Stats().InUse)
}

// Once the context a transaction began with has ended, its queries fail, and do
// not run outside it.
func TestTransactionWhoseContextEndedReadsNothing(t *testing.T) {
	db, server := open(t, 1)
	ctx, cancel := context.WithCancel(t.Context())

	stop := errors.New("stop")

	err := db.Tx(ctx, func(tx *people) error {
		cancel()

		require.Eventually(
			t,
			func() bool {
				return db.DB().Stats().InUse == 0
			},
			5*time.Second,
			time.Millisecond,
		)

		server.Log()

		_, err := tx.People.All(context.WithoutCancel(ctx))
		require.Error(t, err)
		require.Empty(t, server.Log())

		return stop
	})
	require.ErrorIs(t, err, stop)
}

// Duration ends at the first row, though every row has been read by then, and
// Rows counts the rows the caller took.
func TestInterceptorsSeeAReadThroughPgx(t *testing.T) {
	seen := &outcomes{}
	db, _ := open(t, 1000, ant.WithInterceptor(seen))

	start := time.Now()

	all, err := db.People.All(t.Context())
	took := time.Since(start)

	require.NoError(t, err)
	require.Len(t, all, 1000)
	require.Equal(t, []int64{1000}, seen.rows)
	require.Equal(t, []error{nil}, seen.errs)
	require.Positive(t, seen.durations[0])
	require.LessOrEqual(t, seen.durations[0], took)
}
