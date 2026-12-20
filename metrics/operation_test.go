package metrics

import (
	"slices"
	"testing"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/qb"
)

// Every statement ant renders is named after its operation, on every dialect.
func TestOperationRendered(t *testing.T) {
	users := &qb.TableRef{Name: "users"}
	age := qb.Column{Name: "age"}
	sub := &qb.Select{
		Columns: []qb.Selected{{Value: age}},
		From:    qb.Source{Table: users},
	}

	cases := []struct {
		name string
		stmt qb.Statement
		want string
	}{
		{
			"select with a comment and a hint",
			&qb.Select{
				Comment: "list users",
				Hint:    "INDEX(users)",
				Columns: []qb.Selected{{Value: age}},
				From:    qb.Source{Table: users},
			},
			"select",
		},
		{
			"recursive CTE whose name is a keyword",
			&qb.Select{
				With: []qb.CTE{
					{
						Name:   "update_log",
						Select: sub,
						Key:    []string{"age"},
					},
					{
						Name:   "delete",
						Select: sub,
					},
				},
				Recursive: true,
				Columns:   []qb.Selected{{Value: qb.Star{}}},
				From:      qb.Source{Name: "update_log"},
			},
			"select",
		},
		{
			"delete",
			&qb.Delete{Table: users},
			"delete",
		},
	}

	dialects := map[string]dialect.Dialect{
		"postgres":  postgres.Dialect,
		"mysql":     mysql.Dialect,
		"mariadb":   mysql.MariaDB,
		"sqlite":    sqlite.Dialect,
		"sqlserver": sqlserver.Dialect,
	}

	names := slices.Sorted(func(yield func(string) bool) {
		for name := range dialects {
			if !yield(name) {
				return
			}
		}
	})

	for _, name := range names {
		for _, c := range cases {
			sql, _, err := dialects[name].Render(c.stmt)
			if err != nil {
				t.Fatalf("%s: %s: %v", name, c.name, err)
			}

			if got := Operation(sql); got != c.want {
				t.Errorf("%s: %s: Operation(%q) = %q, want %q", name, c.name, sql, got, c.want)
			}
		}
	}
}
