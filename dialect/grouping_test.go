package dialect_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/qb"
)

// A value past the largest signed integer is cast UNSIGNED on MySQL, held in
// a pointer too (decision 190).
func TestIntegerCastOfAPointer(t *testing.T) {
	big := uint64(math.MaxInt64) + 1

	text, _, err := dialect.Render(mysql.Dialect, &qb.Select{
		Columns: []qb.Selected{{
			Value: qb.Binary{
				Left:    age,
				Op:      "+",
				Right:   qb.Param{Value: &big},
				Integer: true,
			},
		}},
		From: qb.Source{Table: users},
	})
	require.NoError(t, err)
	require.Contains(t, text, "CAST(? AS UNSIGNED)")
}

// After a *, an item's place in the select list is not its column's, so GROUP
// BY writes the expression rather than a position (decision 189).
func TestGroupingAfterAStar(t *testing.T) {
	label := qb.Func{Name: "COALESCE", Args: []qb.Expr{age, qb.Param{Value: 0}}}

	text, _, err := dialect.Render(mysql.Dialect, &qb.Select{
		Columns: []qb.Selected{{Value: qb.Star{}}, {Value: label, Alias: "label"}},
		From:    qb.Source{Table: users},
		GroupBy: []qb.Expr{label},
	})
	require.NoError(t, err)
	require.Contains(t, text, "GROUP BY COALESCE(")
}
