package value_handling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// postgres.Array stores a slice in a native array column.
type Item struct {
	ID     int64
	Title  string
	Labels postgres.Array[string]
	Scores postgres.Array[int]
	Flags  postgres.Array[bool]
}

type ItemsDB struct {
	ant.Context
	Items ant.Table[Item]
}

var Items = ant.Fields[Item]()

func TestArrays(t *testing.T) {
	ddl := `CREATE TABLE items (id BIGSERIAL PRIMARY KEY, title TEXT NOT NULL, labels TEXT[], scores INT[], flags BOOL[])`

	fixture.Postgres(
		t,
		"postgres.Array is PostgreSQL's",
		func(t *testing.T, target fixture.Target) {
			db := fixture.OpenWith[ItemsDB](t, target, ddl, ant.WithTracking(true))
			ctx := t.Context()
			stored := func(id int64) *Item {
				got, err := db.Items.NoTracking().Find(ctx, id)
				require.NoError(t, err)

				return got
			}

			t.Run("values round trip", func(t *testing.T) {
				item := &Item{
					Title:  "a",
					Labels: []string{"x", "y"},
					Scores: []int{1, 2},
					Flags:  []bool{true, false},
				}
				require.NoError(t, db.Items.Insert(ctx, item))
				got := stored(item.ID)
				require.Equal(t, item.Labels, got.Labels)
				require.Equal(t, item.Scores, got.Scores)
				require.Equal(t, item.Flags, got.Flags)
			})

			t.Run("text that looks like syntax", func(t *testing.T) {
				hard := []string{"a,b", `quo"te`, `back\slash`, "{brace}", "", " space ", "NULL"}
				item := &Item{Title: "b", Labels: hard}
				require.NoError(t, db.Items.Insert(ctx, item))
				require.Equal(t, postgres.Array[string](hard), stored(item.ID).Labels)
			})

			t.Run("nil is NULL, and empty is empty", func(t *testing.T) {
				item := &Item{Title: "c", Scores: []int{}}
				require.NoError(t, db.Items.Insert(ctx, item))
				got := stored(item.ID)
				require.Nil(t, got.Labels)
				require.NotNil(t, got.Scores)
				require.Empty(t, got.Scores)
			})

			// Other SQL can put a NULL inside an array. No Go value of the slice
			// stands for it, so the read fails and nothing wrong is saved back.
			t.Run("a NULL element is an error", func(t *testing.T) {
				item := &Item{Title: "n"}
				require.NoError(t, db.Items.Insert(ctx, item))

				for _, set := range []string{
					`labels = ARRAY['x', NULL, 'NULL']`,
					`scores = ARRAY[1, NULL]`,
					`flags = ARRAY[true, NULL]`,
				} {
					_, err := ant.Raw[any](
						db,
						`UPDATE items SET labels = NULL, scores = NULL, flags = NULL WHERE id = ?`,
						item.ID,
					).
						Exec(ctx)
					require.NoError(t, err)

					_, err = ant.Raw[any](
						db,
						`UPDATE items SET `+set+` WHERE id = ?`,
						item.ID,
					).Exec(ctx)
					require.NoError(t, err)

					_, err = db.Items.NoTracking().Find(ctx, item.ID)
					require.ErrorContains(t, err, "NULL element", set)
				}
			})

			t.Run("an edit in place is tracked", func(t *testing.T) {
				item := &Item{Title: "d", Scores: []int{1}}
				require.NoError(t, db.Items.Insert(ctx, item))
				item.Scores[0] = 2

				require.NoError(t, db.SaveChanges(ctx))
				require.Equal(t, postgres.Array[int]{2}, stored(item.ID).Scores)
			})
		},
	)
}

// Match runs a full-text search.
func TestFullText(t *testing.T) {
	fixture.Postgres(
		t,
		"full-text search is PostgreSQL's",
		func(t *testing.T, target fixture.Target) {
			db := fixture.Open[fixture.AppDB](t, target)
			ctx := t.Context()
			alice, _, _ := fixture.Seed(t, db)
			require.NoError(t, db.Posts.Insert(ctx,
				&fixture.Post{UserID: alice.ID, Title: "The quick brown fox"},
				&fixture.Post{UserID: alice.ID, Title: "Lazy dogs sleeping"}))

			search := func(query string) []string {
				got, err := ant.Pluck(
					ctx,
					db.Posts.Where(postgres.Match(&fixture.Posts.Title, "english", query)),
					&fixture.Posts.Title,
				)
				require.NoError(t, err)

				return got
			}

			require.Equal(t, []string{"The quick brown fox"}, search("quick fox"))
			require.Equal(t, []string{"Lazy dogs sleeping"}, search("dog"), "stemming applies")
			require.Empty(t, search("quick -fox"))
			require.Empty(t, search("unrelated"))
		},
	)
}

