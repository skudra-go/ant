package querying

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceNullsOrder(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()
		bio := "hello"
		require.NoError(
			t,
			app.Users.Insert(
				ctx,
				&fixture.User{Name: "with", Email: "with@example.com", Bio: &bio},
			),
		)

		require.NoError(
			t,
			app.Users.Insert(ctx, &fixture.User{Name: "without", Email: "without@example.com"}),
		)

		found, err := app.Users.Order(ant.Col(&fixture.Users.Bio).Asc().NullsFirst()).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"without", "with"}, fixture.Names(found))

		found, err = app.Users.Order(ant.Col(&fixture.Users.Bio).Asc().NullsLast()).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"with", "without"}, fixture.Names(found))
	})
}

func TestConformanceRandomOrder(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		found, err := app.Users.Query().OrderByRandom().All(t.Context())
		require.NoError(t, err)
		require.ElementsMatch(t, []string{"alice", "bob", "carol"}, fixture.Names(found))
	})
}

// jrSeed opens the Jr models on target, with two essays and four notes.
func jrSeed(t *testing.T, target testdb.Target) *fixture.JrDB {
	t.Helper()

	ctx := t.Context()

	fixture.JrTables(t, target)

	db, err := ant.Open[fixture.JrDB](ctx, target.Dialect, target.DSN, ant.WithTracking(false))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	one := int64(1)

	require.NoError(
		t,
		db.JrEssays.Insert(
			ctx,
			&fixture.JrEssay{ID: 1, Title: "e1"},
			&fixture.JrEssay{ID: 2, Title: "e2"},
		),
	)

	require.NoError(t, db.JrNotes.Insert(
		ctx,
		&fixture.JrNote{
			ID:        1,
			OwnerType: "essay",
			OwnerID:   1,
			Weight:    1,
		},
		&fixture.JrNote{
			ID:         3,
			OwnerType:  "essay",
			OwnerID:    1,
			Weight:     3,
			ParentType: "note",
			ParentID:   &one,
		},
		&fixture.JrNote{
			ID:         4,
			OwnerType:  "essay",
			OwnerID:    2,
			Weight:     7,
			ParentType: "essay",
			ParentID:   &one,
		},
		&fixture.JrNote{
			ID:        5,
			OwnerType: "video",
			OwnerID:   1,
			Weight:    9,
		},
	))

	return db
}

func jrIDs(notes []*fixture.JrNote) []int64 {
	ids := make([]int64, 0, len(notes))

	for _, n := range notes {
		ids = append(ids, n.ID)
	}

	return ids
}

// An ordered query nested as a subquery, derived table or CTE runs on every
// database: SQL Server refuses an ORDER BY there without OFFSET (error 1033), and
// it cannot change which rows the nested query yields, so it is left out. With
// paging it stays, since it picks the rows (#93).
func TestConformanceNestedOrder(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := jrSeed(t, target)
		byWeight := db.JrNotes.Where(ant.Eq(&fixture.JrNotes.OwnerType, "essay")).
			OrderBy(&fixture.JrNotes.Weight)

		t.Run("exists", func(t *testing.T) {
			essays, err := db.JrEssays.
				Where(
					ant.Exists(
						byWeight.Where(
							ant.EqCol(&fixture.JrNotes.OwnerID, &fixture.JrEssays.ID),
							ant.Gt(&fixture.JrNotes.Weight, int64(5)),
						),
					),
				).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, essays, 1)
			require.Equal(t, int64(2), essays[0].ID)
		})

		t.Run("in a subquery", func(t *testing.T) {
			essays, err := db.JrEssays.
				Where(
					ant.InSub(
						&fixture.JrEssays.ID,
						ant.SubOf(
							byWeight.Where(ant.Gt(&fixture.JrNotes.Weight, int64(5))),
							&fixture.JrNotes.OwnerID,
						),
					),
				).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, essays, 1)
			require.Equal(t, int64(2), essays[0].ID)
		})

		t.Run("as a value", func(t *testing.T) {
			sub := ant.SubOf(
				byWeight.Where(ant.Eq(&fixture.JrNotes.ID, int64(4))),
				&fixture.JrNotes.OwnerID,
			)
			essays, err := db.JrEssays.Where(ant.Col(&fixture.JrEssays.ID).EqExpr(sub.Expr())).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, essays, 1)
			require.Equal(t, int64(2), essays[0].ID)
		})

		t.Run("from", func(t *testing.T) {
			notes, err := db.JrNotes.Query().From(byWeight).OrderBy(&fixture.JrNotes.ID).All(ctx)
			require.NoError(t, err)

			ids := jrIDs(notes)
			require.Equal(t, []int64{1, 3, 4}, ids)
		})

		t.Run("from a CTE", func(t *testing.T) {
			notes, err := db.JrNotes.Query().
				FromCTE("by_weight", byWeight).
				OrderBy(&fixture.JrNotes.ID).
				All(ctx)
			require.NoError(t, err)

			ids := jrIDs(notes)
			require.Equal(t, []int64{1, 3, 4}, ids)
		})

		t.Run("joined", func(t *testing.T) {
			ids, err := ant.JoinSub(db.JrEssays.Query(), byWeight, ant.EqCol(&fixture.JrEssays.ID, &fixture.JrNotes.OwnerID)).
				Select(func(_ *fixture.JrEssay, n *fixture.JrNote) int64 { return n.ID }).
				All(ctx)
			require.NoError(t, err)
			slices.Sort(ids)
			require.Equal(t, []int64{1, 3, 4}, ids)
		})

		t.Run("paged keeps its order", func(t *testing.T) {
			heaviest := db.JrNotes.OrderByDesc(&fixture.JrNotes.Weight).Limit(2)
			notes, err := db.JrNotes.Query().From(heaviest).OrderBy(&fixture.JrNotes.ID).All(ctx)
			require.NoError(t, err)

			ids := jrIDs(notes)
			require.Equal(t, []int64{4, 5}, ids, "the two heaviest notes")
		})
	})
}

