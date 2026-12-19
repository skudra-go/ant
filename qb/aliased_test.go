package qb_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/qb"
)

// Aliased requalifies the table's columns in every node that holds an
// expression, and leaves other tables' columns and nested SELECTs alone.
func TestAliasedReachesEveryNode(t *testing.T) {
	table := &qb.TableRef{Name: "posts"}
	other := &qb.TableRef{Name: "users"}
	col := qb.Column{Table: table, Name: "title"}
	want := qb.Column{Table: table, Alias: "ant_related", Name: "title"}
	outer := qb.Column{Table: other, Name: "name"}
	param := qb.Param{Value: 1}
	sub := &qb.Select{Where: []qb.Cond{qb.IsNull{Left: col}}}

	window := func(c qb.Expr) qb.Expr {
		return qb.Func{
			Name:   "COUNT",
			Args:   []qb.Expr{c},
			Filter: []qb.Cond{qb.IsNull{Left: c}},
			Over: &qb.Window{
				PartitionBy: []qb.Expr{c},
				OrderBy:     []qb.Order{{Value: c, Desc: true}},
			},
		}
	}

	shapes := map[string]func(c qb.Expr) qb.Cond{
		"compare": func(c qb.Expr) qb.Cond {
			return qb.Compare{Left: c, Op: qb.OpEq, Right: outer}
		},
		"function": func(c qb.Expr) qb.Cond {
			return qb.Compare{Left: qb.Func{Name: "LOWER", Args: []qb.Expr{c}}, Right: param}
		},
		"window and filter": func(c qb.Expr) qb.Cond {
			return qb.Compare{Left: window(c), Right: param}
		},
		"json value": func(c qb.Expr) qb.Cond {
			return qb.IsNull{Left: qb.JSONValue{Doc: c, Path: []string{"a"}}}
		},
		"json length": func(c qb.Expr) qb.Cond {
			return qb.Compare{Left: qb.JSONLength{Doc: c}, Right: param}
		},
		"json has key": func(c qb.Expr) qb.Cond {
			return qb.JSONHasKey{Doc: c, Key: "a"}
		},
		"json contains": func(c qb.Expr) qb.Cond {
			return qb.JSONContains{Doc: c, Text: "1"}
		},
		"binary": func(c qb.Expr) qb.Cond {
			return qb.Compare{Left: qb.Binary{Left: param, Op: "+", Right: c}, Right: param}
		},
		"case": func(c qb.Expr) qb.Cond {
			return qb.Compare{
				Left: qb.Case{
					Whens: []qb.When{{If: qb.IsNull{Left: c}, Then: c}},
					Else:  c,
				},
				Right: param,
			}
		},
		"collate": func(c qb.Expr) qb.Cond {
			return qb.Compare{Left: qb.Collate{Value: c, Collation: "C"}, Right: param}
		},
		"cast": func(c qb.Expr) qb.Cond {
			return qb.Compare{Left: qb.Cast{Value: c, Type: "TEXT"}, Right: param}
		},
		"row in": func(c qb.Expr) qb.Cond {
			return qb.In{Left: qb.Row{Values: []qb.Expr{c, outer}}, Values: []qb.Expr{c}}
		},
		"between": func(c qb.Expr) qb.Cond {
			return qb.Between{Left: c, Low: c, High: c}
		},
		"fragment condition": func(c qb.Expr) qb.Cond {
			return qb.Fragment{SQL: "? > 0", Args: []qb.Expr{c}}
		},
		"fragment expression": func(c qb.Expr) qb.Cond {
			return qb.Compare{Left: qb.Fragment{SQL: "f(?)", Args: []qb.Expr{c}}, Right: param}
		},
		"connectives": func(c qb.Expr) qb.Cond {
			return qb.Not{
				Child: qb.And{
					Children: []qb.Cond{
						qb.Or{Children: []qb.Cond{qb.IsNull{Left: c}}},
					},
				},
			}
		},
		"subquery stays": func(qb.Expr) qb.Cond {
			return qb.And{
				Children: []qb.Cond{
					qb.Exists{Select: sub},
					qb.In{Left: outer, Sub: sub},
					qb.Compare{Left: qb.Subquery{Select: sub}, Right: param},
				},
			}
		},
	}

	for name, shape := range shapes {
		got := qb.Aliased(shape(col), table, "ant_related")
		require.Equal(t, shape(want), got, name)
	}

	lazy := qb.Aliased(
		qb.Lazy{
			Build: func(context.Context) (qb.Cond, error) {
				return qb.IsNull{Left: col}, nil
			},
		},
		table,
		"ant_related",
	)

	built, err := lazy.(qb.Lazy).Build(t.Context())
	require.NoError(t, err)
	require.Equal(t, qb.IsNull{Left: want}, built, "lazy")

	none := qb.Aliased(
		qb.Lazy{
			Build: func(context.Context) (qb.Cond, error) {
				return nil, nil
			},
		},
		table,
		"ant_related",
	)

	built, err = none.(qb.Lazy).Build(t.Context())
	require.NoError(t, err)
	require.Nil(t, built, "a lazy condition that matches all stays nil")
}