// Match writes its configuration into the statement, so an expression index on
// to_tsvector serves the search. Bound as $1::regconfig, the configuration is
// read only when the statement runs, and the planner never matched the index
// (#173).
func TestFullTextUsesAnExpressionIndex(t *testing.T) {
	fixture.Postgres(
		t,
		"full-text search is PostgreSQL's",
		func(t *testing.T, target fixture.Target) {
			db := fixture.Open[fixture.AppDB](t, target)
			ctx := t.Context()

			_, err := ant.Raw[int](
				db,
				"CREATE INDEX posts_title_search ON posts USING gin (to_tsvector('english', title))",
			).Exec(ctx)
			require.NoError(t, err)

			search := db.Posts.Where(postgres.Match(&fixture.Posts.Title, "english", "fox"))

			text, _, err := search.ToSQL(ctx)
			require.NoError(t, err)

			require.Contains(
				t,
				text,
				`to_tsvector('english'::regconfig, "posts"."title") @@ websearch_to_tsquery('english'::regconfig, $1)`,
			)

			err = db.Tx(ctx, func(tx *fixture.AppDB) error {
				if _, err := ant.Raw[int](
					tx,
					"SET LOCAL enable_seqscan = off",
				).Exec(ctx); err != nil {
					return err
				}

				plan, err := tx.Posts.Where(postgres.Match(&fixture.Posts.Title, "english", "fox")).
					Explain(ctx)
				require.NoError(t, err)
				require.Contains(t, plan, "posts_title_search")

				return nil
			})
			require.NoError(t, err)
		},
	)
}

// A configuration name that could end the literal it is written in, or read as
// a placeholder, is an error, not SQL.
func TestFullTextRefusesABadConfiguration(t *testing.T) {
	fixture.Postgres(
		t,
		"full-text search is PostgreSQL's",
		func(t *testing.T, target fixture.Target) {
			db := fixture.Open[fixture.AppDB](t, target)

			for _, config := range []string{"", "english'::regconfig, title) OR true --", `eng\lish`, "eng?"} {
				_, err := db.Posts.Where(postgres.Match(&fixture.Posts.Title, config, "fox")).
					All(t.Context())
				require.ErrorContains(t, err, "is not a text search configuration name", config)
			}
		},
	)
}

type SearchDocument struct {
	ID     int64
	Title  string
	Vector string
}

type SearchDocumentsDB struct {
	ant.Context
	Documents ant.Table[SearchDocument]
}

var SearchDocuments = ant.Fields[SearchDocument]()

func (SearchDocument) Configure(b *ant.ModelBuilder[SearchDocument]) {
	b.Table("search_documents")

	b.Column(&SearchDocuments.Vector).
		Type("tsvector").
		Generated("to_tsvector('english', title)")
}

func TestFullTextStoredVector(t *testing.T) {
	ddl := `CREATE TABLE search_documents (
		id BIGSERIAL PRIMARY KEY,
		title TEXT NOT NULL,
		vector tsvector GENERATED ALWAYS AS (to_tsvector('english', title)) STORED
	)`

	fixture.Postgres(t, "tsvector is PostgreSQL's", func(t *testing.T, target fixture.Target) {
		db := fixture.OpenWith[SearchDocumentsDB](t, target, ddl, ant.WithTracking(true))
		ctx := t.Context()
		require.NoError(t, db.Documents.Insert(ctx,
			&SearchDocument{Title: "The quick brown fox"},
			&SearchDocument{Title: "Lazy dogs sleeping"}))

		search := func(query string) []string {
			got, err := ant.Pluck(
				ctx,
				db.Documents.Where(postgres.MatchVector(&SearchDocuments.Vector, "english", query)),
				&SearchDocuments.Title,
			)
			require.NoError(t, err)

			return got
		}

		require.Equal(t, []string{"The quick brown fox"}, search("quick fox"))
		require.Empty(t, search("unrelated"))
	})
}
