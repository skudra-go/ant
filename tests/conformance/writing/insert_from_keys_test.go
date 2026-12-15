package writing

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// GeneratedTag's key is made in Go, which one INSERT ... SELECT cannot call
// once per row.
type GeneratedTag struct {
	ID    string
	Title string
}

func (GeneratedTag) Configure(b *ant.ModelBuilder[GeneratedTag]) {
	ant.GenerateKey(b, &GeneratedTags.ID, uuid.NewString)
}

var GeneratedTags = ant.Fields[GeneratedTag]()

type GeneratedTagsDB struct {
	ant.Context
	Users ant.Table[fixture.User]
	Tags  ant.Table[GeneratedTag]
}

// InsertFrom and Merge's insert refuse to leave out a key GenerateKey makes,
// before anything is sent: the insert failed on the key, and SQLite stored
// NULL keys that no Find reaches (#447). Mapped, the key is used.
func TestConformanceInsertFromNeedsAGeneratedKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "ann", 30, "bob", 40)

		db, err := ant.Open[GeneratedTagsDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))

		n, err := db.Tags.InsertFrom(
			ctx,
			ant.Project[GeneratedTag](
				db.Users.Query(),
				ant.Into(&GeneratedTags.Title, &fixture.Users.Name),
			),
		)
		require.ErrorContains(t, err, "GeneratedTag.ID is made in Go by GenerateKey")
		require.Zero(t, n)

		count, err := db.Tags.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, count, "nothing was sent")

		n, err = db.Tags.InsertFrom(
			ctx,
			ant.Project[GeneratedTag](
				db.Users.Query(),
				ant.Into(&GeneratedTags.ID, &fixture.Users.Email),
				ant.Into(&GeneratedTags.Title, &fixture.Users.Name),
			),
		)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		if !dialect.Supports(target.Dialect, dialect.Merge) {
			return
		}

		_, err = ant.Merge(&db.Tags, db.Users.Query(), ant.EqCol(&GeneratedTags.Title, &fixture.Users.Name)).
			WhenNotMatched(ant.Into(&GeneratedTags.Title, &fixture.Users.Name)).
			Exec(ctx)
		require.ErrorContains(t, err, "GeneratedTag.ID is made in Go by GenerateKey")
	})
}
