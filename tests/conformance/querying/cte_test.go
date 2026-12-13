package querying

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Recursive gives each row it reaches once, ends a cycle in the data, and goes
// as deep as the data does. SQL Server, which joins a recursive WITH only with
// UNION ALL and stops at 100 levels, carries the path to each row instead, and
// Count and Exists move the WITH out of their subquery, where it cannot go.
func TestConformanceRecursive(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		_, err := target.DB.ExecContext(ctx, `CREATE TABLE conf_nodes (
			id BIGINT PRIMARY KEY,
			parent_id BIGINT NULL,
			name VARCHAR(20) NOT NULL)`)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE conf_nodes")
		})

		db, err := ant.Open[fixture.NodeDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		nodes := []*fixture.Node{
			{ID: 1, Name: "root"},
			{ID: 2, ParentID: new(int64(1)), Name: "a"},
			{ID: 3, ParentID: new(int64(1)), Name: "b"},
			{ID: 4, ParentID: new(int64(2)), Name: "a1"},
			{ID: 5, ParentID: new(int64(6)), Name: "c1"},
			{ID: 6, ParentID: new(int64(5)), Name: "c2"},
		}

		// A chain deeper than SQL Server's default limit of 100 levels.
		const deep = 150
		for i := range deep {
			n := &fixture.Node{ID: int64(100 + i), Name: fmt.Sprintf("d%d", i)}

			if i > 0 {
				n.ParentID = new(int64(99 + i))
			}

			nodes = append(nodes, n)
		}

		_, err = db.Nodes.InsertMany(ctx, nodes)
		require.NoError(t, err)

		named := func(q *ant.Query[fixture.Node]) []string {
			t.Helper()

			got, err := q.OrderBy(&fixture.Nodes.Name).All(ctx)
			require.NoError(t, err)

			out := make([]string, len(got))

			for i, n := range got {
				out[i] = n.Name
			}

			return out
		}

		down := func(ids ...int64) *ant.Query[fixture.Node] {
			return db.Nodes.Where(ant.In(&fixture.Nodes.ID, ids...)).
				Recursive(&fixture.Nodes.Children)
		}

		up := func(ids ...int64) *ant.Query[fixture.Node] {
			return db.Nodes.Where(ant.In(&fixture.Nodes.ID, ids...)).
				RecursiveOne(&fixture.Nodes.Parent)
		}

		require.Equal(t, []string{"a", "a1", "b", "root"}, named(down(1)))

		require.Equal(
			t,
			[]string{"a", "a1", "b", "root"},
			named(down(1, 2)),
			"two starts, one tree",
		)

		require.Equal(t, []string{"c1", "c2"}, named(down(5)), "a cycle ends")
		require.Equal(t, []string{"a", "a1", "root"}, named(up(4)))
		require.Equal(t, []string{"a", "a1", "b", "root"}, named(up(4, 3)), "two starts, one root")
		require.Equal(t, []string{"c1", "c2"}, named(up(6)), "a cycle ends going up")

		n, err := down(1, 2).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 4, n)

		n, err = down(100).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, deep, n, "deeper than 100 levels")

		n, err = down(1, 2).OrderBy(&fixture.Nodes.ID).Limit(3).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 3, n, "a paged Count")

		found, err := down(5).Where(ant.Eq(&fixture.Nodes.Name, "c2")).Exists(ctx)
		require.NoError(t, err)
		require.True(t, found)

		found, err = down(1).Where(ant.Eq(&fixture.Nodes.Name, "c2")).Exists(ctx)
		require.NoError(t, err)
		require.False(t, found)

		first, err := down(1).OrderByDesc(&fixture.Nodes.Name).First(ctx)
		require.NoError(t, err)
		require.Equal(t, "root", first.Name)

		fromCTE := db.Nodes.Query().
			FromCTE("named", db.Nodes.Where(ant.Like(&fixture.Nodes.Name, "c%")))

		found, err = fromCTE.Exists(ctx)
		require.NoError(t, err)
		require.True(t, found, "Exists on FromCTE")

		n, err = fromCTE.Distinct().Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n, "Count with Distinct on FromCTE")

		n, err = fromCTE.OrderBy(&fixture.Nodes.ID).Offset(1).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n, "a paged Count on FromCTE")
	})
}
