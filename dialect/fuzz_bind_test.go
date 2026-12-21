package dialect_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/skudra-go/ant/dialect"
)

// quotings are the places in a statement where a database reads text and not
// placeholders, each with how a text is written there, on the dialects that have
// it. ok is false for a text that cannot be written there.
var quotings = []struct {
	name     string
	dialects string // empty for all
	write    func(text string) (quoted string, ok bool)
}{
	{"a string", "postgres sqlite sqlserver", func(text string) (string, bool) {
		return "'" + strings.ReplaceAll(text, "'", "''") + "'", true
	}},
	{"a string with backslashes", "mysql mariadb", func(text string) (string, bool) {
		return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(text) + "'", true
	}},
	{"an E string", "postgres", func(text string) (string, bool) {
		return "E'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(text) + "'", true
	}},
	{"a quoted name", "postgres sqlite sqlserver", func(text string) (string, bool) {
		return `"` + strings.ReplaceAll(text, `"`, `""`) + `"`, true
	}},
	{"a name in backticks", "mysql mariadb sqlite", func(text string) (string, bool) {
		return "`" + strings.ReplaceAll(text, "`", "``") + "`", true
	}},
	{"a name in brackets", "sqlserver", func(text string) (string, bool) {
		return "[" + strings.ReplaceAll(text, "]", "]]") + "]", true
	}},
	{"a dollar quote", "postgres", func(text string) (string, bool) {
		return "$q$" + text + "$q$", !strings.Contains(text+"$", "$q$")
	}},
	{"a comment", "", func(text string) (string, bool) {
		// A text that ends or starts with half a marker makes one with its
		// neighbour, and MySQL runs what a /*! holds.
		return "/* " + text + " */", !strings.Contains(text, "/*") && !strings.Contains(text, "*/")
	}},
	{"a line comment", "", func(text string) (string, bool) {
		return "-- " + text + "\n", !strings.ContainsAny(text, "\r\n")
	}},
}

// Raw SQL keeps every string, quoted name and comment as it was written, and
// each argument goes in the place it was given, by its name or by a question
// mark. A query that makes no sense is an error or goes on as it is: it never
// panics. go test runs the seeds; go test -fuzz FuzzBind searches further.
func FuzzBind(f *testing.F) {
	for _, seed := range []string{
		"",
		"plain",
		"@a",
		"?",
		"$1",
		":a",
		"it's @a",
		`\`,
		`\' @a`, // #480
		`C:\`,
		`a''b`,
		`"@a"`,
		"`?`",
		"]@a[",
		"]]",
		"$$ @a",
		"$q $q@a",
		"-- ?",
		"--@a",
		"# ?",
		"/ * @a * /",
		"@@rowcount",
		"tags ? 'x'",
		"a @> b",
		"é@a",
		"\x00@a",
		"\xff?",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, text string) {
		list := []int{7, 8}

		for _, d := range everyDialect {
			for _, q := range quotings {
				if q.dialects != "" &&
					!strings.Contains(" "+q.dialects+" ", " "+d.Name()+" ") {
					continue
				}

				quoted, ok := q.write(text)
				if !ok {
					continue
				}

				check := func(form, query string, want []any, args ...any) {
					t.Helper()

					// What the query should come to: %s for each argument.
					places := make([]any, len(want))

					for i := range want {
						places[i] = d.Placeholder(i + 1)
					}

					sent := fmt.Sprintf(
						"SELECT %s, "+strings.ReplaceAll(quoted, "%", "%%")+
							" x WHERE a = %s AND b IN (%s, %s)",
						places...,
					)

					got, bound, err := dialect.Bind(d, query, args)
					if err != nil {
						t.Fatalf("%s, %s in %s: %v\n%q", d.Name(), form, q.name, err, query)
					}

					if got != sent {
						t.Fatalf(
							"%s, %s in %s:\n got %q\nwant %q",
							d.Name(),
							form,
							q.name,
							got,
							sent,
						)
					}

					if fmt.Sprint(bound) != fmt.Sprint(want) {
						t.Fatalf(
							"%s, %s in %s: bound %v, want %v",
							d.Name(),
							form,
							q.name,
							bound,
							want,
						)
					}
				}

				want := []any{1, "two", 7, 8}

				check(
					"names",
					"SELECT @a, "+quoted+" x WHERE a = @b AND b IN (@list)",
					want,
					sql.Named("list", list),
					sql.Named("b", "two"),
					sql.Named("a", 1),
				)

				check(
					"question marks",
					"SELECT ?, "+quoted+" x WHERE a = ? AND b IN (?)",
					want,
					1,
					"two",
					list,
				)
			}

			// Any text at all as the query.
			for _, args := range [][]any{
				nil,
				{1},
				{list, "two"},
				{sql.Named("a", 1)},
				{sql.Named("a", list), sql.Named("b", nil)},
			} {
				if _, bound, err := dialect.Bind(d, text, args); err == nil && len(args) == 0 &&
					len(bound) != 0 {
					t.Fatalf("%s: %q with no arguments bound %v", d.Name(), text, bound)
				}
			}
		}
	})
}
