package querying

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceGroups(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()
		fixture.SeedUsers(t, app, "a", 20, "b", 20, "c", 30)

		type bucket struct {
			Age   int
			Users int64
		}

		B := ant.Fields[bucket]()
		got, err := ant.Project[bucket](
			app.Users.GroupBy(&fixture.Users.Age).Having(ant.Count().Gt(1)),
			ant.Into(&B.Age, &fixture.Users.Age),
			ant.IntoExpr(&B.Users, ant.Count()),
		).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []bucket{{20, 2}}, got)
	})
}

type groupedLabel struct {
	Label string
	N     int64
}

var groupedLabels = ant.Fields[groupedLabel]()

// A query grouped by an expression that binds a value can select, filter and
// order by that expression: the database sees one expression, not one per
// place it is bound (#434).
func TestConformanceGroupByExprThatBindsValues(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "a", 1, "b", 2, "c", 3)

		exprs := map[string]ant.Expr[string]{
			"Case": ant.Case[string]().When(ant.Eq(&fixture.Users.Name, "a"), "A").Else("Other"),
			"SQL": ant.SQL[string](
				"CASE WHEN ? = ? THEN 'A' ELSE 'Other' END",
				ant.Col(&fixture.Users.Name),
				"a",
			),
		}

		for name, e := range exprs {
			t.Run(name, func(t *testing.T) {
				for shape, g := range map[string]*ant.Grouped{
					"selected":            app.Users.GroupByExpr(e),
					"in HAVING":           app.Users.GroupByExpr(e).Having(e.Ne("x")),
					"in ORDER BY":         app.Users.GroupByExpr(e).Order(e.Desc()),
					"NULLS FIRST":         app.Users.GroupByExpr(e).Order(e.Desc().NullsFirst()),
					"in HAVING and ORDER": app.Users.GroupByExpr(e).Having(e.Ne("x")).Order(e.Desc()),
				} {
					t.Run(shape, func(t *testing.T) {
						rows, err := ant.Project[groupedLabel](
							g,
							ant.IntoExpr(&groupedLabels.Label, e),
							ant.IntoExpr(&groupedLabels.N, ant.Count()),
						).All(ctx)
						require.NoError(t, err)

						require.ElementsMatch(
							t,
							[]groupedLabel{{Label: "A", N: 1}, {Label: "Other", N: 2}},
							rows,
						)

						if shape != "selected" && shape != "in HAVING" {
							require.Equal(
								t,
								"Other",
								rows[0].Label,
								"ordered by the label, descending",
							)
						}
					})
				}

				t.Run("filtered out by HAVING", func(t *testing.T) {
					rows, err := ant.Project[groupedLabel](
						app.Users.GroupByExpr(e).Having(e.Eq("A")),
						ant.IntoExpr(&groupedLabels.Label, e),
						ant.IntoExpr(&groupedLabels.N, ant.Count()),
					).All(ctx)
					require.NoError(t, err)
					require.Equal(t, []groupedLabel{{Label: "A", N: 1}}, rows)
				})

				// An alias that is also a column of the table still names the
				// selected expression.
				t.Run("an alias that names a column", func(t *testing.T) {
					type byName struct {
						Name string
						N    int64
					}

					B := ant.Fields[byName]()

					rows, err := ant.Project[byName](
						app.Users.GroupByExpr(e).Having(e.Eq("Other")).Order(e.Asc()),
						ant.IntoExpr(&B.Name, e),
						ant.IntoExpr(&B.N, ant.Count()),
					).All(ctx)
					require.NoError(t, err)
					require.Equal(t, []byName{{Name: "Other", N: 2}}, rows)
				})

				// Not selected, the expression has no copy to name where
				// placeholders are not numbered (decision 189): MySQL and
				// MariaDB refuse it in HAVING, and MySQL in ORDER BY too.
				t.Run("not selected, in HAVING", func(t *testing.T) {
					type count struct{ N int64 }

					C := ant.Fields[count]()

					rows, err := ant.Project[count](
						app.Users.GroupByExpr(e).Having(e.Eq("Other")),
						ant.IntoExpr(&C.N, ant.Count()),
					).All(ctx)

					if target.Name == "mysql" || target.Name == "mariadb" {
						require.Error(t, err)

						return
					}

					require.NoError(t, err)
					require.Equal(t, []count{{N: 2}}, rows)
				})

				t.Run("not selected, in ORDER BY", func(t *testing.T) {
					type count struct{ N int64 }

					C := ant.Fields[count]()

					rows, err := ant.Project[count](
						app.Users.GroupByExpr(e).Order(e.Desc()),
						ant.IntoExpr(&C.N, ant.Count()),
					).All(ctx)

					if target.Name == "mysql" {
						require.Error(t, err)

						return
					}

					require.NoError(t, err)
					require.Equal(t, []count{{N: 2}, {N: 1}}, rows)
				})
			})
		}
	})
}
