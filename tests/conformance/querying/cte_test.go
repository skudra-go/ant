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

// Folder is a tree whose relations have conditions, and a graph through a join
// table.
type Folder struct {
	ID       int64
	ParentID *int64
	Name     string
	Hidden   bool
	Parent   *Folder
	Visible  []Folder
	Newest   *Folder
	Links    []Folder
}

func (Folder) Configure(b *ant.ModelBuilder[Folder]) {
	b.Table("conf_folders")
	b.BelongsTo(&Folders.Parent).ForeignKey(&Folders.ParentID).Where(ant.Eq(&Folders.Hidden, false))
	b.HasMany(&Folders.Visible).ForeignKey(&Folders.ParentID).Where(ant.Eq(&Folders.Hidden, false))
	b.HasOne(&Folders.Newest).ForeignKey(&Folders.ParentID).Latest(&Folders.ID)
	b.ManyToMany(&Folders.Links).Through("conf_folder_links").PivotColumns("from_id", "to_id")
}

type FolderDB struct {
	ant.Context
	Folders ant.Table[Folder]
}

var Folders = ant.Fields[Folder]()

// Recursive applies the relation's conditions to every row it reaches, as
// Include does, and refuses a relation that is not a plain foreign key (#727).
func TestConformanceRecursiveRelationScope(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		hidden := "BOOLEAN"

		if target.Name == "sqlserver" {
			hidden = "BIT"
		}

		_, err := target.DB.ExecContext(ctx, `CREATE TABLE conf_folders (
			id BIGINT PRIMARY KEY,
			parent_id BIGINT NULL,
			name VARCHAR(20) NOT NULL,
			hidden `+hidden+` NOT NULL)`)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE conf_folders")
		})

		db, err := ant.Open[FolderDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		_, err = db.Folders.InsertMany(ctx, []*Folder{
			{ID: 1, Name: "root", Hidden: true},
			{ID: 2, ParentID: new(int64(1)), Name: "docs"},
			{
				ID:       3,
				ParentID: new(int64(1)),
				Name:     "trash",
				Hidden:   true,
			},
			{ID: 4, ParentID: new(int64(2)), Name: "drafts"},
			{ID: 5, ParentID: new(int64(3)), Name: "old"},
		})
		require.NoError(t, err)

		from := func(id int64) *ant.Query[Folder] {
			return db.Folders.Where(ant.Eq(&Folders.ID, id))
		}

		names := func(q *ant.Query[Folder]) []string {
			t.Helper()

			got, err := ant.Pluck(ctx, q.OrderBy(&Folders.Name), &Folders.Name)
			require.NoError(t, err)

			return got
		}

		require.Equal(
			t,
			[]string{"docs", "drafts", "root"},
			names(from(1).Recursive(&Folders.Visible)),
			"neither a hidden row nor what is under it, and the start stays",
		)

		require.Equal(t, []string{"docs", "drafts"}, names(from(4).RecursiveOne(&Folders.Parent)))

		n, err := from(1).Recursive(&Folders.Visible).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 3, n)

		_, err = from(1).Recursive(&Folders.Links).All(ctx)
		require.ErrorIs(t, err, ant.ErrNotImplemented)
		require.ErrorContains(t, err, "Folder.Links goes through a join table")

		_, err = from(1).RecursiveOne(&Folders.Newest).All(ctx)
		require.ErrorIs(t, err, ant.ErrNotImplemented)
		require.ErrorContains(t, err, "Folder.Newest picks one row")
	})
}

// Recursive reads the columns it follows the relation by, though Column or Omit
// left them out (#780).
func TestConformanceRecursiveReadsItsKeys(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		target.Connect(t)

		db, err := ant.Wrap[fixture.NodeDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		root := &fixture.Node{Name: "root"}
		require.NoError(t, db.Nodes.Insert(ctx, root))

		kid := &fixture.Node{Name: "kid", ParentID: &root.ID}
		require.NoError(t, db.Nodes.Insert(ctx, kid))

		nodes := fixture.Nodes
		top := db.Nodes.Where(ant.Eq(&nodes.Name, "root"))
		leaf := db.Nodes.Where(ant.Eq(&nodes.Name, "kid"))

		for name, c := range map[string]struct {
			query *ant.Query[fixture.Node]
			want  []*fixture.Node
		}{
			"children, Column": {
				top.Column(&nodes.Name).Recursive(&nodes.Children),
				[]*fixture.Node{{ID: kid.ID, Name: "kid"}, {ID: root.ID, Name: "root"}},
			},
			"children, Omit": {
				top.Omit(&nodes.ID).Recursive(&nodes.Children),
				[]*fixture.Node{kid, root},
			},
			"parent, Column": {
				leaf.Column(&nodes.Name).RecursiveOne(&nodes.Parent),
				[]*fixture.Node{kid, root},
			},
			"parent, Omit": {
				leaf.Omit(&nodes.ParentID).RecursiveOne(&nodes.Parent),
				[]*fixture.Node{kid, root},
			},
		} {
			t.Run(name, func(t *testing.T) {
				rows, err := c.query.OrderBy(&nodes.Name).All(ctx)
				require.NoError(t, err)
				require.Equal(t, c.want, rows)
			})
		}

		only, err := top.Column(&nodes.Name).Recursive(&nodes.Children).
			Column(&nodes.Name).OrderBy(&nodes.Name).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []*fixture.Node{{Name: "kid"}, {Name: "root"}}, only)

		_, err = top.Update(ctx, ant.Set(&nodes.ParentID, &kid.ID))
		require.NoError(t, err)

		rows, err := leaf.Column(&nodes.Name).RecursiveOne(&nodes.Parent).All(ctx)
		require.NoError(t, err)
		require.Len(t, rows, 2, "a cycle ends, though Column left the key out")

		raw := ant.FromRaw[fixture.Node](db, "SELECT * FROM conf_nodes").
			Where(ant.Eq(&nodes.Name, "kid"))

		rows, err = raw.Column(&nodes.Name).
			RecursiveOne(&nodes.Parent).
			OrderBy(&nodes.Name).
			All(ctx)
		require.NoError(t, err)

		require.Equal(
			t,
			[]*fixture.Node{
				{ID: kid.ID, ParentID: &root.ID, Name: "kid"},
				{ID: root.ID, ParentID: &kid.ID, Name: "root"},
			},
			rows,
		)
	})
}

