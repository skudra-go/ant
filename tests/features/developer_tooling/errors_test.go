package developer_tooling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// The Is functions classify database errors without string matching.
func TestErrorKinds(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		ctx := t.Context()
		alice, _, _ := fixture.Seed(t, db)

		unique := db.Users.Insert(ctx, &User{Name: "x", Email: alice.Email})
		require.True(t, ant.IsUniqueViolation(unique))
		require.False(t, ant.IsForeignKeyViolation(unique))
		require.Equal(t, "23505", ant.SQLState(unique))

		foreign := db.Posts.Insert(ctx, &fixture.Post{UserID: -1, Title: "x"})
		require.True(t, ant.IsForeignKeyViolation(foreign))

		_, notNull := ant.Raw[any](db, `INSERT INTO users (name) VALUES (NULL)`).Exec(ctx)
		require.True(t, ant.IsNotNullViolation(notNull))

		_, err := ant.Raw[any](db, `ALTER TABLE users ADD CHECK (age < 1000)`).Exec(ctx)
		require.NoError(t, err)

		_, check := db.Users.Where(ant.Eq(&Users.ID, alice.ID)).
			Update(ctx, ant.Set(&Users.Age, 2000))
		require.True(t, ant.IsCheckViolation(check))

		require.Empty(t, ant.SQLState(ant.ErrNotFound))
		require.False(t, ant.IsUniqueViolation(nil))
	})
}

// KindOf places the errors a request can produce.
func TestErrorKindOf(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		ctx := t.Context()
		alice, bob, _ := fixture.Seed(t, db)

		require.Equal(t, ant.KindConflict, ant.KindOf(
			db.Users.Insert(ctx, &User{Name: "x", Email: bob.Email}),
		))

		// Every foreign key violation is a conflict, including a write that
		// names a parent row that does not exist.
		require.Equal(t, ant.KindConflict, ant.KindOf(
			db.Posts.Insert(ctx, &fixture.Post{UserID: -1, Title: "x"}),
		))
		// A foreign key failure on a delete, through a table that holds on to
		// the row: the fixture's posts cascade.
		_, err := ant.Raw[any](db, `ALTER TABLE posts DROP CONSTRAINT posts_user_id_fkey`).Exec(ctx)
		require.NoError(t, err)

		_, err = ant.Raw[any](db,
			`ALTER TABLE posts ADD FOREIGN KEY (user_id) REFERENCES users (id)`,
		).Exec(ctx)
		require.NoError(t, err)
		require.NoError(t, db.Posts.Insert(ctx, &fixture.Post{UserID: alice.ID, Title: "x"}))
		_, keyed := ant.Raw[any](db, `DELETE FROM users WHERE id = $1`, alice.ID).Exec(ctx)
		require.Equal(t, ant.KindConflict, ant.KindOf(keyed))

		_, err = ant.Raw[any](db, `ALTER TABLE users ADD CHECK (age < 1000)`).Exec(ctx)
		require.NoError(t, err)

		_, check := db.Users.Where(ant.Eq(&Users.ID, alice.ID)).
			Update(ctx, ant.Set(&Users.Age, 2000))
		require.Equal(t, ant.KindInvalid, ant.KindOf(check))

		_, notNull := ant.Raw[any](db, `INSERT INTO users (name) VALUES (NULL)`).Exec(ctx)
		require.Equal(t, ant.KindInvalid, ant.KindOf(notNull))

		// No row matches, so nothing is deleted, and nothing has to.
		n, none := db.Users.Where(ant.Eq(&Users.ID, -1)).Delete(ctx)
		require.EqualValues(t, 0, n)
		require.NoError(t, none)
	})
}
