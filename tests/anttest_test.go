package tests

import (
	"context"
	"embed"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/anttest"
	"github.com/skudra-go/ant/internal/testdb"
)

// Times are written without T and Z, which MySQL and MariaDB do not read.
//
//go:embed testdata/anttest
var fixtures embed.FS

// Load writes plain INSERTs, quoted the way the context's database quotes.
func TestConformanceAnttestLoad(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		// In a transaction, which is how Isolate hands a context over.
		app := anttest.Isolate(t, openApp(t, target))

		anttest.Load(
			t,
			app,
			fixtures,
			"testdata/anttest/users.json",
			"testdata/anttest/posts.json",
		)

		post, err := app.Posts.IncludeOne(&Posts.User).First(t.Context())
		require.NoError(t, err)
		require.Equal(t, "From a file", post.Title)
		require.True(t, post.Published)
		require.Equal(t, "Ada", post.User.Name)
		require.Equal(t, 36, post.User.Age)
		require.Equal(t, 2026, post.User.CreatedAt.UTC().Year())
	})
}

// The files give keys the database would generate. The next row a test inserts
// takes a key past them: PostgreSQL's sequence is moved on, and SQL Server takes
// explicit values into an IDENTITY column (#428).
func TestConformanceAnttestLoadKeepsGeneratedKeysAhead(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		for _, isolated := range []bool{true, false} {
			t.Run(
				map[bool]string{true: "in Isolate", false: "outside a transaction"}[isolated],
				func(t *testing.T) {
					app := openApp(t, target)

					if isolated {
						app = anttest.Isolate(t, app)
					} else {
						t.Cleanup(func() {
							_, _ = app.Posts.Unfiltered().Delete(context.Background())
							_, _ = app.Users.Unfiltered().Delete(context.Background())
						})
					}

					anttest.Load(
						t,
						app,
						fixtures,
						"testdata/anttest/users.json",
						"testdata/anttest/posts.json",
					)

					grace := &User{Name: "Grace", Email: "grace@example.com", Age: 40}
					require.NoError(t, app.Users.Insert(ctx, grace))
					require.Greater(t, grace.ID, int64(1), "past the key the file gave")

					post := &Post{UserID: grace.ID, Title: "After the fixtures"}
					require.NoError(t, app.Posts.Insert(ctx, post))
					require.Greater(t, post.ID, int64(1))
				},
			)
		}
	})
}
