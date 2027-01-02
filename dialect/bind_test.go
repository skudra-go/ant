package dialect_test

import (
	"database/sql"
	"database/sql/driver"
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

type syntaxDialect struct {
	dialect.Dialect
	syntax *dialect.Syntax
}

func (d syntaxDialect) Syntax() *dialect.Syntax { return d.syntax }

func TestBind(t *testing.T) {
	age, name := sql.Named("age", 18), sql.Named("name", "x")

	cases := []struct {
		name, in, want string
		args, bound    []any
	}{
		{"one", "age > @age", "age > $1", []any{age}, []any{18}},
		{
			"repeat binds once",
			"a = @age OR b = @age AND c = @name",
			"a = $1 OR b = $1 AND c = $2",
			[]any{age, name},
			[]any{18, "x"},
		},
		{"string", "a = '@age' AND b = @age", "a = '@age' AND b = $1", []any{age}, []any{18}},
		{
			"escaped quote",
			"a = 'it''s @age' AND b = @age",
			"a = 'it''s @age' AND b = $1",
			[]any{age},
			[]any{18},
		},
		{"identifier", `"@age" = @age`, `"@age" = $1`, []any{age}, []any{18}},
		{"line comment", "a -- @nope\n= @age", "a -- @nope\n= $1", []any{age}, []any{18}},
		{"block comment", "/* @nope */ a = @age", "/* @nope */ a = $1", []any{age}, []any{18}},
		{"dollar quote", "$x$ @nope $x$ = @age", "$x$ @nope $x$ = $1", []any{age}, []any{18}},
		{
			"operators",
			"a @> b AND c @@ d AND e = @age",
			"a @> b AND c @@ d AND e = $1",
			[]any{age},
			[]any{18},
		},
		{"positional placeholder", "a = $1", "a = $1", []any{1}, []any{1}},
		{"no arguments", "SELECT 1", "SELECT 1", nil, nil},
		{"question marks", "a = ? AND b = ?", "a = $1 AND b = $2", []any{1, 2}, []any{1, 2}},
		{"marks in text stay", "a = '?' AND b = ?", "a = '?' AND b = $1", []any{1}, []any{1}},
		{"jsonb operator with no arguments", "a ? 'k'", "a ? 'k'", nil, nil},
		{"jsonb operator with $1", "a ? 'k' AND b = $1", "a ? 'k' AND b = $1", []any{1}, []any{1}},
		{"jsonb operator with a value", "a ? $1", "a ? $1", []any{"k"}, []any{"k"}},
		{
			"list in marks",
			"a IN (?) AND b = ?",
			"a IN ($1, $2) AND b = $3",
			[]any{[]int{1, 2}, 3},
			[]any{1, 2, 3},
		},
		{
			"list in names",
			"a IN ( @ids ) OR b in (@ids)",
			"a IN ( $1, $2 ) OR b in ($1, $2)",
			[]any{sql.Named("ids", []int{1, 2})},
			[]any{1, 2},
		},
		{
			"NOT IN expands",
			"a NOT IN (@ids)",
			"a NOT IN ($1)",
			[]any{sql.Named("ids", []int{1})},
			[]any{1},
		},
		{"empty list", "a IN (@ids)", "a IN (NULL)", []any{sql.Named("ids", []int{})}, nil},
		{
			"array outside IN",
			"a = ANY(@ids)",
			"a = ANY($1)",
			[]any{sql.Named("ids", []int{1, 2})},
			[]any{[]int{1, 2}},
		},
		{
			"list in IN and then outside it",
			"a IN (@ids) OR b = ANY(@ids) OR c IN (@ids) OR d = ANY(@ids)",
			"a IN ($1, $2) OR b = ANY($3) OR c IN ($1, $2) OR d = ANY($3)",
			[]any{sql.Named("ids", []int{1, 2})},
			[]any{1, 2, []int{1, 2}},
		},
		{
			"list outside IN and then in it",
			"cardinality(@ids) = 0 OR a IN (@ids)",
			"cardinality($1) = 0 OR a IN ($2, $3)",
			[]any{sql.Named("ids", []int{1, 2})},
			[]any{[]int{1, 2}, 1, 2},
		},
		{
			"empty list in IN and then outside it",
			"a IN (@ids) OR b <> ALL(@ids)",
			"a IN (NULL) OR b <> ALL($1)",
			[]any{sql.Named("ids", []int{})},
			[]any{[]int{}},
		},
		{
			"function ending in IN is not IN",
			"margin(@ids)",
			"margin($1)",
			[]any{sql.Named("ids", []int{1})},
			[]any{[]int{1}},
		},
		{
			"part of a list",
			"a IN (@ids, 9)",
			"a IN ($1, 9)",
			[]any{sql.Named("ids", []int{1})},
			[]any{[]int{1}},
		},
		{"bytes are one value", "a IN (?)", "a IN ($1)", []any{[]byte("x")}, []any{[]byte("x")}},
		{
			"positional slices stay arrays",
			"a = ANY($1)",
			"a = ANY($1)",
			[]any{[]int{1}},
			[]any{[]int{1}},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, bound, err := dialect.Bind(postgres.Dialect, c.in, c.args)
			if err != nil {
				t.Fatal(err)
			}

			if got != c.want || !reflect.DeepEqual(bound, c.bound) {
				t.Errorf("got %q %v, want %q %v", got, bound, c.want, c.bound)
			}
		})
	}
}

