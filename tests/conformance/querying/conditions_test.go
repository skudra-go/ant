package querying

import (
	"time"

	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceConditions(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		found, err := app.Users.Where(ant.ILike(&fixture.Users.Name, "ALI%")).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"alice"}, fixture.Names(found), "ILIKE")

		found, err = app.Users.Where(ant.Between(&fixture.Users.Age, 26, 34)).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"alice"}, fixture.Names(found))

		found, err = app.Users.Where(ant.InTuples(
			[]ant.FieldRef{ant.F(&fixture.Users.Name), ant.F(&fixture.Users.Age)},
			[]any{"alice", 30},
			[]any{"bob", 99},
		)).
			All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"alice"}, fixture.Names(found), "multi-column IN")

		exists, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "bob")).Exists(ctx)
		require.NoError(t, err)
		require.True(t, exists)

		exists, err = app.Users.Where(ant.Eq(&fixture.Users.Name, "nobody")).Exists(ctx)
		require.NoError(t, err)
		require.False(t, exists)
	})
}

// ant.Gt takes a time.Time: time satisfies ant.Ordered.
func TestOrderedAcceptsTime(t *testing.T) {
	_ = ant.Gt(&fixture.Users.CreatedAt, time.Now())
}
