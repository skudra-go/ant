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

// adults has one query behind an ordinary method, which an interface can ask for.
type adults struct{ db *fixture.AppDB }

func (a adults) All(ctx context.Context) ([]*fixture.User, error) {
	return a.db.Users.Where(ant.Gte(&fixture.Users.Age, 18)).All(ctx)
}

var _ userList = adults{}

// A method of Table or Query has a type parameter, so that only the packages that call it
// compile it (decisions 355 and 373). Go infers it in a call, also of a query kept in a
// variable. A method used as a value needs it written out, or the type of the variable to
// infer it from, and an interface takes a small type with an ordinary method.
func TestLazyMethodsAsValues(t *testing.T) {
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

		t.Run("a query kept in a variable", func(t *testing.T) {
			q := db.Users.Where(ant.Gte(&fixture.Users.Age, 18))

			if minimum := 65; minimum > 0 {
				q = q.Where(ant.Lt(&fixture.Users.Age, minimum))
			}

			n, err := q.Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			users, err := q.Limit(10).All(ctx)
			require.NoError(t, err)
			require.Len(t, users, 1)
		})

		t.Run("a query's method as a value", func(t *testing.T) {
			q := db.Users.Where(ant.Gte(&fixture.Users.Age, 18))

			var count func(context.Context) (int64, error) = q.Count

			n, err := count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			users, err := q.All[context.Context](ctx)
			require.NoError(t, err)
			require.Len(t, users, 1)
		})

		t.Run("a query behind an interface", func(t *testing.T) {
			var list userList = adults{db}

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
