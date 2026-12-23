package planned

import (
	"testing"

	"github.com/skudra-go/ant/schema"
	"github.com/stretchr/testify/require"
)

var orders = schema.Ref{Name: "orders"}

// Names that swap go through a temporary one, which is one rename from the name
// before the plan to the one after. Another table's renames are left out.
func TestRenames(t *testing.T) {
	changes := []schema.Change{
		schema.RenameTable{Table: schema.Ref{Name: "order"}, To: "orders"},
		schema.RenameColumn{Table: orders, From: "a", To: "ant_tmp"},
		schema.RenameColumn{Table: schema.Ref{Schema: "old", Name: "orders"}, From: "x", To: "y"},
		schema.RenameColumn{Table: orders, From: "b", To: "a"},
		schema.RenameColumn{Table: orders, From: "ant_tmp", To: "b"},
		schema.RenameColumn{Table: orders, From: "price", To: "cost"},
	}

	renames := Renames(changes, orders)

	require.Equal(
		t,
		[]Rename{
			{From: "a", To: "b", Steps: []int{1, 4}},
			{From: "b", To: "a", Steps: []int{3}},
			{From: "price", To: "cost", Steps: []int{5}},
		},
		renames,
	)

	require.Equal(t, []string{"a", "b", "b", "a", "price", "cost"}, Names(renames))
	require.Empty(t, Renames(changes, schema.Ref{Name: "lines"}))
}

// A check, an index or a key is followed by its name through what the plan does
// to it, and only the changes from start on are for the caller to replace.
func TestFollow(t *testing.T) {
	lines := schema.Ref{Name: "lines"}

	changes := []schema.Change{
		schema.DropForeignKey{Table: orders, Key: &schema.ForeignKey{Name: "early"}},
		schema.RenameConstraint{Table: orders, From: "one", To: "two"},
		schema.RenameColumn{Table: orders, From: "price", To: "cost"}, // start
		schema.DropConstraint{Table: lines, Name: "late"},
		schema.DropConstraint{Table: orders, Name: "late"},
		schema.RenameIndex{Table: orders, From: "idx", To: "idx2"},
		schema.RenameConstraint{Table: orders, From: "two", To: "three"},
		schema.DropIndex{Table: orders, Index: &schema.Index{Name: "gone"}},
		schema.DropPrimaryKey{Table: orders, Key: &schema.Key{Name: "pkey"}},
		// One that takes a name that is free by then is another check.
		schema.RenameConstraint{Table: orders, From: "other", To: "late"},
		schema.DropConstraint{Table: orders, Name: "late"},
	}

	for name, want := range map[string]Fate{
		"kept":  {Now: "kept", Last: "kept"},
		"early": {},
		"one":   {Now: "two", Last: "three", Steps: []int{6}},
		"late":  {Now: "late", Steps: []int{4}},
		"idx":   {Now: "idx", Last: "idx2", Steps: []int{5}},
		"gone":  {Now: "gone", Steps: []int{7}},
		"pkey":  {Now: "pkey", Steps: []int{8}},
		"other": {Now: "other", Steps: []int{9, 10}},
	} {
		require.Equal(t, want, Follow(changes, orders, name, 2), name)
	}
}

func TestColumn(t *testing.T) {
	changes := []schema.Change{
		schema.AlterColumn{
			Table: schema.Ref{Name: "lines"},
			From:  &schema.Column{Name: "total"},
			To:    &schema.Column{Name: "total"},
		},
		schema.DropColumn{Table: orders, Column: &schema.Column{Name: "note"}},
		schema.AlterColumn{
			Table: orders,
			From:  &schema.Column{Name: "total"},
			To:    &schema.Column{Name: "total"},
		},
	}

	for name, want := range map[string][2]int{
		"total": {2, -1},
		"note":  {-1, 1},
		"price": {-1, -1},
	} {
		alter, drop := Column(changes, orders, name)
		require.Equal(t, want, [2]int{alter, drop}, name)
	}
}
