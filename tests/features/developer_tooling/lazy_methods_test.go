package developer_tooling

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// userList is what a function that lists users needs, and no more.
type userList interface {
	All(ctx context.Context) ([]*fixture.User, error)
}

// A method of Table has a type parameter, so that only the packages that call it compile
// it (decision 355). Go infers it in a call. A method used as a value needs it written
// out, or the type of the variable to infer it from, and an interface takes a query. The
// methods of Query are ordinary, and work as values anywhere.
func TestTableMethodsAsValues(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		ctx := t.Context()

		require.NoError(
			t,
			db.Users.Insert(ctx, &fixture.User{Name: "Ann", Email: "ann@x.co", Age: 30}),
		)

		t.Run("written out", func(t *testing.T) {
			all := db.Users.All[context.Context]

			users, err := all(ctx)
			require.NoError(t, err)
			require.Len(t, users, 1)
		})

		t.Run("inferred from the variable", func(t *testing.T) {
			var count func(context.Context) (int64, error) = db.Users.Count

			n, err := count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})

		t.Run("a query's methods", func(t *testing.T) {
			adults := db.Users.Where(ant.Gte(&fixture.Users.Age, 18))

			for _, count := range []func(context.Context) (int64, error){
				adults.Count,
				adults.Where(ant.IsNull(&fixture.Users.Bio)).Count,
			} {
				n, err := count(ctx)
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
			}

			users, err := adults.When(true, (*ant.Query[fixture.User]).Distinct).All(ctx)
			require.NoError(t, err)
			require.Len(t, users, 1)
		})

		t.Run("a query behind an interface", func(t *testing.T) {
			var list userList = db.Users.Query()

			users, err := list.All(ctx)
			require.NoError(t, err)
			require.Len(t, users, 1)
		})

		t.Run("a type parameter that is never written", func(t *testing.T) {
			users, err := db.Users.AllRows().All(ctx)
			require.NoError(t, err)
			require.Len(t, users, 1)
		})
	})
}

var _ userList = (*ant.Query[fixture.User])(nil)