// The type of a Morph relation is read from the rows a step starts from, so
// RecursiveOne reads it though Column or Omit left it out (#780).
func TestConformanceRecursiveReadsItsMorphType(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		target.Connect(t)

		db, err := ant.Wrap[fixture.JrDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		top := &fixture.JrNote{OwnerType: "essay", Weight: 1}
		require.NoError(t, db.JrNotes.Insert(ctx, top))

		reply := &fixture.JrNote{Weight: 2, ParentType: "note", ParentID: &top.ID}
		require.NoError(t, db.JrNotes.Insert(ctx, reply))

		other := &fixture.JrNote{Weight: 3, ParentType: "video", ParentID: &top.ID}
		require.NoError(t, db.JrNotes.Insert(ctx, other))

		notes := fixture.JrNotes

		weights := func(q *ant.Query[fixture.JrNote]) []int64 {
			t.Helper()

			got, err := ant.Pluck(
				ctx,
				q.RecursiveOne(&notes.Parent).OrderBy(&notes.Weight),
				&notes.Weight,
			)
			require.NoError(t, err)

			return got
		}

		from := func(n *fixture.JrNote) *ant.Query[fixture.JrNote] {
			return db.JrNotes.Where(ant.Eq(&notes.ID, n.ID))
		}

		require.Equal(t, []int64{1, 2}, weights(from(reply).Column(&notes.Weight)))
		require.Equal(t, []int64{1, 2}, weights(from(reply).Omit(&notes.ParentType)))
		require.Equal(t, []int64{3}, weights(from(other).Column(&notes.Weight)))
	})
}

// ScoredNode is a tree with a field that only a query fills.
type ScoredNode struct {
	ID       int64
	ParentID *int64
	Score    int64 `ant:"computed"`
	Children []ScoredNode
}

func (ScoredNode) Configure(b *ant.ModelBuilder[ScoredNode]) {
	b.HasMany(&ScoredNodes.Children).ForeignKey(&ScoredNodes.ParentID)
}

type ScoredNodeDB struct {
	ant.Context
	Nodes ant.Table[ScoredNode]
}

var ScoredNodes = ant.Fields[ScoredNode]()

// Recursive computes a field for the rows it reaches as for those it starts
// from, and refuses one that only the source of From computed (#780).
func TestConformanceRecursiveComputedColumns(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		target.Connect(t)

		db, err := ant.Wrap[ScoredNodeDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		root := &ScoredNode{}
		require.NoError(t, db.Nodes.Insert(ctx, root))

		kid := &ScoredNode{ParentID: &root.ID}
		require.NoError(t, db.Nodes.Insert(ctx, kid))

		nodes := ScoredNodes
		id := ant.Coalesce(&nodes.ID, 0)
		scored := db.Nodes.With(&nodes.Score, id).Where(ant.Eq(&nodes.ID, root.ID))

		want := []*ScoredNode{
			{ID: root.ID, Score: root.ID},
			{ID: kid.ID, ParentID: &root.ID, Score: kid.ID},
		}

		rows, err := scored.Recursive(&nodes.Children).OrderBy(&nodes.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, want, rows)

		derived := db.Nodes.Query().From(scored)

		_, err = scored.Recursive(&nodes.Children).Recursive(&nodes.Children).All(ctx)
		require.ErrorContains(t, err, "With again")

		for name, query := range map[string]*ant.Query[ScoredNode]{
			"inherited":     derived,
			"Column after":  derived.Column(&nodes.Score),
			"Column before": db.Nodes.Column(&nodes.Score).From(scored),
		} {
			_, err = query.Recursive(&nodes.Children).All(ctx)
			require.ErrorIs(t, err, ant.ErrNotImplemented, name)
			require.ErrorContains(t, err, "ScoredNode.Score", name)
		}

		rows, err = derived.Column(&nodes.ParentID).Column(&nodes.Score).With(&nodes.Score, id).
			Recursive(&nodes.Children).OrderBy(&nodes.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, want, rows)

		rows, err = derived.With(&nodes.Score, id).Recursive(&nodes.Children).
			OrderBy(&nodes.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, want, rows)

		rows, err = derived.Omit(&nodes.Score).Recursive(&nodes.Children).
			OrderBy(&nodes.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []*ScoredNode{{ID: root.ID}, {ID: kid.ID, ParentID: &root.ID}}, rows)
	})
}
