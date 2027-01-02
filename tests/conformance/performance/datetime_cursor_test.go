package performance

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// DatetimePost is ordered by a datetime of SQL Server.
type DatetimePost struct {
	ID int64
	At time.Time
}

var DatetimePosts = ant.Fields[DatetimePost]()

func (DatetimePost) Configure(b *ant.ModelBuilder[DatetimePost]) {
	b.Table("conf_datetime_posts")
	b.Key(&DatetimePosts.ID).NotGenerated()
	b.Column(&DatetimePosts.At).Type("datetime")
}

// After pages by a datetime, whose steps of a 300th of a second a time read from it
// has only in milliseconds. Newest first, the same page came back forever (#842).
func TestConformanceAfterOrdersByADatetime(t *testing.T) {
	type db struct {
		ant.Context
		Posts ant.Table[DatetimePost]
	}

	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		app, err := ant.Open[db](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { app.Close() })
		require.NoError(t, app.EnsureCreated(ctx))

		start := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)

		// Ids 1 and 2 share .003, 3 and 4 share .007, and so on.
		for i, ms := range []int{3, 3, 7, 7, 10, 10, 13, 13} {
			require.NoError(t, app.Posts.Insert(ctx, &DatetimePost{
				ID: int64(i + 1),
				At: start.Add(time.Duration(ms) * time.Millisecond),
			}))
		}

		for name, tt := range map[string]struct {
			order []ant.Sort
			want  []int64
		}{
			"newest first": {
				[]ant.Sort{ant.Col(&DatetimePosts.At).Desc(), ant.Col(&DatetimePosts.ID).Asc()},
				[]int64{7, 8, 5, 6, 3, 4, 1, 2},
			},
			"oldest first": {
				[]ant.Sort{ant.Col(&DatetimePosts.At).Asc(), ant.Col(&DatetimePosts.ID).Desc()},
				[]int64{2, 1, 4, 3, 6, 5, 8, 7},
			},
		} {
			for _, size := range []int{1, 2, 3} {
				var got []int64

				cursor := ""

				for range len(tt.want) + 1 {
					page, err := app.Posts.Order(tt.order...).After(ctx, cursor, size)
					require.NoError(t, err)

					for _, p := range page.Items {
						got = append(got, p.ID)
					}

					if cursor = page.Next; cursor == "" {
						break
					}
				}

				require.Equal(t, tt.want, got, "%s, pages of %d", name, size)
			}
		}
	})
}
