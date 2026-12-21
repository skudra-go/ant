package writing

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

type ShareDog struct {
	ID   int64
	Kind string
	Name string
}

func (ShareDog) Configure(b *ant.ModelBuilder[ShareDog]) {
	b.Table("conf_animals")
	b.Discriminator(&ShareDogs.Kind, "dog")
}

type ShareCat struct {
	ID   int64
	Kind string
	Name string
}

func (ShareCat) Configure(b *ant.ModelBuilder[ShareCat]) {
	b.Table("conf_animals")
	b.Discriminator(&ShareCats.Kind, "cat")
}

var (
	ShareDogs = ant.Fields[ShareDog]()
	ShareCats = ant.Fields[ShareCat]()
)

type SharedDB struct {
	ant.Context
	Dogs ant.Table[ShareDog]
	Cats ant.Table[ShareCat]
}

// openShared creates the table two discriminated models share and opens a
// context over both. It skips the test where the target has no conflict target.
func openShared(t *testing.T, target testdb.Target) *SharedDB {
	t.Helper()

	if !fixture.Has(target, dialect.OnConflict) && !dialect.SyntaxOf(target.Dialect).DuplicateKey {
		t.Skip("no conflict target on " + target.Name)
	}

	return openAnimals(t, target)
}

func openAnimals(t *testing.T, target testdb.Target) *SharedDB {
	t.Helper()

	ctx := t.Context()
	key := "BIGSERIAL PRIMARY KEY"

	switch target.Name {
	case "sqlserver":
		key = "BIGINT IDENTITY(1,1) PRIMARY KEY"
	case "sqlite":
		key = "INTEGER PRIMARY KEY AUTOINCREMENT"
	case "mysql", "mariadb":
		key = "BIGINT AUTO_INCREMENT PRIMARY KEY"
	}

	stmt := `CREATE TABLE conf_animals (id ` + key + `, kind VARCHAR(20) NOT NULL,
		name VARCHAR(50) NOT NULL)`

	_, err := target.DB.ExecContext(ctx, stmt)
	require.NoError(t, err)

	t.Cleanup(func() {
		_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE conf_animals")
	})

	db, err := ant.Open[SharedDB](ctx, target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	return db
}

// An upsert through one discriminated model conflicts with a row of the other
// kind on the same table. The conflict update must touch only the model's own
// rows, so the cat is left alone and the upsert reports that it wrote nothing.
// Before the guard, the update took the cat's row over, changing its kind.
func TestConformanceUpsertLeavesOtherDiscriminatorRowsAlone(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openShared(t, target)
		ctx := t.Context()

		tom := &ShareCat{Name: "Tom"}
		require.NoError(t, db.Cats.Insert(ctx, tom))

		wrote, err := db.Dogs.Upsert(
			ctx,
			&ShareDog{ID: tom.ID, Name: "Rex"},
			ant.OnConflict(&ShareDogs.ID),
		)
		require.NoError(t, err)
		require.False(t, wrote, "the conflict is on a cat, so nothing is written")

		cat, err := db.Cats.Find(ctx, tom.ID)
		require.NoError(t, err)
		require.Equal(t, "cat", cat.Kind)
		require.Equal(t, "Tom", cat.Name)

		rex := &ShareDog{Name: "Fido"}
		require.NoError(t, db.Dogs.Insert(ctx, rex))

		wrote, err = db.Dogs.Upsert(
			ctx,
			&ShareDog{ID: rex.ID, Name: "Spot"},
			ant.OnConflict(&ShareDogs.ID),
		)
		require.NoError(t, err)
		require.True(t, wrote, "a dog's own row is updated")

		dog, err := db.Dogs.Find(ctx, rex.ID)
		require.NoError(t, err)
		require.Equal(t, "Spot", dog.Name)
		require.Equal(t, "dog", dog.Kind)
	})
}

// A custom Set on an upsert is guarded too: it cannot overwrite another kind's
// row, even though the assignment names a column the model owns.
func TestConformanceUpsertCustomSetLeavesOtherDiscriminatorRowsAlone(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openShared(t, target)
		ctx := t.Context()

		tom := &ShareCat{Name: "Tom"}
		require.NoError(t, db.Cats.Insert(ctx, tom))

		wrote, err := db.Dogs.Upsert(
			ctx,
			&ShareDog{ID: tom.ID, Name: "Rex"},
			ant.OnConflict(&ShareDogs.ID).Set(ant.Set(&ShareDogs.Name, "Hijack")),
		)
		require.NoError(t, err)
		require.False(t, wrote, "the custom Set does not reach a cat's row")

		cat, err := db.Cats.Find(ctx, tom.ID)
		require.NoError(t, err)
		require.Equal(t, "cat", cat.Kind)
		require.Equal(t, "Tom", cat.Name)
	})
}

// InsertMany with a conflict clause over another kind's row leaves that row
// alone, and still updates the model's own row in the same batch.
func TestConformanceInsertManyConflictLeavesOtherDiscriminatorRowsAlone(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openShared(t, target)
		ctx := t.Context()

		tom := &ShareCat{Name: "Tom"}
		require.NoError(t, db.Cats.Insert(ctx, tom))

		rex := &ShareDog{Name: "Fido"}
		require.NoError(t, db.Dogs.Insert(ctx, rex))

		_, err := db.Dogs.InsertMany(
			ctx,
			[]*ShareDog{
				{ID: tom.ID, Name: "Rex"},
				{ID: rex.ID, Name: "Spot"},
			},
			ant.WithConflict(ant.OnConflict(&ShareDogs.ID).DoUpdate(ant.F(&ShareDogs.Name))),
		)
		require.NoError(t, err)

		cat, err := db.Cats.Find(ctx, tom.ID)
		require.NoError(t, err)
		require.Equal(t, "cat", cat.Kind)
		require.Equal(t, "Tom", cat.Name)

		dog, err := db.Dogs.Find(ctx, rex.ID)
		require.NoError(t, err)
		require.Equal(t, "Spot", dog.Name)
		require.Equal(t, "dog", dog.Kind)
	})
}