// Aliased keeps what an arithmetic node says about its operands: an integer
// division renders apart from an exact one.
func TestAliasedKeepsIntegerArithmetic(t *testing.T) {
	table := &qb.TableRef{Name: "posts"}
	div := qb.Binary{
		Left:    qb.Column{Table: table, Name: "views"},
		Op:      "/",
		Right:   qb.Param{Value: 10},
		Integer: true,
	}

	got := qb.Aliased(
		qb.Compare{Left: div, Op: qb.OpEq, Right: qb.Param{Value: 3}},
		table,
		"ant_related",
	)

	require.Equal(
		t,
		qb.Binary{
			Left:    qb.Column{Table: table, Alias: "ant_related", Name: "views"},
			Op:      "/",
			Right:   qb.Param{Value: 10},
			Integer: true,
		},
		got.(qb.Compare).Left,
	)
}

// Aliased keeps what a comparison says besides its expressions: a LIKE's
// escape character and a decimal's cast.
func TestAliasedKeepsCompareOptions(t *testing.T) {
	table := &qb.TableRef{Name: "posts"}
	c := qb.Compare{
		Left:    qb.Column{Table: table, Name: "title"},
		Op:      qb.OpLike,
		Right:   qb.Param{Value: "50!%"},
		Decimal: true,
		Escape:  '!',
	}

	got := qb.Aliased(c, table, "ant_related").(qb.Compare)
	require.Equal(t, '!', got.Escape)
	require.True(t, got.Decimal)
	require.Equal(t, "ant_related", got.Left.(qb.Column).Alias)
}

// Aliased reaches into a relation Exists subquery so its outer correlation
// follows the enclosing alias, while leaving a plain Exists untouched.
func TestAliasedRelationExists(t *testing.T) {
	table := &qb.TableRef{Name: "posts"}
	col := qb.Column{Table: table, Name: "title"}
	where := []qb.Cond{qb.Compare{Left: col, Op: qb.OpEq, Right: qb.Param{Value: "hello"}}}

	relation := qb.Aliased(
		qb.Exists{Select: &qb.Select{Where: where}, Relation: true},
		table,
		"ant_related",
	)

	gotRel := relation.(qb.Exists).Select.Where[0].(qb.Compare).Left.(qb.Column)
	require.Equal(t, qb.Column{Table: table, Alias: "ant_related", Name: "title"}, gotRel)

	plain := qb.Aliased(
		qb.Exists{Select: &qb.Select{Where: where}, Relation: false},
		table,
		"ant_related",
	)

	gotPlain := plain.(qb.Exists).Select.Where[0].(qb.Compare).Left.(qb.Column)
	require.Equal(t, col, gotPlain)
}
