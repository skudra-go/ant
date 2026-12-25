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

// A relation's subquery whose name is the one its outer columns move to takes
// another, down every level, and keeps what is its own (#563).
func TestAliasedRenamesARelationThatHasTheAlias(t *testing.T) {
	outer, inner := &qb.TableRef{Name: "members"}, &qb.TableRef{Name: "orgs"}

	// EXISTS over orgs, with one over owners inside it, both named as depth
	// names them, and a filter built as the statement is written.
	owners := &qb.Select{
		From: qb.Source{Table: &qb.TableRef{Name: "owners"}, Alias: "ant_related_f1"},
		Where: []qb.Cond{qb.Compare{
			Left:  qb.Column{Alias: "ant_related_f1", Name: "org_id"},
			Right: qb.Column{Alias: "ant_related", Name: "id"},
		}},
	}
	orgs := &qb.Select{
		Columns: []qb.Selected{{Value: qb.Column{Alias: "ant_related", Name: "id"}}},
		From:    qb.Source{Table: inner, Alias: "ant_related"},
		Where: []qb.Cond{
			qb.Compare{
				Left:  qb.Column{Alias: "ant_related", Name: "id"},
				Right: qb.Column{Table: outer, Name: "org_id"},
			},
			qb.Exists{Select: owners, Relation: true},
			qb.Lazy{
				Key: "live",
				Build: func(context.Context) (qb.Cond, error) {
					return qb.IsNull{Left: qb.Column{Alias: "ant_related", Name: "deleted_at"}}, nil
				},
			},
		},
	}

	for name, got := range map[string]*qb.Select{
		"exists": qb.Aliased(qb.Exists{Select: orgs, Relation: true}, outer, "ant_related").(qb.Exists).Select,
		"value": qb.Aliased(
			qb.IsNull{Left: qb.Subquery{Select: orgs, Relation: true}},
			outer,
			"ant_related",
		).(qb.IsNull).Left.(qb.Subquery).Select,
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, "ant_related_f1", got.From.Alias)
			require.Equal(t, "ant_related_f1", got.Columns[0].Value.(qb.Column).Alias)

			on := got.Where[0].(qb.Compare)
			require.Equal(t, "ant_related_f1", on.Left.(qb.Column).Alias, "its own row")
			require.Equal(t, "ant_related", on.Right.(qb.Column).Alias, "the row outside")

			nested := got.Where[1].(qb.Exists).Select
			require.Equal(t, "ant_related_f2", nested.From.Alias)
			on = nested.Where[0].(qb.Compare)
			require.Equal(t, "ant_related_f2", on.Left.(qb.Column).Alias)
			require.Equal(t, "ant_related_f1", on.Right.(qb.Column).Alias)

			lazy := got.Where[2].(qb.Lazy)
			require.Equal(t, "live", lazy.Key)

			built, err := lazy.Build(t.Context())
			require.NoError(t, err)
			require.Equal(t, "ant_related_f1", built.(qb.IsNull).Left.(qb.Column).Alias)
		})
	}

	require.Equal(t, "ant_related", orgs.From.Alias, "the original is not changed")
	require.Equal(t, "ant_related_f1", owners.From.Alias)
}

// Aliased moves the columns of a relation subquery's ORDER BY too, which says the
// row that a has-one picks, and gives the subquery another name if it has the one
// the columns move to.
func TestAliasedRelationSubqueryOrder(t *testing.T) {
	table := &qb.TableRef{Name: "posts"}
	outer := qb.Column{Table: table, Name: "id"}

	inner := func(alias string) qb.Column {
		return qb.Column{Table: table, Alias: alias, Name: "rank"}
	}

	pick := func(alias string, outer qb.Column) qb.Compare {
		return qb.Compare{
			Left: outer,
			Op:   qb.OpEq,
			Right: qb.Subquery{
				Relation: true,
				Select: &qb.Select{
					Columns: []qb.Selected{{Value: inner(alias)}},
					From:    qb.Source{Table: table, Alias: alias},
					Where:   []qb.Cond{qb.Compare{Left: inner(alias), Op: qb.OpEq, Right: outer}},
					Order:   []qb.Order{{Value: inner(alias), Desc: true}},
				},
			},
		}
	}

	moved := outer
	moved.Alias = "ant_related"

	require.Equal(t, pick("p", moved), qb.Aliased(pick("p", outer), table, "ant_related"))

	require.Equal(
		t,
		pick("ant_related_f1", moved),
		qb.Aliased(pick("ant_related", outer), table, "ant_related"))
}
