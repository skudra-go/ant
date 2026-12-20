package ant

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/qb"
)

// A value is hidden from logs if the expression it is used with reads a
// sensitive column, so the search must find the column wherever it is.
func TestReadsFindsAColumnAnywhere(t *testing.T) {
	plain := qb.Column{Name: "name"}
	secret := qb.Column{Name: "password"}
	is := func(c qb.Column) bool { return c.Name == "password" }

	isNull := func(e qb.Expr) qb.Cond { return qb.IsNull{Left: e} }

	for name, around := range map[string]func(e qb.Expr) any{
		"itself":             func(e qb.Expr) any { return e },
		"an argument":        func(e qb.Expr) any { return qb.Func{Name: "LOWER", Args: []qb.Expr{plain, e}} },
		"a FILTER":           func(e qb.Expr) any { return qb.Func{Name: "COUNT", Filter: []qb.Cond{isNull(plain), isNull(e)}} },
		"raw SQL":            func(e qb.Expr) any { return qb.Fragment{SQL: "? || ?", Args: []qb.Expr{plain, e}} },
		"the left of a sum":  func(e qb.Expr) any { return qb.Binary{Left: e, Op: "+", Right: plain} },
		"the right of a sum": func(e qb.Expr) any { return qb.Binary{Left: plain, Op: "+", Right: e} },
		"a WHEN":             func(e qb.Expr) any { return qb.Case{Whens: []qb.When{{If: isNull(plain), Then: plain}, {If: isNull(e), Then: plain}}} },
		"a THEN":             func(e qb.Expr) any { return qb.Case{Whens: []qb.When{{If: isNull(plain), Then: e}}} },
		"an ELSE":            func(e qb.Expr) any { return qb.Case{Else: e} },
		"a collation":        func(e qb.Expr) any { return qb.Collate{Value: e} },
		"a cast":             func(e qb.Expr) any { return qb.Cast{Value: e, Type: "text"} },
		"a JSON value":       func(e qb.Expr) any { return qb.JSONValue{Doc: e} },
		"a JSON length":      func(e qb.Expr) any { return qb.JSONLength{Doc: e} },
		"a JSON key":         func(e qb.Expr) any { return qb.JSONHasKey{Doc: e} },
		"a JSON part":        func(e qb.Expr) any { return qb.JSONContains{Doc: e} },
		"a row":              func(e qb.Expr) any { return qb.Row{Values: []qb.Expr{plain, e}} },
		"the left compared":  func(e qb.Expr) any { return qb.Compare{Left: e, Right: plain} },
		"the right compared": func(e qb.Expr) any { return qb.Compare{Left: plain, Right: e} },
		"IN":                 func(e qb.Expr) any { return qb.In{Left: e} },
		"BETWEEN":            func(e qb.Expr) any { return qb.Between{Left: e} },
		"IS NULL":            func(e qb.Expr) any { return isNull(e) },
		"AND":                func(e qb.Expr) any { return qb.And{Children: []qb.Cond{isNull(plain), isNull(e)}} },
		"OR":                 func(e qb.Expr) any { return qb.Or{Children: []qb.Cond{isNull(plain), isNull(e)}} },
		"NOT":                func(e qb.Expr) any { return qb.Not{Child: isNull(e)} },
	} {
		t.Run(name, func(t *testing.T) {
			require.True(t, reads(around(secret), is))
			require.False(t, reads(around(plain), is))

			// However deep it is.
			deep := qb.Case{Whens: []qb.When{{If: qb.Not{Child: isNull(qb.Func{
				Args: []qb.Expr{qb.Cast{Value: secret}},
			})}, Then: plain}}}
			require.True(t, reads(around(deep), is))
		})
	}

	require.False(t, reads(qb.Param{Value: "password"}, is))
	require.False(t, reads(nil, is))
}