func TestBindRepeatsNamedValuesForMarks(t *testing.T) {
	got, bound, err := dialect.Bind(
		sqlite.Dialect,
		"a = @age OR b IN (@ids) OR c = @age + 1 OR d IN (@ids)",
		[]any{sql.Named("age", 18), sql.Named("ids", []int{1, 2})},
	)
	if err != nil {
		t.Fatal(err)
	}

	want := "a = ? OR b IN (?, ?) OR c = ? + 1 OR d IN (?, ?)"
	if wantBound := []any{18, 1, 2, 18, 1, 2}; got != want || !reflect.DeepEqual(bound, wantBound) {
		t.Errorf("got %q %v, want %q %v", got, bound, want, wantBound)
	}
}

func TestBindErrors(t *testing.T) {
	age := sql.Named("age", 18)
	for name, c := range map[string]struct {
		in   string
		args []any
	}{
		"missing argument": {"a = @age AND b = @other", []any{age}},
		"unused argument":  {"a = 1", []any{age}},
		"mixed with $1":    {"a = @age AND b = $1", []any{age, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := dialect.Bind(postgres.Dialect, c.in, c.args); err == nil {
				t.Error("want an error")
			}
		})
	}
}

// On a database whose own placeholders are numbered, ? marks that don't match the
// arguments were sent as they are, and failed as a syntax error near the next word.
func TestBindCountsMarks(t *testing.T) {
	refused := []struct {
		d    dialect.Dialect
		in   string
		args []any
		want string
	}{
		{postgres.Dialect, "a = ? AND b = ?", []any{1}, "has 2 ? marks and 1 arguments"},
		{postgres.Dialect, "a = ?", []any{1, 2}, "has 1 ? marks and 2 arguments"},
		{postgres.Dialect, "a IN (?)", []any{[]int{1}, 2}, "has 1 ? marks and 2 arguments"},
		{
			postgres.Dialect,
			"m ? 'k' AND b = ?",
			[]any{1},
			"jsonb operator, write the placeholders as $1",
		},
		{sqlserver.Dialect, "a = ? AND b = ?", []any{1}, "has 2 ? marks and 1 arguments"},
	}

	for _, c := range refused {
		_, _, err := dialect.Bind(c.d, c.in, c.args)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s, %q: got %v, want %q", c.d.Name(), c.in, err, c.want)
		}
	}

	// Whatever the database may have a use for goes to it.
	for _, c := range []struct {
		d    dialect.Dialect
		in   string
		args []any
	}{
		{postgres.Dialect, "m ? 'k'", nil},
		{postgres.Dialect, "m ? 'k' AND b = $1", []any{1}},
		{postgres.Dialect, "a = 1", []any{1}},
		{postgres.Dialect, "a = '?'", []any{1}},
		{sqlserver.Dialect, "a = @p1 AND b <> '' OR c = ?", []any{1, 2}},
		{mysql.Dialect, "a = ? AND b = ?", []any{1}},
		{sqlite.Dialect, "a = ?1 AND b = ?1", []any{1}},
		{sqlite.Dialect, "a = ?", []any{1, 2}},
	} {
		got, bound, err := dialect.Bind(c.d, c.in, c.args)
		if err != nil || got != c.in || len(bound) != len(c.args) {
			t.Errorf("%s, %q: got %q %v %v", c.d.Name(), c.in, got, bound, err)
		}
	}
}

