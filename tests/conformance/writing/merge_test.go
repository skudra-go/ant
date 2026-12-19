package writing

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceMerge(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		source := ant.Values(app, fixture.Wanted{Name: "alice", Rank: 41})
		merge := ant.Merge(&app.Users, source, ant.EqCol(&fixture.Users.Name, &fixture.Wanteds.Name)).
			WhenMatched(ant.SetExpr(&fixture.Users.Age, ant.Col(&fixture.Wanteds.Rank)))
		changed, err := merge.Exec(ctx)

		if !fixture.Has(target, dialect.Merge) {
			require.ErrorIs(t, err, ant.ErrUnsupported)

			return
		}

		if target.Name == "postgres" {
			version, err := ant.Raw[int](
				app,
				"SELECT current_setting('server_version_num')::int",
			).First(ctx)
			require.NoError(t, err)

			if *version < 150000 {
				t.Skip("MERGE needs PostgreSQL 15")
			}
		}

		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		alice, err := app.Users.NoTracking().Where(ant.Eq(&fixture.Users.Name, "alice")).First(ctx)
		require.NoError(t, err)
		require.Equal(t, 41, alice.Age)

		// An inserted row gets its timestamps, as from Insert.
		_, err = ant.Merge(&app.Users, ant.Values(app, fixture.Wanted{Name: "dora", Rank: 22}), ant.EqCol(&fixture.Users.Name, &fixture.Wanteds.Name)).
			WhenNotMatched(
				ant.Into(&fixture.Users.Name, &fixture.Wanteds.Name),
				ant.Into(&fixture.Users.Email, &fixture.Wanteds.Name),
				ant.Into(&fixture.Users.Age, &fixture.Wanteds.Rank),
			).
			Exec(ctx)
		require.NoError(t, err)

		dora, err := app.Users.NoTracking().Where(ant.Eq(&fixture.Users.Name, "dora")).First(ctx)
		require.NoError(t, err)
		require.False(t, dora.CreatedAt.IsZero())
		require.True(t, dora.UpdatedAt.Equal(dora.CreatedAt))
	})
}

// A row of the other kind matches the same source key. Neither a conditional
// update nor an unconditional delete may change it or count it as written.
func TestConformanceMergeRespectsDiscriminator(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.Merge) {
			t.Skip("no MERGE on " + target.Name)
		}

		db := openAnimals(t, target)
		ctx := t.Context()
		require.NoError(t, db.Dogs.Insert(ctx, &ShareDog{Name: "Sam"}))
		require.NoError(t, db.Cats.Insert(ctx, &ShareCat{Name: "Sam"}))

		source := ant.Values(db, fixture.Wanted{Name: "Sam", Rank: 1})
		match := ant.Merge(&db.Dogs, source, ant.EqCol(&ShareDogs.Name, &fixture.Wanteds.Name))
		changed, err := match.WhenMatchedIf(ant.Eq(&fixture.Wanteds.Rank, 0), ant.Set(&ShareDogs.Name, "Skip")).
			Exec(ctx)
		require.NoError(t, err)
		require.Zero(t, changed)

		changed, err = match.WhenMatchedIf(ant.Eq(&fixture.Wanteds.Rank, 1), ant.Set(&ShareDogs.Name, "Rex")).
			Exec(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		dog, err := db.Dogs.NoTracking().First(ctx)
		require.NoError(t, err)
		require.Equal(t, "Rex", dog.Name)

		source = ant.Values(db, fixture.Wanted{Name: "Rex"}, fixture.Wanted{Name: "Sam"})
		changed, err = ant.Merge(&db.Dogs, source, ant.EqCol(&ShareDogs.Name, &fixture.Wanteds.Name)).
			WhenMatched().
			Delete().
			Exec(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		cat, err := db.Cats.NoTracking().First(ctx)
		require.NoError(t, err)
		require.NotNil(t, cat)
		require.Equal(t, "Sam", cat.Name)
	})
}
