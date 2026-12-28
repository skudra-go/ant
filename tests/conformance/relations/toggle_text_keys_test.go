package relations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type ToggleArticle struct {
	ID   int64
	Tags []ToggleTag
}

type ToggleTag struct {
	Code string
}

var (
	ToggleArticles = ant.Fields[ToggleArticle]()
	ToggleTags     = ant.Fields[ToggleTag]()
)

func (ToggleArticle) Configure(b *ant.ModelBuilder[ToggleArticle]) {
	b.Key(&ToggleArticles.ID).NotGenerated()
	b.ManyToMany(&ToggleArticles.Tags).Through("toggle_article_tags")
}

func (ToggleTag) Configure(b *ant.ModelBuilder[ToggleTag]) { b.Key(&ToggleTags.Code) }

type ToggleDB struct {
	ant.Context
	Articles ant.Table[ToggleArticle]
	Tags     ant.Table[ToggleTag]
}

// A text key that differs in case is the same key to these databases, so Toggle
// must not link again what it just unlinked (#810).
func TestToggleMatchesTextKeysAsTheDatabaseDoes(t *testing.T) {
	testdb.ForOnly(
		t,
		[]string{"mysql", "mariadb", "sqlserver"},
		func(t *testing.T, target testdb.Target) {
			target.Connect(t)
			ctx := t.Context()
			db, err := ant.Wrap[ToggleDB](target.Dialect, target.DB)
			require.NoError(t, err)
			require.NoError(t, db.EnsureCreated(ctx))

			for _, code := range []string{"go", "sql", "web"} {
				require.NoError(t, db.Tags.Insert(ctx, &ToggleTag{Code: code}))
			}

			article := &ToggleArticle{ID: 1}
			require.NoError(t, db.Articles.Insert(ctx, article))

			tag := func(code string) *ToggleTag { return &ToggleTag{Code: code} }

			linked := func() []string {
				t.Helper()

				tags, err := ant.Related(db, article, &ToggleArticles.Tags).
					OrderBy(&ToggleTags.Code).
					All(ctx)
				require.NoError(t, err)

				out := []string{}

				for _, tag := range tags {
					out = append(out, tag.Code)
				}

				return out
			}

			toggle := func(tags ...*ToggleTag) {
				t.Helper()
				require.NoError(t, ant.Toggle(ctx, db, article, &ToggleArticles.Tags, tags...))
			}

			toggle(tag("go"))
			require.Equal(t, []string{"go"}, linked())

			toggle(tag("GO"))
			require.Empty(t, linked(), "another spelling unlinks it")

			toggle(tag("GO"))
			require.Equal(t, []string{"go"}, linked(), "and links it")

			toggle(tag("Go"), tag("SQL"), tag("web"))
			require.Equal(t, []string{"sql", "web"}, linked(), "only the others are added")

			toggle(tag("sql"), tag("SQL"), tag("go"))
			require.Equal(t, []string{"go", "web"}, linked(), "one key spelled twice is one key")
		},
	)
}