// temp converts itself only through a pointer, as a Value method with a pointer
// receiver does, which database/sql would not find on the value it is given.
type temp struct{ milli int64 }

func (t *temp) Value() (driver.Value, error) { return t.milli, nil }

func TestPointerValuersAreBoundByPointer(t *testing.T) {
	check := func(t *testing.T, args []any) {
		t.Helper()

		for _, a := range args {
			v, ok := a.(driver.Valuer)
			if !ok {
				t.Fatalf("%T is not a Valuer", a)
			}

			if got, err := v.Value(); err != nil || got != int64(7) {
				t.Errorf("Value() = %v, %v", got, err)
			}
		}
	}

	_, args, err := dialect.Bind(postgres.Dialect, "SELECT $1", []any{temp{7}})
	if err != nil {
		t.Fatal(err)
	}

	check(t, args)

	_, args, err = postgres.Dialect.Render(&qb.Select{
		Columns: []qb.Selected{{Value: qb.Param{Value: temp{7}}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	check(t, args)

	_, args, err = sqlite.Dialect.Render(&qb.Select{
		Columns: []qb.Selected{{Value: qb.Param{Value: qb.Secret{V: temp{7}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	check(t, args)
}

// status is a named element type, as an enum is.
type status string

// statuses is a named slice of it.
type statuses []status

// coded converts itself to something other than its underlying value.
type coded int

func (c coded) Value() (driver.Value, error) { return "code-" + string(rune('0'+c)), nil }

// A slice of a named basic type binds as a slice of the plain type, which the
// driver can encode as one array, on every path that binds an argument. A
// slice whose elements convert themselves is left to them.
func TestNamedSlicesBindAsPlainSlices(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want any
	}{
		{"named element", []status{"draft"}, []string{"draft"}},
		{"named slice", statuses{"draft"}, []string{"draft"}},
		{"named slice of a plain element", namedInts{1, 2}, []int{1, 2}},
		{"plain slice", []string{"a"}, []string{"a"}},
		{"elements that convert themselves", []coded{1}, []coded{1}},
		{"bytes", []byte("x"), []byte("x")},
		{"secret", qb.Secret{V: []status{"draft"}}, qb.Secret{V: []string{"draft"}}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, query := range []string{"SELECT ?", "SELECT $1"} {
				_, args, err := dialect.Bind(postgres.Dialect, query, []any{c.in})
				if err != nil {
					t.Fatal(err)
				}

				if !reflect.DeepEqual(args, []any{c.want}) {
					t.Errorf("Bind(%q) = %#v, want %#v", query, args[0], c.want)
				}
			}

			_, args, err := postgres.Dialect.Render(&qb.Select{
				Columns: []qb.Selected{{Value: qb.Param{Value: c.in}}},
			})
			if err != nil {
				t.Fatal(err)
			}

			if !reflect.DeepEqual(args, []any{c.want}) {
				t.Errorf("Render = %#v, want %#v", args[0], c.want)
			}
		})
	}
}

type namedInts []int

// String escapes follow the dialect: MySQL and MariaDB treat backslashes as
// escapes in single- and double-quoted strings, PostgreSQL does so in E'...'
// and e'...' strings, and SQLite and SQL Server use doubled quotes only (#480).
func TestBindStringEscapes(t *testing.T) {
	age := sql.Named("age", 30)

	cases := []struct {
		name  string
		d     dialect.Dialect
		in    string
		args  []any
		want  string
		bound []any
	}{
		{
			name:  "mysql named arg after backslash single quote",
			d:     mysql.Dialect,
			in:    `SELECT * FROM users WHERE name <> 'it\'s' AND age = @age`,
			args:  []any{age},
			want:  `SELECT * FROM users WHERE name <> 'it\'s' AND age = ?`,
			bound: []any{30},
		},
		{
			name:  "mariadb named arg after backslash single quote",
			d:     mysql.MariaDB,
			in:    `SELECT * FROM users WHERE name <> 'it\'s' AND age = @age`,
			args:  []any{age},
			want:  `SELECT * FROM users WHERE name <> 'it\'s' AND age = ?`,
			bound: []any{30},
		},
		{
			name:  "mysql mark after backslash single quote",
			d:     mysql.Dialect,
			in:    `SELECT * FROM users WHERE name <> 'it\'s' AND age = ?`,
			args:  []any{30},
			want:  `SELECT * FROM users WHERE name <> 'it\'s' AND age = ?`,
			bound: []any{30},
		},
		{
			name:  "mysql list mark after backslash single quote",
			d:     mysql.Dialect,
			in:    `SELECT * FROM users WHERE name <> 'it\'s' AND id IN (?)`,
			args:  []any{[]int{1, 2}},
			want:  `SELECT * FROM users WHERE name <> 'it\'s' AND id IN (?, ?)`,
			bound: []any{1, 2},
		},
		{
			name:  "mysql named arg after backslash double quote",
			d:     mysql.Dialect,
			in:    `SELECT * FROM users WHERE name <> "it\"s" AND age = @age`,
			args:  []any{age},
			want:  `SELECT * FROM users WHERE name <> "it\"s" AND age = ?`,
			bound: []any{30},
		},
		{
			name:  "mariadb named arg after backslash double quote",
			d:     mysql.MariaDB,
			in:    `SELECT * FROM users WHERE name <> "it\"s" AND age = @age`,
			args:  []any{age},
			want:  `SELECT * FROM users WHERE name <> "it\"s" AND age = ?`,
			bound: []any{30},
		},
		{
			name:  "mysql list mark after backslash double quote",
			d:     mysql.Dialect,
			in:    `SELECT * FROM users WHERE name <> "it\"s" AND id IN (?)`,
			args:  []any{[]int{1, 2}},
			want:  `SELECT * FROM users WHERE name <> "it\"s" AND id IN (?, ?)`,
			bound: []any{1, 2},
		},
		{
			name:  "mysql escaped backslash before closing quote",
			d:     mysql.Dialect,
			in:    `SELECT * FROM users WHERE path = 'dir\\' AND age = @age`,
			args:  []any{age},
			want:  `SELECT * FROM users WHERE path = 'dir\\' AND age = ?`,
			bound: []any{30},
		},
		{
			name:  "mysql doubled single quote still binds",
			d:     mysql.Dialect,
			in:    `SELECT * FROM users WHERE name <> 'it''s' AND age = @age`,
			args:  []any{age},
			want:  `SELECT * FROM users WHERE name <> 'it''s' AND age = ?`,
			bound: []any{30},
		},
		{
			name:  "postgres E-string with mark",
			d:     postgres.Dialect,
			in:    `SELECT * FROM users WHERE name <> E'O\'Brien' AND age = ?`,
			args:  []any{30},
			want:  `SELECT * FROM users WHERE name <> E'O\'Brien' AND age = $1`,
			bound: []any{30},
		},
		{
			name:  "postgres lowercase e-string with mark",
			d:     postgres.Dialect,
			in:    `SELECT * FROM users WHERE name <> e'O\'Brien' AND age = ?`,
			args:  []any{30},
			want:  `SELECT * FROM users WHERE name <> e'O\'Brien' AND age = $1`,
			bound: []any{30},
		},
		{
			name:  "postgres E-string with named arg",
			d:     postgres.Dialect,
			in:    `SELECT * FROM users WHERE name <> E'O\'Brien' AND age = @age`,
			args:  []any{age},
			want:  `SELECT * FROM users WHERE name <> E'O\'Brien' AND age = $1`,
			bound: []any{30},
		},
		{
			name:  "postgres E-string escaped backslash before closing quote",
			d:     postgres.Dialect,
			in:    `SELECT * FROM users WHERE path = E'dir\\' AND age = ?`,
			args:  []any{30},
			want:  `SELECT * FROM users WHERE path = E'dir\\' AND age = $1`,
			bound: []any{30},
		},
		{
			name:  "postgres plain doubled quote with mark",
			d:     postgres.Dialect,
			in:    `SELECT * FROM users WHERE name <> 'it''s' AND age = ?`,
			args:  []any{30},
			want:  `SELECT * FROM users WHERE name <> 'it''s' AND age = $1`,
			bound: []any{30},
		},
		{
			name:  "postgres plain trailing backslash closes string",
			d:     postgres.Dialect,
			in:    `SELECT * FROM users WHERE path = 'C:\' AND age = ?`,
			args:  []any{30},
			want:  `SELECT * FROM users WHERE path = 'C:\' AND age = $1`,
			bound: []any{30},
		},
		{
			name:  "postgres keyword ending in E before plain string",
			d:     postgres.Dialect,
			in:    `SELECT * FROM users WHERE col LIKE'a\' AND age = ?`,
			args:  []any{30},
			want:  `SELECT * FROM users WHERE col LIKE'a\' AND age = $1`,
			bound: []any{30},
		},
		{
			name:  "sqlite trailing backslash closes string",
			d:     sqlite.Dialect,
			in:    `SELECT * FROM users WHERE path = 'C:\' AND age = @age`,
			args:  []any{age},
			want:  `SELECT * FROM users WHERE path = 'C:\' AND age = ?`,
			bound: []any{30},
		},
		{
			name:  "sqlserver trailing backslash closes string",
			d:     sqlserver.Dialect,
			in:    `SELECT * FROM users WHERE path = 'C:\' AND age = @age`,
			args:  []any{age},
			want:  `SELECT * FROM users WHERE path = 'C:\' AND age = @p1`,
			bound: []any{30},
		},
		{
			name: "custom dialect with BackslashEscapes reads backslash quotes",
			d: syntaxDialect{
				Dialect: sqlite.Dialect,
				syntax:  &dialect.Syntax{BackslashEscapes: true},
			},
			in:    `SELECT * FROM users WHERE name <> 'it\'s' AND age = @age`,
			args:  []any{age},
			want:  `SELECT * FROM users WHERE name <> 'it\'s' AND age = ?`,
			bound: []any{30},
		},
		{
			name: "custom dialect with EStringBackslashEscapes reads E strings",
			d: syntaxDialect{
				Dialect: sqlite.Dialect,
				syntax:  &dialect.Syntax{EStringBackslashEscapes: true},
			},
			in:    `SELECT * FROM users WHERE name <> E'O\'Brien' AND age = ?`,
			args:  []any{30},
			want:  `SELECT * FROM users WHERE name <> E'O\'Brien' AND age = ?`,
			bound: []any{30},
		},
		{
			name:  "postgres dollar-E is not an E string",
			d:     postgres.Dialect,
			in:    `SELECT * FROM users WHERE name <> $E'it\'s' AND age = ?`,
			args:  []any{30},
			want:  `SELECT * FROM users WHERE name <> $E'it\'s' AND age = ?`,
			bound: []any{30},
		},
		{
			name:  "postgres non-ASCII letter-E is not an E string",
			d:     postgres.Dialect,
			in:    "SELECT * FROM users WHERE name <> \xc3\xa9E'it\\'s' AND age = ?",
			args:  []any{30},
			want:  "SELECT * FROM users WHERE name <> \xc3\xa9E'it\\'s' AND age = ?",
			bound: []any{30},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, bound, err := dialect.Bind(c.d, c.in, c.args)
			if err != nil {
				t.Fatal(err)
			}

			if got != c.want || !reflect.DeepEqual(bound, c.bound) {
				t.Errorf("got %q %v, want %q %v", got, bound, c.want, c.bound)
			}
		})
	}

	// Negative controls: dialects without backslash escapes end the string at
	// the next quote, so 'it\'s' leaves s' opening an unterminated string.
	for _, d := range []dialect.Dialect{sqlite.Dialect, sqlserver.Dialect, postgres.Dialect} {
		t.Run(d.Name()+" plain backslash does not escape quote", func(t *testing.T) {
			_, _, err := dialect.Bind(
				d,
				`SELECT * FROM users WHERE name <> 'it\'s' AND age = @age`,
				[]any{age},
			)
			if err == nil {
				t.Error("want an error because @age sits inside the second quote")
			}
		})
	}

	t.Run("wrapped mysql without the syntax flag uses no escapes", func(t *testing.T) {
		_, _, err := dialect.Bind(
			syntaxDialect{Dialect: mysql.Dialect, syntax: &dialect.Syntax{}},
			`SELECT * FROM users WHERE name <> 'it\'s' AND age = @age`,
			[]any{age},
		)
		if err == nil {
			t.Error("want an error because @age sits inside the second quote")
		}
	})

	// Fragment rendering uses the same escape rule as Bind.
	fragments := []struct {
		name string
		d    dialect.Dialect
		sql  string
		want string
	}{
		{
			name: "mysql fragment single quote escape",
			d:    mysql.Dialect,
			sql:  `name <> 'it\'s' AND age = ?`,
			want: `SELECT name <> 'it\'s' AND age = ?`,
		},
		{
			name: "mariadb fragment double quote escape",
			d:    mysql.MariaDB,
			sql:  `name <> "it\"s" AND age = ?`,
			want: `SELECT name <> "it\"s" AND age = ?`,
		},
		{
			name: "postgres fragment E-string escape",
			d:    postgres.Dialect,
			sql:  `name <> E'O\'Brien' AND age = ?`,
			want: `SELECT name <> E'O\'Brien' AND age = $1`,
		},
	}

	for _, c := range fragments {
		t.Run(c.name, func(t *testing.T) {
			got, args, err := c.d.Render(&qb.Select{
				Columns: []qb.Selected{{
					Value: qb.Fragment{
						SQL:  c.sql,
						Args: []qb.Expr{qb.Param{Value: 30}},
					},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}

			if got != c.want || !reflect.DeepEqual(args, []any{30}) {
				t.Errorf("got %q %v, want %q [30]", got, args, c.want)
			}
		})
	}
}

// Each database has quotes and comments of its own, and what looks like an
// argument inside one stays as it is. Elsewhere the same characters mean
// something else, and arguments in them are bound (#615).
func TestBindQuotesOfEachDatabase(t *testing.T) {
	cases := []struct {
		name string
		d    dialect.Dialect
		in   string
		want string
	}{
		{"mysql backticks", mysql.Dialect, "SELECT `it's @a`, @a", "SELECT `it's @a`, ?"},
		{"mariadb backticks", mysql.MariaDB, "SELECT `a``@a`, @a", "SELECT `a``@a`, ?"},
		{"sqlite backticks", sqlite.Dialect, "SELECT `@a`, @a", "SELECT `@a`, ?"},
		{"sqlite brackets", sqlite.Dialect, "SELECT [it's @a], @a", "SELECT [it's @a], ?"},
		{"sqlserver brackets", sqlserver.Dialect, "SELECT [x]]@a], @a", "SELECT [x]]@a], @p1"},
		{"postgres array index", postgres.Dialect, "SELECT tags[@a]", "SELECT tags[$1]"},
		{
			"postgres nested comment",
			postgres.Dialect,
			"/* a /* b */ @a */ SELECT @a",
			"/* a /* b */ @a */ SELECT $1",
		},
		{
			"sqlserver nested comment",
			sqlserver.Dialect,
			"/* a /* b */ @a */ SELECT @a",
			"/* a /* b */ @a */ SELECT @p1",
		},
		{
			"mysql comments do not nest",
			mysql.Dialect,
			"/* a /* b */ SELECT @a",
			"/* a /* b */ SELECT ?",
		},
		{"a comment is not closed by its own star", sqlite.Dialect, "/*/ @a */ @a", "/*/ @a */ ?"},
		{"mysql hash comment", mysql.Dialect, "SELECT 1 # @a\n+ @a", "SELECT 1 # @a\n+ ?"},
		{"postgres hash operator", postgres.Dialect, "SELECT 5 # @a", "SELECT 5 # $1"},
		{"mysql minus a negative", mysql.Dialect, "SELECT 5--@a", "SELECT 5--?"},
		{"mysql dash comment", mysql.Dialect, "SELECT 1 -- @a\n+ @a", "SELECT 1 -- @a\n+ ?"},
		{"postgres dash comment", postgres.Dialect, "SELECT 1 --@a\n+ @a", "SELECT 1 --@a\n+ $1"},
		{
			"sqlserver variable",
			sqlserver.Dialect,
			"SELECT @@ROWCOUNT, @a",
			"SELECT @@ROWCOUNT, @p1",
		},
		{"dollars in a name", postgres.Dialect, "SELECT a$b$, @a, c$b$", "SELECT a$b$, $1, c$b$"},
		{"mysql has no dollar quotes", mysql.Dialect, "SELECT $$, @a, $$", "SELECT $$, ?, $$"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, bound, err := dialect.Bind(c.d, c.in, []any{sql.Named("a", 1)})
			if err != nil {
				t.Fatal(err)
			}

			if got != c.want || !reflect.DeepEqual(bound, []any{1}) {
				t.Errorf("got %q %v, want %q [1]", got, bound, c.want)
			}

			// The same with a question mark for the argument.
			got, bound, err = dialect.Bind(c.d, strings.ReplaceAll(c.in, "@a", "?"), []any{1})
			if err != nil {
				t.Fatal(err)
			}

			if want := strings.ReplaceAll(c.want, "@a", "?"); got != want ||
				!reflect.DeepEqual(bound, []any{1}) {
				t.Errorf("with a mark, got %q %v, want %q [1]", got, bound, want)
			}
		})
	}
}
