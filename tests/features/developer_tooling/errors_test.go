package developer_tooling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// notNullInsert names every NOT NULL column but one, so each database reports
// that one: MariaDB checks the others' missing defaults first.
const notNullInsert = `INSERT INTO users (created_at, updated_at, name, email, age)
	VALUES (CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, NULL, 'null@example.com', 1)`

// Owner and Pet are two tables whose foreign key restricts: deleting an owner
// that has a pet fails, where the fixture's posts cascade.
type Owner struct {
	ID   int64
	Name string
}

type Pet struct {
	ID      int64
	OwnerID int64
	Owner   *Owner
}

// PetsDB holds them.
type PetsDB struct {
	ant.Context
	Owners ant.Table[Owner]
	Pets   ant.Table[Pet]
}

// Owners is Owner's probe.
var Owners = ant.Fields[Owner]()

const petsDDL = `CREATE TABLE owners (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL);
	CREATE TABLE pets (id BIGSERIAL PRIMARY KEY, owner_id BIGINT NOT NULL REFERENCES owners (id))`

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

		_, notNull := ant.Raw[any](db, notNullInsert).Exec(ctx)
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
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		db := fixture.Open[fixture.AppDB](t, target)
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
		// the row.
		pets := fixture.OpenWith[PetsDB](t, target, petsDDL)
		owner := &Owner{Name: "Ann"}
		require.NoError(t, pets.Owners.Insert(ctx, owner))
		require.NoError(t, pets.Pets.Insert(ctx, &Pet{OwnerID: owner.ID}))

		_, keyed := pets.Owners.Where(ant.Eq(&Owners.ID, owner.ID)).Delete(ctx)
		require.Equal(t, ant.KindConflict, ant.KindOf(keyed))

		_, err := ant.Raw[any](db, `ALTER TABLE users ADD CHECK (age < 1000)`).Exec(ctx)
		require.NoError(t, err)

		_, check := db.Users.Where(ant.Eq(&Users.ID, alice.ID)).
			Update(ctx, ant.Set(&Users.Age, 2000))
		require.Equal(t, ant.KindInvalid, ant.KindOf(check))

		_, notNull := ant.Raw[any](db, notNullInsert).Exec(ctx)
		require.Equal(t, ant.KindInvalid, ant.KindOf(notNull))

		// No row matches, so nothing is deleted, and nothing has to.
		n, none := db.Users.Where(ant.Eq(&Users.ID, -1)).Delete(ctx)
		require.EqualValues(t, 0, n)
		require.NoError(t, none)
	})
}
