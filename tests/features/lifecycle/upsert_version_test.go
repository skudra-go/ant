package lifecycle

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Article is a versioned model with a unique slug, for upserts.
type Article struct {
	ID      int64
	Slug    string `ant:"unique"`
	Title   string
	Views   int
	Version int64 `ant:"version"`
}

// Proposal is a staged Article, as a source for Merge.
type Proposal struct {
	ID    int64
	Slug  string
	Title string
}

type ArticlesDB struct {
	ant.Context
	Articles  ant.Table[Article]
	Proposals ant.Table[Proposal]
	Tallies   ant.Table[Tally]
}

// Tally has three columns to insert, a third of PostgreSQL's 65535 parameters.
type Tally struct {
	ID      int64
	Name    string `ant:"unique"`
	Note    string
	Version int64 `ant:"version"`
}

var (
	Articles  = ant.Fields[Article]()
	Proposals = ant.Fields[Proposal]()
	Tallies   = ant.Fields[Tally]()
)

const articlesDDL = `
	CREATE TABLE articles (
		id BIGSERIAL PRIMARY KEY,
		slug TEXT NOT NULL UNIQUE,
		title TEXT NOT NULL,
		views INT NOT NULL DEFAULT 0,
		version BIGINT NOT NULL
	);
	CREATE TABLE proposals (id BIGSERIAL PRIMARY KEY, slug TEXT NOT NULL, title TEXT NOT NULL);
	CREATE TABLE tallies (
		id BIGSERIAL PRIMARY KEY,
		name TEXT NOT NULL UNIQUE,
		note TEXT NOT NULL,
		version BIGINT NOT NULL
	)`

