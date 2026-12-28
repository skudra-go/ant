package writing

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// PutUser holds the fields a client sends to replace a user.
type PutUser struct {
	Name  string
	Email string
	Age   int
	Bio   *string
}

// Update writes a whole entity to the row with its key, as a PUT handler does. It
// needs no session, and no read first.
func TestUpdateEntity(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		alice, bob, carol := fixture.Seed(t, db)
		ctx := t.Context()

		t.Run("a request body replaces the row", func(t *testing.T) {
			var in PutUser

			body := `{"Name": "Alicia", "Email": "alicia@example.com", "Age": 31}`
			require.NoError(t, json.Unmarshal([]byte(body), &in))

			user := &fixture.User{
				Name:  in.Name,
				Email: in.Email,
				Age:   in.Age,
				Bio:   in.Bio,
			}
			user.ID = alice.ID // from the path, not the body
			require.NoError(t, db.Users.Update(ctx, user))
			require.False(t, user.CreatedAt.IsZero(), "read from the row, for the response")

			got, err := db.Users.Find(ctx, alice.ID)
			require.NoError(t, err)
			require.Equal(t, "Alicia", got.Name)
			require.Equal(t, 31, got.Age)
			require.WithinDuration(t, alice.CreatedAt, got.CreatedAt, 0, "CreatedAt is kept")
			require.False(t, got.UpdatedAt.Before(alice.UpdatedAt), "UpdatedAt is set")
		})

		t.Run("a loaded entity, edited", func(t *testing.T) {
			user, err := db.Users.Find(ctx, bob.ID)
			require.NoError(t, err)

			user.Age = 18
			require.NoError(t, db.Users.Update(ctx, user))
			require.NoError(t, db.Users.Reload(ctx, bob))
			require.Equal(t, 18, bob.Age)
			require.Equal(t, "Bob", bob.Name)
		})

		// Every column is written, so what the entity leaves out is cleared. To
		// change one column, name it: Where(...).Update(ctx, ant.Set(...)).
		t.Run("a field left out is cleared", func(t *testing.T) {
			user := &fixture.User{Name: "Caroline", Email: carol.Email}
			user.ID = carol.ID
			require.NoError(t, db.Users.Update(ctx, user))
			require.NoError(t, db.Users.Reload(ctx, carol))
			require.Zero(t, carol.Age)
			require.Nil(t, carol.Bio)
		})

		t.Run("a row that is not there", func(t *testing.T) {
			user := &fixture.User{Name: "Nobody"}
			user.ID = 999
			require.ErrorIs(t, db.Users.Update(ctx, user), ant.ErrNotFound)
		})

		t.Run("an entity with no key", func(t *testing.T) {
			err := db.Users.Update(ctx, &fixture.User{Name: "Nobody"})
			require.ErrorIs(t, err, ant.ErrZeroKey)
			require.ErrorContains(t, err, "User.ID is not set")
		})

		t.Run("several, all or none", func(t *testing.T) {
			missing := &fixture.User{Name: "Nobody", Email: "nobody@example.com"}
			missing.ID = 999

			bob.Name = "Robert"
			require.ErrorIs(t, db.Users.Update(ctx, bob, missing), ant.ErrNotFound)

			got, err := db.Users.Find(ctx, bob.ID)
			require.NoError(t, err)
			require.Equal(t, "Bob", got.Name)

			require.NoError(t, db.Users.Update(ctx, bob, alice))
			got, err = db.Users.Find(ctx, bob.ID)
			require.NoError(t, err)
			require.Equal(t, "Robert", got.Name)
		})

		t.Run("relations are ignored", func(t *testing.T) {
			user, err := db.Users.Find(ctx, bob.ID)
			require.NoError(t, err)

			user.Posts = []fixture.Post{{Title: "Not written"}}
			require.NoError(t, db.Users.Update(ctx, user))

			n, err := db.Posts.Where(ant.Eq(&Posts.Title, "Not written")).Count(ctx)
			require.NoError(t, err)
			require.Zero(t, n)
		})
	})
}
