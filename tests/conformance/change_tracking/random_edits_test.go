package change_tracking

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// shadow is what a user should hold, kept apart from the tracker.
type shadow struct {
	name string
	age  int
}

// retryable is an error Attempts retries, as a serialization failure is.
type retryable struct{}

func (retryable) Error() string    { return "serialization failure" }
func (retryable) SQLState() string { return "40001" }

var errRolledBack = errors.New("rolled back on purpose")

// A tracked session takes random sequences of edits: adds, field changes,
// removes, saves, transactions that roll back, and Attempts that retry. A
// model in memory says what each should leave, and after every save the
// database holds exactly what it says. Each seed is the same sequence on every
// run, so a failure is repeated by its seed.
func TestConformanceRandomEditsMatchAModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		for _, seed := range []uint64{1, 2, 3, 4} {
			t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
				for _, table := range []string{"posts", "users"} {
					_, err := target.DB.ExecContext(t.Context(), "DELETE FROM "+table)
					require.NoError(t, err)
				}

				walkEdits(t, fixture.OpenApp(t, target), seed)
			})
		}
	})
}

func walkEdits(t *testing.T, app *fixture.AppDB, seed uint64) {
	ctx := t.Context()
	r := rand.New(rand.NewPCG(seed, seed))
	s := ant.Session(app)

	// held are the users the session tracks and the model knows, in order.
	var held []*fixture.User

	want := map[*fixture.User]*shadow{}
	removed := map[*fixture.User]bool{}
	made := 0

	newUser := func() *fixture.User {
		made++

		return &fixture.User{
			Name:  fmt.Sprintf("u%d", made),
			Email: fmt.Sprintf("s%d-u%d@example.com", seed, made),
			Age:   r.IntN(90),
		}
	}

	live := func() []*fixture.User {
		var out []*fixture.User

		for _, u := range held {
			if !removed[u] {
				out = append(out, u)
			}
		}

		return out
	}

	pick := func() *fixture.User {
		users := live()
		if len(users) == 0 {
			return nil
		}

		return users[r.IntN(len(users))]
	}

	check := func(step int, op string) {
		t.Helper()

		var expect []string

		for _, u := range live() {
			w := want[u]
			require.Equal(t, w.age, u.Age, "step %d (%s): %s's age in memory", step, op, w.name)
			require.NotZero(t, u.ID, "step %d (%s): saved users have keys", step, op)
			expect = append(expect, fmt.Sprintf("%d %s %d", u.ID, w.name, w.age))
		}

		rows, err := app.Users.NoTracking().OrderBy(&fixture.Users.ID).All(ctx)
		require.NoError(t, err)

		got := make([]string, 0, len(rows))

		for _, u := range rows {
			got = append(got, fmt.Sprintf("%d %s %d", u.ID, u.Name, u.Age))
		}

		require.ElementsMatch(
			t,
			expect,
			got,
			"step %d (%s): the database against the model",
			step,
			op,
		)
	}

	for step := range 60 {
		op := ""

		switch r.IntN(8) {
		case 0, 1:
			op = "add"
			u := newUser()
			require.NoError(t, ant.Add(ctx, s, u))
			held = append(held, u)
			want[u] = &shadow{u.Name, u.Age}
		case 2, 3:
			op = "edit"

			if u := pick(); u != nil {
				u.Age = r.IntN(90)
				u.Name += "'"
				want[u].age, want[u].name = u.Age, u.Name
			}
		case 4:
			op = "remove"

			if u := pick(); u != nil {
				require.NoError(t, ant.Remove(ctx, s, u))
				removed[u] = true
			}
		case 5:
			// An edit and an add inside a transaction that rolls back: the add
			// is forgotten, and the edit to a user tracked before stays pending.
			op = "rollback"
			u := pick()
			added := newUser()

			err := s.Tx(ctx, func(tx *fixture.AppDB) error {
				if u != nil {
					u.Age++
				}

				if err := ant.Add(ctx, tx, added); err != nil {
					return err
				}

				if err := tx.SaveChanges(ctx); err != nil {
					return err
				}

				return errRolledBack
			})
			require.ErrorIs(t, err, errRolledBack)

			if u != nil {
				want[u].age++
			}
		case 6:
			// An edit in an attempt that is retried is made once (#149).
			op = "retry"
			u := pick()
			runs := 0

			err := s.Tx(
				ctx,
				func(tx *fixture.AppDB) error {
					runs++

					if u != nil {
						u.Age += 3
					}

					if err := tx.SaveChanges(ctx); err != nil {
						return err
					}

					if runs == 1 {
						return retryable{}
					}

					return nil
				},
				ant.Attempts(3),
			)
			require.NoError(t, err)

			if u != nil {
				want[u].age += 3
			}

			check(step, op)
		case 7:
			op = "save"

			require.NoError(t, s.SaveChanges(ctx))
			check(step, op)
		}
	}

	require.NoError(t, s.SaveChanges(ctx))
	check(60, "final save")
}
