package qb_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/qb"
)

func TestDeferredInReachesEveryClause(t *testing.T) {
	deferred := &qb.Deferred{Build: func() (*qb.Select, error) { return &qb.Select{}, nil }}
	cond := qb.Exists{Relation: true, Deferred: deferred}
	value := qb.Subquery{Relation: true, Deferred: deferred}
	inner := &qb.Select{Where: []qb.Cond{cond}}

	for name, stmt := range map[string]*qb.Select{
		"with":                {With: []qb.CTE{{Name: "c", Select: inner}}},
		"columns":             {Columns: []qb.Selected{{Value: value}}},
		"exists value":        {Columns: []qb.Selected{{Value: cond}}},
		"nested exists value": {Columns: []qb.Selected{{Value: qb.Exists{Select: inner}}}},
		"from":                {From: qb.Source{Sub: inner}},
		"from raw":            {From: qb.Source{Raw: &qb.Fragment{SQL: "?", Args: []qb.Expr{value}}}},
		"from values":         {From: qb.Source{Values: &qb.Values{Rows: [][]qb.Expr{{value}}}}},
		"join":                {Joins: []qb.Join{{Source: qb.Source{Sub: inner}}}},
		"join on":             {Joins: []qb.Join{{On: []qb.Cond{cond}}}},
		"where":               inner,
		"group by":            {GroupBy: []qb.Expr{value}},
		"having":              {Having: []qb.Cond{cond}},
		"set":                 {Sets: []qb.SetOp{{Kind: "UNION", Select: inner}}},
		"order by":            {Order: []qb.Order{{Value: value}}},
	} {
		for kind, c := range map[string]qb.Cond{
			"exists":            qb.Exists{Select: stmt},
			"relation":          qb.Exists{Select: stmt, Relation: true},
			"in":                qb.In{Left: qb.Param{Value: 1}, Sub: stmt},
			"subquery":          qb.IsNull{Left: qb.Subquery{Select: stmt}},
			"relation subquery": qb.IsNull{Left: qb.Subquery{Select: stmt, Relation: true}},
		} {
			require.Equal(
				t,
				[]*qb.Deferred{deferred},
				qb.DeferredIn([]qb.Cond{c}),
				"%s in %s",
				name,
				kind,
			)
		}
	}

	require.Empty(t, qb.DeferredIn([]qb.Cond{qb.Exists{Select: &qb.Select{}}}))
}
