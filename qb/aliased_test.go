package qb_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/qb"
)

// TestAliasedReachesEveryNode checks that correlations follow the outer alias.
func TestAliasedReachesEveryNode(t *testing.T) {
	table := &qb.TableRef{Name: "posts"}
	other := &qb.TableRef{Name: "users"}
	col := qb.Column{Table: table, Name: "title"}
	want := qb.Column{Table: table, Alias: "ant_related", Name: "title"}
	outer := qb.Column{Table: other, Name: "name"}
	param := qb.Param{Value: 1}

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
		"correlated subquery": func(c qb.Expr) qb.Cond {
			sub := &qb.Select{Where: []qb.Cond{qb.IsNull{Left: c}}}

			return qb.And{
				Children: []qb.Cond{
					qb.Exists{Select: sub},
					qb.Exists{Select: &qb.Select{From: qb.Source{Sub: sub, Alias: "derived"}}},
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

func TestAliasedSubqueryCorrelation(t *testing.T) {
	table := &qb.TableRef{Name: "posts"}
	col := qb.Column{Table: table, Name: "title"}
	where := []qb.Cond{qb.Compare{Left: col, Op: qb.OpEq, Right: qb.Param{Value: "hello"}}}
	moved := qb.Column{Table: table, Alias: "ant_related", Name: "title"}

	for _, relation := range []bool{true, false} {
		c := qb.Exists{Select: &qb.Select{Where: where}, Relation: relation}
		got := qb.Aliased(c, table, "ant_related").(qb.Exists).Select
		require.Equal(t, moved, got.Where[0].(qb.Compare).Left)
	}

	for _, stmt := range []*qb.Select{
		{From: qb.Source{Table: table}, Where: where},
		{Joins: []qb.Join{{Source: qb.Source{Table: table}}}, Where: where},
	} {
		c := qb.Exists{Select: stmt}
		got := qb.Aliased(c, table, "ant_related").(qb.Exists).Select
		require.Equal(t, col, got.Where[0].(qb.Compare).Left)
	}

	c := qb.Exists{
		Select: &qb.Select{
			Joins: []qb.Join{{Source: qb.Source{Name: "visible_posts", Alias: "ant_related"}}},
			Where: []qb.Cond{qb.Compare{
				Left:  col,
				Op:    qb.OpEq,
				Right: qb.Column{Alias: "ant_related", Name: "title"},
			}},
		},
	}
	got := qb.Aliased(c, table, "ant_related").(qb.Exists).Select
	require.Equal(t, "ant_related_f1", got.Joins[0].Source.Alias)
	require.Equal(t, moved, got.Where[0].(qb.Compare).Left)

	require.Equal(
		t,
		qb.Column{Alias: "ant_related_f1", Name: "title"},
		got.Where[0].(qb.Compare).Right,
	)

	require.Equal(t, "ant_related", c.Select.Joins[0].Source.Alias)
}

func TestAliasedSubqueryReservesReferencedQualifiers(t *testing.T) {
	outer := &qb.TableRef{Name: "posts"}
	local := &qb.TableRef{Schema: "public", Name: "ANT_RELATED"}
	reserved := &qb.TableRef{Name: "ant_related_f1"}
	localCol := qb.Column{Table: local, Name: "id"}
	reservedCol := qb.Column{Table: reserved, Name: "id"}
	stmt := &qb.Select{
		From:    qb.Source{Table: local},
		Columns: []qb.Selected{{Value: localCol}, {Value: reservedCol}},
	}

	uncorrelated := qb.Aliased(qb.Exists{Select: stmt}, outer, "ant_related").(qb.Exists)
	require.Equal(t, stmt, uncorrelated.Select)

	stmt.Where = []qb.Cond{qb.Compare{
		Left:  localCol,
		Op:    qb.OpEq,
		Right: qb.Column{Table: outer, Name: "id"},
	}}

	got := qb.Aliased(qb.Exists{Select: stmt}, outer, "ant_related").(qb.Exists).Select
	require.Equal(t, "ANT_RELATED_f2", got.From.Alias)
	require.Equal(t, "ANT_RELATED_f2", got.Columns[0].Value.(qb.Column).Alias)
	require.Equal(t, reservedCol, got.Columns[1].Value)
	require.Equal(t, "ant_related", got.Where[0].(qb.Compare).Right.(qb.Column).Alias)
}

func TestAliasedSubqueryPrefersExactAliasCollision(t *testing.T) {
	table := &qb.TableRef{Name: "posts"}
	c := qb.Exists{
		Select: &qb.Select{
			From:  qb.Source{Name: "ANT_RELATED"},
			Joins: []qb.Join{{Source: qb.Source{Name: "ant_related"}}},
			Where: []qb.Cond{qb.IsNull{Left: qb.Column{Table: table, Name: "id"}}},
		},
	}

	got := qb.Aliased(c, table, "ant_related").(qb.Exists).Select
	require.Empty(t, got.From.Alias)
	require.Equal(t, "ant_related_f1", got.Joins[0].Source.Alias)
	require.Equal(t, "ant_related", got.Where[0].(qb.IsNull).Left.(qb.Column).Alias)
}

func TestAliasedSubqueryRewritesLazyCorrelation(t *testing.T) {
	table := &qb.TableRef{Name: "posts"}
	c := qb.Exists{
		Select: &qb.Select{
			From: qb.Source{Name: "ant_related"},
			Where: []qb.Cond{qb.Lazy{
				Build: func(context.Context) (qb.Cond, error) {
					return qb.Compare{
						Left:  qb.Column{Alias: "ant_related", Name: "post_id"},
						Op:    qb.OpEq,
						Right: qb.Column{Table: table, Name: "id"},
					}, nil
				},
			}},
		},
	}

	got := qb.Aliased(c, table, "ant_related").(qb.Exists).Select
	built, err := got.Where[0].(qb.Lazy).Build(t.Context())
	require.NoError(t, err)

	match := built.(qb.Compare)

	require.Equal(t, "ant_related_f1", got.From.Alias)
	require.Equal(t, got.From.Alias, match.Left.(qb.Column).Alias)
	require.Equal(t, "ant_related", match.Right.(qb.Column).Alias)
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
			require.Equal(t, "ant_related_f2", got.From.Alias)
			require.Equal(t, "ant_related_f2", got.Columns[0].Value.(qb.Column).Alias)

			on := got.Where[0].(qb.Compare)
			require.Equal(t, "ant_related_f2", on.Left.(qb.Column).Alias, "its own row")
			require.Equal(t, "ant_related", on.Right.(qb.Column).Alias, "the row outside")

			nested := got.Where[1].(qb.Exists).Select
			require.Equal(t, "ant_related_f1", nested.From.Alias)
			on = nested.Where[0].(qb.Compare)
			require.Equal(t, "ant_related_f1", on.Left.(qb.Column).Alias)
			require.Equal(t, "ant_related_f2", on.Right.(qb.Column).Alias)

			lazy := got.Where[2].(qb.Lazy)
			require.Equal(t, "live", lazy.Key)

			built, err := lazy.Build(t.Context())
			require.NoError(t, err)
			require.Equal(t, "ant_related_f2", built.(qb.IsNull).Left.(qb.Column).Alias)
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

// TestMovedNamesTheOtherTable checks that a condition on one table becomes one on
// another, with its columns, also where a subquery reads that other table itself.
func TestMovedNamesTheOtherTable(t *testing.T) {
	base := &qb.TableRef{Name: "bases"}
	model := &qb.TableRef{Name: "models"}
	from := qb.Column{Table: base, Name: "code"}
	own := qb.Column{Table: model, Name: "code"}
	to := qb.Column{Table: model, Name: "model_code"}

	moved := func(c qb.Cond) qb.Cond {
		return qb.Moved(
			c,
			base,
			model,
			func(qb.Column) qb.Column { return to },
			func(beside qb.Expr, p qb.Param) qb.Param {
				return qb.Param{Value: fmt.Sprintf("%v beside %T", p.Value, beside)}
			},
		)
	}

	require.Equal(
		t,
		qb.And{
			Children: []qb.Cond{
				qb.Compare{Left: to, Op: qb.OpEq, Right: own},
				qb.IsNull{Left: qb.JSONValue{Doc: to, Path: []string{"a"}}},
			},
		},
		moved(qb.And{
			Children: []qb.Cond{
				qb.Compare{Left: from, Op: qb.OpEq, Right: own},
				qb.IsNull{Left: qb.JSONValue{Doc: from, Path: []string{"a"}}},
			},
		}),
	)

	exists := moved(qb.Exists{
		Select: &qb.Select{
			From:  qb.Source{Table: model},
			Where: []qb.Cond{qb.Compare{Left: own, Op: qb.OpEq, Right: from}},
		},
	}).(qb.Exists)

	secret := qb.Moved(
		qb.JSONContains{Doc: from, Value: 1},
		base,
		model,
		func(qb.Column) qb.Column { return to },
		func(_ qb.Expr, p qb.Param) qb.Param { return qb.Param{Value: qb.Secret{V: p.Value}} },
	)
	require.Equal(t, qb.JSONContains{Doc: to, Value: 1, Sensitive: true}, secret)

	inner := exists.Select.From.Alias
	require.NotEmpty(t, inner, "the inner table hides the outer one")

	require.Equal(
		t,
		[]qb.Cond{qb.Compare{
			Left:  qb.Column{Table: model, Alias: inner, Name: "code"},
			Op:    qb.OpEq,
			Right: to,
		}},
		exists.Select.Where,
	)

	one := qb.Param{Value: 1}
	beside := func(what string) qb.Param { return qb.Param{Value: "1 beside qb." + what} }

	call := func(c qb.Column, p qb.Param) qb.Expr {
		return qb.Func{Name: "F", Args: []qb.Expr{c, p}}
	}

	require.Equal(
		t,
		qb.And{
			Children: []qb.Cond{
				qb.Compare{Left: to, Op: qb.OpEq, Right: beside("Column")},
				qb.In{Left: to, Values: []qb.Expr{beside("Column"), beside("Column")}},
				qb.Between{Left: to, Low: beside("Column"), High: beside("Column")},
				qb.Fragment{SQL: "? = ?", Args: []qb.Expr{to, beside("Fragment")}},
				qb.Compare{Left: call(to, beside("Func")), Op: qb.OpEq, Right: beside("Func")},
				qb.IsNull{Left: qb.Binary{Left: to, Op: "+", Right: beside("Column")}},
				qb.JSONContains{Doc: to, Value: 1},
				qb.IsNull{
					Left: qb.Case{
						Whens: []qb.When{{If: qb.IsNull{Left: to}, Then: beside("Case")}},
						Else:  beside("Case"),
					},
				},
			},
		},
		moved(qb.And{
			Children: []qb.Cond{
				qb.CompareValue(from, qb.OpEq, 1),
				qb.In{Left: from, Values: []qb.Expr{one, one}},
				qb.Between{Left: from, Low: one, High: one},
				qb.Fragment{SQL: "? = ?", Args: []qb.Expr{from, one}},
				qb.CompareValue(call(from, one), qb.OpEq, 1),
				qb.IsNull{Left: qb.Binary{Left: from, Op: "+", Right: one}},
				qb.JSONContains{Doc: from, Value: 1},
				qb.IsNull{
					Left: qb.Case{
						Whens: []qb.When{{If: qb.IsNull{Left: from}, Then: one}},
						Else:  one,
					},
				},
			},
		}),
	)
}
