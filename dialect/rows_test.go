package dialect_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/qb"
)

// The rows of an UPDATE that sets each its own values. PostgreSQL takes the types
// of the bound ones from a row of the table's NULLs before them.
func TestRenderUpdateFromValues(t *testing.T) {
	users := &qb.TableRef{Schema: "app", Name: "users"}
	param := func(v any) qb.Expr { return qb.Param{Value: v} }
	stmt := &qb.Update{
		Table: users,
		Set:   []qb.Assignment{{Column: "age", Value: qb.Column{Alias: "r", Name: "b"}}},
		From: &qb.Source{
			Alias: "r",
			Values: &qb.Values{
				Columns: []string{"a", "b"},
				Rows:    [][]qb.Expr{{param(1), param(30)}, {param(2), param(nil)}},
				Like:    users,
				Of:      []string{"id", "age"},
			},
		},
		Where: []qb.Cond{qb.Compare{
			Left:  qb.Column{Name: "id"},
			Op:    qb.OpEq,
			Right: qb.Column{Alias: "r", Name: "a"},
		}},
	}

	for _, c := range []struct {
		dialect dialect.Dialect
		want    string
	}{
		{
			postgres.Dialect,
			`UPDATE "app"."users" SET "age" = "r"."b" FROM (VALUES ((NULL::"app"."users")."id", (NULL::"app"."users")."age"), ($1, $2), ($3, $4)) AS "r" ("a", "b") WHERE "id" = "r"."a"`,
		},
		{
			sqlite.Dialect,
			`UPDATE "app"."users" SET "age" = "r"."b" FROM (SELECT ? AS "a", ? AS "b" UNION ALL SELECT ?, ?) AS "r" WHERE "id" = "r"."a"`,
		},
	} {
		sql, args, err := c.dialect.Render(stmt)
		if err != nil {
			t.Fatal(err)
		}

		if sql != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.dialect.Name(), sql, c.want)
		}

		if !reflect.DeepEqual(args, []any{1, 30, 2, nil}) {
			t.Errorf("%s: args = %v", c.dialect.Name(), args)
		}
	}

	for _, d := range []dialect.Dialect{mysql.Dialect, sqlserver.Dialect} {
		if _, _, err := d.Render(stmt); err == nil {
			t.Errorf("%s rendered what SaveChanges is not to send it", d.Name())
		}
	}
}

// PostgreSQL looks for a type in pg_catalog first, so only a table without a
// schema that shares its name with a built-in type is read for its columns' types.
func TestRenderTypedNullsOfTableNamedLikeType(t *testing.T) {
	const (
		cast = `(NULL::%s)."id"`
		read = `(SELECT "id" FROM %s LIMIT 0)`
	)

	for _, c := range []struct {
		table qb.TableRef
		name  string
		want  string
	}{
		{qb.TableRef{Name: "line"}, `"line"`, read},
		{qb.TableRef{Name: "_line"}, `"_line"`, read},
		{qb.TableRef{Name: "pg_lsn"}, `"pg_lsn"`, read},
		{qb.TableRef{Schema: "app", Name: "line"}, `"app"."line"`, cast},
		{qb.TableRef{Name: "Line"}, `"Line"`, cast},
		{qb.TableRef{Name: "lines"}, `"lines"`, cast},
	} {
		sql, _, err := postgres.Dialect.Render(&qb.Update{
			Table: &c.table,
			Set:   []qb.Assignment{{Column: "id", Value: qb.Column{Alias: "r", Name: "a"}}},
			From: &qb.Source{
				Alias: "r",
				Values: &qb.Values{
					Columns: []string{"a"},
					Rows:    [][]qb.Expr{{qb.Param{Value: 1}}},
					Like:    &c.table,
					Of:      []string{"id"},
				},
			},
			Where: []qb.Cond{qb.Compare{
				Left:  qb.Column{Name: "id"},
				Op:    qb.OpEq,
				Right: qb.Column{Alias: "r", Name: "a"},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}

		if want := "(VALUES (" + fmt.Sprintf(c.want, c.name) + "), "; !strings.Contains(sql, want) {
			t.Errorf("%s:\n got %s\nwant %s", c.name, sql, want)
		}
	}
}

// Keys an include reads by go as one array, so that the statement is the same for
// any number of them, where every driver writes such an array for any column.
func TestRenderKeysAsAnArray(t *testing.T) {
	type key int32

	id := qb.Column{Name: "id"}

	for name, c := range map[string]struct {
		values []any
		array  bool
		sql    string
		args   []any
	}{
		"integers": {[]any{int64(1), int64(2)}, true, `"id" = ANY($1)`, []any{[]int64{1, 2}}},
		"text":     {[]any{"a", "b"}, true, `"id" = ANY($1)`, []any{[]string{"a", "b"}}},
		"named":    {[]any{key(1), key(2)}, true, `"id" IN ($1, $2)`, []any{key(1), key(2)}},
		"one":      {[]any{int64(1)}, true, `"id" IN ($1)`, []any{int64(1)}},
		"mixed":    {[]any{int64(1), "b"}, true, `"id" IN ($1, $2)`, []any{int64(1), "b"}},
		"floats":   {[]any{1.5, 2.5}, true, `"id" IN ($1, $2)`, []any{1.5, 2.5}},
		"hidden integers": {
			[]any{qb.Secret{V: int64(1)}, qb.Secret{V: int64(2)}},
			true,
			`"id" = ANY($1)`,
			[]any{qb.Secret{V: []int64{1, 2}}},
		},
		"hidden text": {
			[]any{qb.Secret{V: "a"}, qb.Secret{V: "b"}},
			true,
			`"id" = ANY($1)`,
			[]any{qb.Secret{V: []string{"a", "b"}}},
		},
		"hidden named": {
			[]any{qb.Secret{V: key(1)}, qb.Secret{V: key(2)}},
			true,
			`"id" IN ($1, $2)`,
			[]any{qb.Secret{V: key(1)}, qb.Secret{V: key(2)}},
		},
		"hidden, asked by the application": {
			[]any{qb.Secret{V: "a"}, qb.Secret{V: "b"}},
			false,
			`"id" IN ($1, $2)`,
			[]any{qb.Secret{V: "a"}, qb.Secret{V: "b"}},
		},
		"asked by the application": {
			[]any{int64(1), int64(2)}, false, `"id" IN ($1, $2)`, []any{int64(1), int64(2)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			values := make([]qb.Expr, len(c.values))

			for i, v := range c.values {
				values[i] = qb.Param{Value: v}
			}

			sql, args, err := postgres.Dialect.Render(&qb.Delete{
				Table: &qb.TableRef{Name: "t"},
				Where: []qb.Cond{qb.In{Left: id, Values: values, Array: c.array}},
			})
			if err != nil {
				t.Fatal(err)
			}

			if want := `DELETE FROM "t" WHERE ` + c.sql; sql != want {
				t.Errorf("got %s, want %s", sql, want)
			}

			if !reflect.DeepEqual(args, c.args) {
				t.Errorf("args = %#v, want %#v", args, c.args)
			}
		})
	}
}