// Every write moves the version on, so that a copy loaded before it fails to
// save. An upsert that updates is such a write: it moves the version on rather
// than starting it again at 1, which would let a copy from long ago match. A copy
// that carries a version only updates the row it loaded.
func TestUpsertKeepsVersions(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		db := fixture.OpenWith[ArticlesDB](t, target, articlesDDL, ant.WithTracking(true))
		ctx := t.Context()
		onSlug := ant.OnConflict(&Articles.Slug)

		// SQL Server has no ON CONFLICT; its Merge subtest still runs.
		needUpsert := func(t *testing.T) {
			t.Helper()
			fixture.Lacks(t, target, dialect.OnConflict)
		}

		// seed stores a doc and moves it to version 3, as two saves would.
		seed := func(t *testing.T, slug string) *Article {
			t.Helper()

			doc := &Article{Slug: slug, Title: "v1"}
			require.NoError(t, db.Articles.Insert(ctx, doc))

			for _, title := range []string{"v2", "v3"} {
				doc.Title = title

				require.NoError(t, db.SaveChanges(ctx))
			}

			require.EqualValues(t, 3, doc.Version)

			return doc
		}

		stored := func(t *testing.T, slug string) *Article {
			t.Helper()

			doc, err := db.Articles.NoTracking().Where(ant.Eq(&Articles.Slug, slug)).First(ctx)
			require.NoError(t, err)

			return doc
		}

		t.Run("a new row starts at 1", func(t *testing.T) {
			needUpsert(t)

			doc := &Article{Slug: "new", Title: "t"}
			wrote, err := db.Articles.Upsert(ctx, doc, onSlug)
			require.NoError(t, err)
			require.True(t, wrote)
			require.EqualValues(t, 1, doc.Version)
			require.EqualValues(t, 1, stored(t, "new").Version)
		})

		// The stored row was read into the struct before the rollback, and must not
		// stay there: made again, the upsert would insert its values.
		t.Run("a rollback gives the entity its values back", func(t *testing.T) {
			needUpsert(t)

			stop := errors.New("stop")

			for _, session := range []*ArticlesDB{
				ant.Session(db),
				ant.Session(db, ant.WithTracking(false)),
			} {
				stored := &Article{Slug: "back", Title: "stored", Views: 7}
				_, err := db.Articles.Upsert(ctx, stored, onSlug)
				require.NoError(t, err)

				doc := &Article{Slug: "back", Title: "mine", Views: 1}

				require.ErrorIs(
					t,
					session.Tx(ctx, func(tx *ArticlesDB) error {
						wrote, err := tx.Articles.Upsert(
							ctx,
							doc,
							onSlug.DoUpdate(ant.F(&Articles.Title)),
						)
						require.NoError(t, err)
						require.True(t, wrote)
						require.Equal(t, 7, doc.Views)

						return stop
					}),
					stop,
				)

				require.Equal(t, &Article{Slug: "back", Title: "mine", Views: 1}, doc)
			}
		})

		conflicts := []struct {
			name     string
			conflict *ant.Conflict
			title    string
		}{
			{"every column", onSlug, "upserted"},
			{"DoUpdate", onSlug.DoUpdate(ant.F(&Articles.Title)), "upserted"},
			{"Set", onSlug.Set(ant.Set(&Articles.Title, "set")), "set"},
			{
				"DoUpdate and Set",
				onSlug.DoUpdate(ant.F(&Articles.Title)).Set(ant.Inc(&Articles.Views, 1)),
				"upserted",
			},
		}

		for _, tt := range conflicts {
			t.Run("an update moves it on: "+tt.name, func(t *testing.T) {
				needUpsert(t)

				slug := "update-" + tt.name
				seed(t, slug)

				doc := &Article{Slug: slug, Title: "upserted"}
				wrote, err := db.Articles.Upsert(ctx, doc, tt.conflict)
				require.NoError(t, err)
				require.True(t, wrote)
				require.EqualValues(t, 4, doc.Version, "the entity gets the stored version")

				got := stored(t, slug)
				require.EqualValues(t, 4, got.Version)
				require.Equal(t, tt.title, got.Title)
			})
		}

		t.Run("DoNothing leaves it alone", func(t *testing.T) {
			needUpsert(t)

			seed(t, "nothing")

			doc := &Article{Slug: "nothing", Title: "ignored"}
			wrote, err := db.Articles.Upsert(ctx, doc, onSlug.DoNothing())
			require.NoError(t, err)
			require.False(t, wrote)
			require.Zero(t, doc.Version, "what Upsert filled in is taken back")
			require.EqualValues(t, 3, stored(t, "nothing").Version)
		})

		// The copy was loaded at version 1. Starting the version again at 1
		// would make it match, and it would save over two newer writes.
		t.Run("a copy from version 1 cannot save after an upsert", func(t *testing.T) {
			needUpsert(t)

			first := &Article{Slug: "stale", Title: "v1"}
			require.NoError(t, db.Articles.Insert(ctx, first))

			holder := ant.Session(db, ant.WithTracking(true))
			copyOf, err := holder.Articles.Find(ctx, first.ID)
			require.NoError(t, err)
			require.EqualValues(t, 1, copyOf.Version)

			for _, title := range []string{"v2", "v3"} {
				first.Title = title

				require.NoError(t, db.SaveChanges(ctx))
			}

			_, err = db.Articles.Upsert(ctx, &Article{Slug: "stale", Title: "upserted"}, onSlug)
			require.NoError(t, err)

			copyOf.Title = "from the old copy"

			require.ErrorIs(t, holder.SaveChanges(ctx), ant.ErrConcurrency)
			require.Equal(t, "upserted", stored(t, "stale").Title)
		})

		t.Run("a copy with a version updates only that version", func(t *testing.T) {
			needUpsert(t)

			doc := seed(t, "copy")

			mine := &Article{Slug: "copy", Title: "mine", Version: doc.Version}
			wrote, err := db.Articles.Upsert(ctx, mine, onSlug)
			require.NoError(t, err)
			require.True(t, wrote)
			require.EqualValues(t, 4, mine.Version)

			stale := &Article{Slug: "copy", Title: "stale", Version: 3}
			_, err = db.Articles.Upsert(ctx, stale, onSlug)
			require.ErrorIs(t, err, ant.ErrConcurrency)

			var conflict *ant.ConcurrencyError
			require.True(t, errors.As(err, &conflict))
			require.Equal(t, "Article", conflict.Model)

			require.EqualValues(t, 3, stale.Version, "the failed upsert leaves the copy alone")
			require.Zero(t, stale.ID)

			got := stored(t, "copy")
			require.Equal(t, "mine", got.Title)
			require.EqualValues(t, 4, got.Version)
		})

		// A copy that came without a key is named by the column it conflicted
		// on, not by its zero key, which is no row (#502).
		t.Run("a stale copy without a key is named by its conflict column", func(t *testing.T) {
			needUpsert(t)

			seed(t, "keyless")

			stale := &Article{Slug: "keyless", Title: "stale", Version: 1}
			_, err := db.Articles.Upsert(ctx, stale, onSlug)
			require.ErrorIs(t, err, ant.ErrConcurrency)

			require.EqualError(
				t,
				err,
				`ant: row was changed or removed since it was loaded: Article with slug "keyless"`,
			)

			var conflict *ant.ConcurrencyError
			require.True(t, errors.As(err, &conflict))
			require.Equal(t, "Article", conflict.Model)
		})

		// Without RETURNING, the row count tells whether the version let the
		// update through.
		t.Run("a stale copy is refused without RETURNING too", func(t *testing.T) {
			needUpsert(t)

			fixture.Lacks(t, target, dialect.ConflictWhere)

			seed(t, "counted")

			plain, err := ant.Wrap[ArticlesDB](noReturning{db.Dialect()}, db.DB())
			require.NoError(t, err)

			stale := &Article{Slug: "counted", Title: "stale", Version: 2}
			_, err = plain.Articles.Upsert(ctx, stale, onSlug)
			require.ErrorIs(t, err, ant.ErrConcurrency)
			require.Equal(t, "stale", stale.Title, "the copy was not overwritten")

			current := &Article{Slug: "counted", Title: "current", Version: 3}
			wrote, err := plain.Articles.Upsert(ctx, current, onSlug)
			require.NoError(t, err)
			require.True(t, wrote)
			require.EqualValues(t, 4, current.Version)
		})

		t.Run("a copy from a later version is refused too", func(t *testing.T) {
			needUpsert(t)

			seed(t, "ahead")

			_, err := db.Articles.Upsert(
				ctx,
				&Article{Slug: "ahead", Title: "x", Version: 9},
				onSlug,
			)
			require.ErrorIs(t, err, ant.ErrConcurrency)
			require.EqualValues(t, 3, stored(t, "ahead").Version)
		})

		t.Run("ant keeps the version, so naming it is an error", func(t *testing.T) {
			needUpsert(t)

			seed(t, "named")

			for _, conflict := range []*ant.Conflict{
				onSlug.DoUpdate(ant.F(&Articles.Version)),
				onSlug.Set(ant.Set(&Articles.Version, int64(1))),
				onSlug.Set(ant.Inc(&Articles.Version, 1)),
			} {
				_, err := db.Articles.Upsert(ctx, &Article{Slug: "named", Title: "x"}, conflict)
				require.ErrorContains(t, err, "Version")
			}

			got := stored(t, "named")
			require.Equal(t, "v3", got.Title, "nothing ran")
			require.EqualValues(t, 3, got.Version)
		})

		t.Run("an InsertMany that fails takes its versions back", func(t *testing.T) {
			seed(t, "taken")

			docs := []*Article{{Slug: "free", Title: "a"}, {Slug: "taken", Title: "b"}}
			_, err := db.Articles.InsertMany(ctx, docs)
			require.True(t, ant.IsUniqueViolation(err), "%v", err)

			for _, doc := range docs {
				require.Zero(t, doc.ID)
				require.Zero(t, doc.Version)
			}

			needUpsert(t)

			// With a version, this would look for the row at version 1.
			wrote, err := db.Articles.Upsert(ctx, docs[1], onSlug)
			require.NoError(t, err)
			require.True(t, wrote)
			require.EqualValues(t, 4, docs[1].Version)
		})

		t.Run("InsertMany with a conflict leaves the version to the row", func(t *testing.T) {
			needUpsert(t)

			old := seed(t, "known")
			doc := &Article{Slug: "known", Title: "again"}

			_, err := db.Articles.InsertMany(ctx, []*Article{doc}, ant.WithConflict(onSlug))
			require.NoError(t, err)
			require.Zero(t, doc.Version)

			doc.ID, doc.Title = old.ID, "whole"
			require.NoError(t, ant.Session(db, ant.WithTracking(false)).Articles.Update(ctx, doc))
			require.EqualValues(t, 5, doc.Version)
			require.Equal(t, "whole", stored(t, "known").Title)
		})

		t.Run("InsertMany with a conflict moves each version on", func(t *testing.T) {
			needUpsert(t)

			seed(t, "many-1")
			seed(t, "many-2")

			n, err := db.Articles.InsertMany(
				ctx,
				[]*Article{
					{Slug: "many-1", Title: "a"},
					{Slug: "many-2", Title: "b"},
					{Slug: "many-3", Title: "c"},
				},
				ant.WithConflict(onSlug),
			)
			require.NoError(t, err)

			// MySQL and MariaDB count a row an upsert changed as two, and a row it
			// inserted as one (docs/databases.md, "Affected rows").
			if target.Name == "mysql" || target.Name == "mariadb" {
				require.EqualValues(t, 5, n)
			} else {
				require.EqualValues(t, 3, n)
			}

			require.EqualValues(t, 4, stored(t, "many-1").Version)
			require.EqualValues(t, 4, stored(t, "many-2").Version)
			require.EqualValues(t, 1, stored(t, "many-3").Version)

			_, err = db.Articles.InsertMany(
				ctx,
				[]*Article{{Slug: "many-1", Title: "z"}},
				ant.WithConflict(onSlug.Set(ant.Set(&Articles.Version, int64(1)))),
			)
			require.ErrorContains(t, err, "Version")
		})

		// A batch fills every parameter the database takes, so moving the
		// version on must not take one more.
		t.Run("a full batch has no parameter to spare", func(t *testing.T) {
			needUpsert(t)

			// The most parameters a statement takes: 32766 on SQLite, 65535 on
			// PostgreSQL, MySQL and MariaDB (docs/databases.md, "Parameters").
			limit := 65535

			if target.Name == "sqlite" {
				limit = 32766
			}

			rows := make([]*Tally, limit/3)

			for i := range rows {
				rows[i] = &Tally{Name: fmt.Sprint(i), Note: "n"}
			}

			conflict := ant.WithConflict(ant.OnConflict(&Tallies.Name))
			_, err := db.Tallies.InsertMany(ctx, rows, conflict, ant.BatchSize(len(rows)))
			require.NoError(t, err)

			again := make([]*Tally, len(rows))

			for i := range again {
				again[i] = &Tally{Name: fmt.Sprint(i), Note: "again"}
			}

			_, err = db.Tallies.InsertMany(ctx, again, conflict, ant.BatchSize(len(rows)))
			require.NoError(t, err)

			n, err := db.Tallies.Where(ant.Eq(&Tallies.Version, int64(2))).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, len(rows), n)
		})

		t.Run("Merge counts as a write", func(t *testing.T) {
			fixture.Lacks(t, target, dialect.Merge)

			if target.Name == "postgres" {
				version, err := ant.Raw[int](
					db,
					"SELECT current_setting('server_version_num')::int",
				).First(ctx)
				require.NoError(t, err)

				if *version < 150000 {
					t.Skip("MERGE needs PostgreSQL 15")
				}
			}

			seed(t, "merged")

			holder := ant.Session(db, ant.WithTracking(true))
			copyOf, err := holder.Articles.Where(ant.Eq(&Articles.Slug, "merged")).First(ctx)
			require.NoError(t, err)

			require.NoError(t, db.Proposals.Insert(ctx,
				&Proposal{Slug: "merged", Title: "from a draft"},
				&Proposal{Slug: "fresh", Title: "new from a draft"}))

			on := ant.EqCol(&Articles.Slug, &Proposals.Slug)
			n, err := ant.Merge(&db.Articles, db.Proposals.Query(), on).
				WhenMatched(ant.SetExpr(&Articles.Title, ant.Col(&Proposals.Title))).
				WhenNotMatched(ant.Into(&Articles.Slug, &Proposals.Slug), ant.Into(&Articles.Title, &Proposals.Title), ant.IntoExpr(&Articles.Views, ant.SQL[int]("0"))).
				Exec(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n)

			require.EqualValues(t, 4, stored(t, "merged").Version, "a matched row moves on")
			require.EqualValues(t, 1, stored(t, "fresh").Version, "an inserted row starts at 1")

			copyOf.Title = "from the old copy"

			require.ErrorIs(t, holder.SaveChanges(ctx), ant.ErrConcurrency)

			_, err = ant.Merge(&db.Articles, db.Proposals.Query(), on).
				WhenMatched(ant.Set(&Articles.Version, int64(1))).
				Exec(ctx)
			require.ErrorContains(t, err, "Version")
		})
	})
}

// noReturning is a dialect that takes ON CONFLICT with a condition but has no
// RETURNING, as a custom dialect might.
type noReturning struct{ dialect.Dialect }

func (noReturning) SupportsReturning() bool { return false }
