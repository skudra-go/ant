package ant

import (
	"database/sql"
	"database/sql/driver"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	_ "modernc.org/sqlite" // driver "sqlite"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/qb"
)

type lengthSummary struct{ Longest int }

var lengthSummaries = Fields[lengthSummary]()

type money struct{ decimal.Decimal }

// over is a named type defined over Decimal. It has none of Decimal's methods,
// so it needs its own Value to be bound at all.
type over decimal.Decimal

func (o over) Value() (driver.Value, error) { return decimal.Decimal(o).String(), nil }

// A compare is marked as a decimal by the type of the expression it was built
// on, so every shape that holds a decimal is marked and no other type is (#384).
// Length counts characters on every database. MySQL and MariaDB use
// CHAR_LENGTH, and SQL Server keeps trailing spaces by measuring one extra
// character and subtracting it.
func TestLengthUsesCharacters(t *testing.T) {
	cases := map[string]struct {
		dialect dialect.Dialect
		want    string
	}{
		"sqlite":    {sqlite.Dialect, "LENGTH("},
		"mysql":     {mysql.Dialect, "CHAR_LENGTH("},
		"mariadb":   {mysql.MariaDB, "CHAR_LENGTH("},
		"sqlserver": {sqlserver.Dialect, "LEN("},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			db := shapeContext(t, c.dialect)
			q := Project[lengthSummary](
				db.Rows.Query(),
				IntoExpr(&lengthSummaries.Longest, Length(&shapeRows.Name)),
			)

			text, _, err := q.ToSQL()
			if err != nil {
				t.Fatal(err)
			}

			if !strings.Contains(text, c.want) {
				t.Fatalf("got %s, want %s", text, c.want)
			}

			if name == "sqlserver" && !strings.Contains(text, " + N'.') - 1") {
				t.Fatalf("got %s, want a trailing-space fix", text)
			}
		})
	}
}

func TestIsDecimal(t *testing.T) {
	yes := []reflect.Type{
		reflect.TypeFor[decimal.Decimal](),
		reflect.TypeFor[*decimal.Decimal](),
		reflect.TypeFor[decimal.NullDecimal](),
		reflect.TypeFor[sql.Null[decimal.Decimal]](),
		reflect.TypeFor[money](),
		reflect.TypeFor[*money](),
		reflect.TypeFor[over](),
		reflect.TypeFor[*over](),
	}

	no := []reflect.Type{
		reflect.TypeFor[int](),
		reflect.TypeFor[string](),
		reflect.TypeFor[float64](),
		reflect.TypeFor[sql.Null[int]](),
		reflect.TypeFor[time.Time](),
	}

	for _, typ := range yes {
		if !isDecimal(typ) {
			t.Errorf("%s is a decimal", typ)
		}
	}

	for _, typ := range no {
		if isDecimal(typ) {
			t.Errorf("%s is not a decimal", typ)
		}
	}
}

// Eq, Ne and the ordering compares of an expression over a decimal wrapper
// render the cast on SQLite, where the old render-time guess missed them.
func TestDecimalCompareCastsWrappers(t *testing.T) {
	render := func(c Cond) string {
		t.Helper()

		items := &qb.TableRef{Name: "items"}

		sql, _, err := dialect.Render(sqlite.Dialect, &qb.Select{
			Columns: []qb.Selected{{Value: qb.Column{Table: items, Name: "price"}}},
			From:    qb.Source{Table: items},
			Where:   []qb.Cond{c.node},
		})
		if err != nil {
			t.Fatal(err)
		}

		return sql
	}

	const prefix = `SELECT "items"."price" FROM "items" WHERE `

	null := decimal.NullDecimal{Decimal: decimal.NewFromInt(10), Valid: true}
	generic := sql.Null[decimal.Decimal]{V: decimal.NewFromInt(10), Valid: true}
	wrapped := money{decimal.NewFromInt(10)}
	named := over(decimal.NewFromInt(10))

	cases := map[string]struct {
		cond Cond
		want string
	}{
		"NullDecimal": {
			SQL[decimal.NullDecimal]("SUM(x)").Gt(null),
			`SUM(x) > CAST(? AS NUMERIC)`,
		},
		"sql.Null": {
			SQL[sql.Null[decimal.Decimal]]("SUM(x)").Lt(generic),
			`SUM(x) < CAST(? AS NUMERIC)`,
		},
		"embedded":          {SQL[money]("SUM(x)").Gte(wrapped), `SUM(x) >= CAST(? AS NUMERIC)`},
		"named over":        {SQL[over]("SUM(x)").Gt(named), `SUM(x) > CAST(? AS NUMERIC)`},
		"Eq":                {SQL[money]("SUM(x)").Eq(wrapped), `SUM(x) = CAST(? AS NUMERIC)`},
		"Ne":                {SQL[money]("SUM(x)").Ne(wrapped), `SUM(x) <> CAST(? AS NUMERIC)`},
		"an integer is not": {SQL[int]("SUM(x)").Gt(10), `SUM(x) > ?`},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := render(c.cond); got != prefix+c.want {
				t.Fatalf("got %s, want %s", got, prefix+c.want)
			}
		})
	}
}

// On a real SQLite, a decimal compared with arithmetic over a column picks the
// rows a number would: without the cast the bound text sorts after every number
// and `>` matches every row.
func TestDecimalCompareRunsOnSQLite(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, q := range []string{
		`CREATE TABLE items (id INTEGER PRIMARY KEY, price NUMERIC)`,
		`INSERT INTO items VALUES (1, 15), (2, 15), (3, 30)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	items := &qb.TableRef{Name: "items"}
	cond := Expr[decimal.Decimal]{
		node: qb.Binary{
			Left:  qb.Column{Table: items, Name: "price"},
			Op:    "*",
			Right: qb.Param{Value: decimal.NewFromInt(2)},
		},
	}.Gt(decimal.NewFromInt(40))

	text, args, err := dialect.Render(sqlite.Dialect, &qb.Select{
		Columns: []qb.Selected{{Value: qb.Column{Table: items, Name: "id"}}},
		From:    qb.Source{Table: items},
		Where:   []qb.Cond{cond.node},
	})
	if err != nil {
		t.Fatal(err)
	}

	rows, err := db.Query(text, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var ids []int

	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}

		ids = append(ids, id)
	}

	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(ids, []int{3}) {
		t.Fatalf("got rows %v from %s, want [3]", ids, text)
	}
}
