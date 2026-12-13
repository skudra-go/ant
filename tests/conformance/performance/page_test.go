package performance

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Article is the row this test pages through.
type Article struct {
	ID    int64
	Title string
}

func (Article) Configure(b *ant.ModelBuilder[Article]) { b.Table("articles") }

var Articles = ant.Fields[Article]()

// ArticleDB holds the table under test.
type ArticleDB struct {
	ant.Context
	Articles ant.Table[Article]
}

func TestPageNumberPastTheEnd(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := context.Background()

		_, err := target.DB.ExecContext(
			ctx,
			`CREATE TABLE articles (id BIGINT PRIMARY KEY, title VARCHAR(100) NOT NULL)`,
		)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), `DROP TABLE articles`)
		})

		db, err := ant.Open[ArticleDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		require.NoError(t, db.Articles.Insert(ctx, &Article{ID: 1, Title: "first"}))
		require.NoError(t, db.Articles.Insert(ctx, &Article{ID: 2, Title: "second"}))

		// A page number from ?page=..., far past the last page.
		for _, c := range []struct{ number, size int }{
			{1<<62 + 1, 4}, // (number-1)*size wraps to 0
			{1<<62 + 1, 2}, // wraps to a negative offset
		} {
			page, err := db.Articles.Query().OrderBy(&Articles.ID).Page(ctx, c.number, c.size)
			if err != nil {
				require.ErrorIs(t, err, ant.ErrPaging, "page %d size %d", c.number, c.size)

				continue
			}

			require.Empty(
				t,
				page.Items,
				"page %d size %d returned rows of another page",
				c.number,
				c.size,
			)
		}
	})
}
