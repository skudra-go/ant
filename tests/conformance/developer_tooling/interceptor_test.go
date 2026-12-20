package developer_tooling

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// stage is an interceptor that logs its Before and After under its name, and
// refuses every statement when refusal is set.
type stage struct {
	name    string
	log     *[]string
	refusal error
}

func (s stage) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	*s.log = append(*s.log, "before "+s.name)

	return ctx, s.refusal
}

func (s stage) After(context.Context, *ant.Statement, ant.Outcome) {
	*s.log = append(*s.log, "after "+s.name)
}

// When an interceptor refuses a statement, the interceptors before it get After
// in reverse order, as when the statement runs, so nested spans close inner
// first (#560).
func TestInterceptorRefusalRunsAfterInReverse(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		refused := errors.New("refused")

		var log []string

		db, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithInterceptor(stage{name: "A", log: &log}),
			ant.WithInterceptor(stage{name: "B", log: &log}),
			ant.WithInterceptor(stage{name: "C", log: &log, refusal: refused}),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		_, err = db.Users.Count(ctx)
		require.ErrorIs(t, err, refused)

		require.Equal(
			t,
			[]string{"before A", "before B", "before C", "after B", "after A"},
			log,
		)
	})
}
