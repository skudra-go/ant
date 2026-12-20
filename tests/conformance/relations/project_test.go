package relations

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// A projection reads NULL into a field whose type can't hold it as the zero
// value, as MaxOf does: a column of a left join's side for a row with no
// match, and an aggregate over no rows. A pointer or an sql.Null field, or
// ant.Nullable, keeps the NULL (#164).
func TestConformanceProjectionReadsNullAsZero(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()
		users := fixture.SeedUsers(t, app, "alice", 30, "bob", 25)
		require.NoError(
			t,
			app.Posts.Insert(
				ctx,
				&fixture.Post{UserID: users[0].ID, Title: "hello", Published: true},
			),
		)

		t.Run("a left join's side", func(t *testing.T) {
			type row struct {
				Name      string
				Title     string
				Published bool
				Posted    time.Time
				PostID    int64
				Bio       *string
			}

			R := ant.Fields[row]()
			got, err := ant.Project[row](
				app.Users.LeftJoinMany(&fixture.Users.Posts).OrderBy(&fixture.Users.Name),
				ant.Into(&R.Name, &fixture.Users.Name),
				ant.Into(&R.Title, &fixture.Posts.Title),
				ant.Into(&R.Published, &fixture.Posts.Published),
				ant.Into(&R.Posted, &fixture.Posts.CreatedAt),
				ant.Into(&R.PostID, &fixture.Posts.ID),
				ant.Into(&R.Bio, &fixture.Users.Bio),
			).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, got, 2)
			require.Equal(t, "hello", got[0].Title)
			require.True(t, got[0].Published)
			require.Equal(t, row{Name: "bob"}, got[1], "bob has no post")
		})

		t.Run("grouped", func(t *testing.T) {
			type top struct {
				Name   string
				Newest int64
				Count  int64
			}

			T := ant.Fields[top]()
			got, err := ant.Project[top](
				app.Users.LeftJoinMany(&fixture.Users.Posts).GroupBy(&fixture.Users.Name),
				ant.Into(&T.Name, &fixture.Users.Name),
				ant.IntoExpr(&T.Newest, ant.Max(&fixture.Posts.ID)),
				ant.IntoExpr(&T.Count, ant.CountNonNull(&fixture.Posts.ID)),
			).
				All(ctx)
			require.NoError(t, err)
			slices.SortFunc(got, func(a, b top) int { return strings.Compare(a.Name, b.Name) })
			require.Len(t, got, 2)
			require.NotZero(t, got[0].Newest)
			require.Equal(t, top{Name: "bob"}, got[1], "Max over no posts is zero")
		})

		t.Run("no rows", func(t *testing.T) {
			type totals struct {
				Most  int64
				Sum   int
				Avg   float64
				First string
				When  time.Time
			}

			S := ant.Fields[totals]()
			got, err := ant.Project[totals](
				app.Users.Where(ant.Eq(&fixture.Users.ID, int64(-1))),
				ant.IntoExpr(&S.Most, ant.Max(&fixture.Users.ID)),
				ant.IntoExpr(&S.Sum, ant.Sum(&fixture.Users.Age)),
				ant.IntoExpr(&S.Avg, ant.Avg(&fixture.Users.Age)),
				ant.IntoExpr(&S.First, ant.Min(&fixture.Users.Name)),
				ant.IntoExpr(&S.When, ant.Max(&fixture.Users.CreatedAt)),
			).
				First(ctx)
			require.NoError(t, err)
			require.Equal(t, totals{}, *got)
		})

		t.Run("a type with a Scanner", func(t *testing.T) {
			db := fixture.OpenTickets(t, target)

			type money struct{ Most decimal.Decimal }

			M := ant.Fields[money]()
			got, err := ant.Project[money](
				db.Tickets.Query(),
				ant.IntoExpr(&M.Most, ant.Max(&fixture.Tickets.Amount)),
			).
				First(ctx)
			require.NoError(t, err)
			require.True(t, got.Most.IsZero())
		})

		t.Run("a raw read still refuses NULL", func(t *testing.T) {
			type plain struct {
				ID   int64
				Name string
			}

			_, err := ant.Raw[plain](app, "SELECT 1 AS id, NULL AS name").All(ctx)
			require.Error(t, err, "a NULL where the type has none is a mistake to report")
		})
	})
}
