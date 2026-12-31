package migrations

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/migrate"
)

// Film is what the migrations of these tests make.
type Film struct{ ID int64 }

type filmDB struct {
	ant.Context
	Films ant.Table[Film]
}

type goFilmDB struct{ ant.Context }

func init() {
	migrate.Register("0001_films", func(context.Context, *goFilmDB) error { return nil })
}

func files(texts ...string) migrate.Config {
	fs := fstest.MapFS{}

	for i, text := range texts {
		fs[fmt.Sprintf("versions/%04d_step.up.sql", i+1)] = &fstest.MapFile{Data: []byte(text)}
	}

	return migrate.Config{FS: fs}
}

func wrapped[DB any](t *testing.T, target testdb.Target) *DB {
	t.Helper()

	db, err := ant.Wrap[DB](target.Dialect, target.DB)
	require.NoError(t, err)

	return db
}

func recorded[DB any](t *testing.T, db *DB, config migrate.Config) int {
	t.Helper()

	entries, err := migrate.Status(t.Context(), db, config)
	require.NoError(t, err)

	count := 0

	for _, entry := range entries {
		if entry.State == migrate.Done {
			count++
		}
	}

	return count
}

// A program calls Baseline with nobody watching, so it must not record tables as made
// in a database that lacks them. Up would then never make them.
func TestBaselineRefusesADatabaseWithoutTheTables(t *testing.T) {
	const (
		films  = "CREATE TABLE films (id int);"
		actors = "CREATE TABLE actors (id int);"
	)

	cases := []struct {
		name    string
		has     string // what the database has
		files   []string
		version string
		refused string // the table the error names, or "" if baseline records
	}{
		{"an empty database", "", []string{films}, "", "films"},
		{"an empty database, with a version", "", []string{films, actors}, "0002", "films"},
		{"another table", "CREATE TABLE other (id int)", []string{films}, "0001", "films"},
		{"one table of two", films, []string{films + "\n" + actors}, "", "actors"},
		{
			"a table made if it is missing",
			"",
			[]string{"CREATE TABLE IF NOT EXISTS films (id int);"},
			"",
			"films",
		},
		{"the table", films, []string{films}, "", ""},
		{"a table of a later migration", films, []string{films, actors}, "0002", ""},
		{"a table that a later one drops", "", []string{films, "DROP TABLE films;"}, "0002", ""},
		{
			"a table that a later one renames",
			"CREATE TABLE movies (id int)",
			[]string{films, "rename"},
			"0002",
			"",
		},
		{
			"a table that a later one not recorded drops",
			"",
			[]string{films, "DROP TABLE films;"},
			"0001",
			"films",
		},
		{
			"a dump, which drops first",
			"",
			[]string{"DROP TABLE IF EXISTS films;\n" + films},
			"",
			"films",
		},
		{"no table", "", []string{"SELECT 1;"}, "", ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
				texts := slices.Clone(c.files)

				if i := slices.Index(texts, "rename"); i >= 0 {
					texts[i] = "ALTER TABLE films RENAME TO movies;"

					if target.Name == "sqlserver" {
						texts[i] = "EXEC sp_rename 'films', 'movies';"
					}
				}

				if c.has != "" {
					_, err := target.DB.ExecContext(t.Context(), c.has)
					require.NoError(t, err)
				}

				db, config := wrapped[filmDB](t, target), files(texts...)
				err := migrate.Baseline(t.Context(), db, c.version, config)

				if c.refused != "" {
					require.ErrorIs(t, err, migrate.ErrBadMigration)
					require.ErrorContains(t, err, c.refused+", which it creates")
					require.Zero(t, recorded(t, db, config))

					return
				}

				require.NoError(t, err)
				require.Equal(t, len(c.files), recorded(t, db, config))
			})
		})
	}
}

// Without a version, Baseline is for the one migration of a database that joins. On
// one that has joined, the migration not recorded is new, and recording it would keep
// it from ever running.
func TestBaselineAtEveryStartLeavesNewMigrations(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := wrapped[filmDB](t, target)
		first := "CREATE TABLE films (id int);"

		_, err := target.DB.ExecContext(ctx, first)
		require.NoError(t, err)

		config := files(first)
		require.NoError(t, migrate.Baseline(ctx, db, "", config))
		require.NoError(t, migrate.Baseline(ctx, db, "", config))
		require.Equal(t, 1, recorded(t, db, config))

		config = files(first, "CREATE TABLE actors (id int);")
		require.NoError(t, migrate.Baseline(ctx, db, "", config))
		require.Equal(t, 1, recorded(t, db, config))

		require.NoError(t, migrate.Up(ctx, db, config))
		require.Equal(t, 2, recorded(t, db, config))
	})
}

// With several migrations and no version, which ones the database has is a guess.
func TestBaselineFunctionNeedsAVersionForMoreThanOne(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		config := files("CREATE TABLE films (id int);", "ALTER TABLE films ADD imdb int;")
		err := migrate.Baseline(t.Context(), wrapped[filmDB](t, target), "", config)
		require.ErrorIs(t, err, migrate.ErrBadMigration)
		require.ErrorContains(t, err, "Name the version this database has reached")
	})
}

// What a Go migration makes can't be read from it, so Baseline takes the caller's word.
func TestBaselineRecordsAGoMigration(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := wrapped[goFilmDB](t, target)

		config := migrate.Config{
			FS: fstest.MapFS{"versions/0002_more.up.sql": {Data: []byte("SELECT 1;")}},
		}

		require.NoError(t, migrate.Baseline(t.Context(), db, "0001", config))
		require.Equal(t, 1, recorded(t, db, config))
	})
}

// With migrations still to run, a difference is expected, and the error says so.
func TestDriftSaysWhatIsPending(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := wrapped[filmDB](t, target)
		config := files("CREATE TABLE films (id int);")
		config.Ignore = []string{"users", "posts"}

		err := migrate.Drift(ctx, db, config)
		require.ErrorIs(t, err, migrate.ErrDrift)
		require.ErrorContains(t, err, "from the models: 1 difference")
		require.ErrorContains(t, err, "1 migration is pending")
		require.ErrorContains(t, err, "create table films")
	})
}

// The functions need a context, as Up and Status do.
func TestFunctionsNeedAContext(t *testing.T) {
	type notOne struct{}

	ctx := t.Context()

	require.ErrorIs(t, migrate.Baseline(ctx, &notOne{}, ""), ant.ErrNoContext)
	require.ErrorIs(t, migrate.Drift(ctx, &notOne{}), ant.ErrNoContext)
	require.ErrorIs(t, migrate.Check(ctx, &notOne{}), ant.ErrNoContext)
	require.ErrorIs(t, migrate.Check(ctx, &filmDB{}), ant.ErrNotOpen)
}