// DISTINCT with paging and no order, or with NULLS FIRST and NULLS LAST, runs on
// SQL Server, which refuses an ORDER BY item outside a DISTINCT select list
// (error 145) (#95).
func TestConformanceDistinctOrder(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := jrSeed(t, target)

		t.Run("paged with no order", func(t *testing.T) {
			notes, err := db.JrNotes.Distinct().Column(&fixture.JrNotes.OwnerType).Limit(5).All(ctx)
			require.NoError(t, err)

			types := make([]string, 0, len(notes))

			for _, n := range notes {
				types = append(types, n.OwnerType)
			}

			require.ElementsMatch(t, []string{"essay", "video"}, types)
		})

		parents := func(t *testing.T, q *ant.Query[fixture.JrNote]) []*int64 {
			t.Helper()

			notes, err := q.All(ctx)
			require.NoError(t, err)

			out := make([]*int64, 0, len(notes))

			for _, n := range notes {
				out = append(out, n.ParentID)
			}

			return out
		}

		one := int64(1)
		distinct := db.JrNotes.Distinct().Column(&fixture.JrNotes.ParentID)
		parent := ant.Col(&fixture.JrNotes.ParentID)

		t.Run("NULLs where the database puts them", func(t *testing.T) {
			require.Equal(
				t,
				[]*int64{nil, &one},
				parents(t, distinct.Order(parent.Asc().NullsFirst())),
			)

			require.Equal(
				t,
				[]*int64{&one, nil},
				parents(t, distinct.Order(parent.Desc().NullsLast())),
			)

			require.Equal(
				t,
				[]*int64{nil, &one},
				parents(t, distinct.Order(parent.Asc().NullsFirst()).Limit(5)),
			)
		})

		t.Run("NULLs moved", func(t *testing.T) {
			if target.Name == "sqlserver" {
				for _, q := range []*ant.Query[fixture.JrNote]{
					distinct.Order(parent.Asc().NullsLast()),
					distinct.Order(parent.Desc().NullsFirst()),
				} {
					_, err := q.All(ctx)
					require.ErrorIs(t, err, ant.ErrUnsupported)
					require.ErrorContains(t, err, "SELECT DISTINCT")
				}

				return
			}

			require.Equal(
				t,
				[]*int64{&one, nil},
				parents(t, distinct.Order(parent.Asc().NullsLast())),
			)

			require.Equal(
				t,
				[]*int64{nil, &one},
				parents(t, distinct.Order(parent.Desc().NullsFirst())),
			)
		})

		t.Run("NULLs moved without DISTINCT", func(t *testing.T) {
			q := db.JrNotes.Column(&fixture.JrNotes.ParentID).
				Order(parent.Asc().NullsLast(), ant.Col(&fixture.JrNotes.ID).Asc())
			require.Equal(t, []*int64{&one, &one, nil, nil}, parents(t, q))

			q = db.JrNotes.Column(&fixture.JrNotes.ParentID).
				Order(parent.Desc().NullsFirst(), ant.Col(&fixture.JrNotes.ID).Asc())
			require.Equal(t, []*int64{nil, nil, &one, &one}, parents(t, q))
		})
	})
}
