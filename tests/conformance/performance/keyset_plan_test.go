package performance

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// last keeps the last statement a context ran.
type last struct {
	sql  string
	args []any
}

func (l *last) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	l.sql, l.args = s.SQL, s.Args

	return ctx, nil
}

func (*last) After(context.Context, *ant.Statement, ant.Outcome) {}

var (
	removed = regexp.MustCompile(`Rows Removed by Filter: (\d+)`)
	single  = regexp.MustCompile(`^SEARCH users USING INDEX by_name(_desc)? \(name[<>]\?\)\n$`)
)

// A page of After, or a group of ChunkByKey, starts reading an index at the
// cursor's place. The condition (a > x) OR (a = x AND id > y) alone is one no
// index can seek to, so the database read every row before the page, as OFFSET
// does.
func TestCursorSeeksIntoTheIndex(t *testing.T) {
	const rows = 5000

	testdb.ForOnly(t, []string{"postgres", "sqlite"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		seen := &last{}

		app, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithInterceptor(seen),
		)
		require.NoError(t, err)
		t.Cleanup(func() { app.Close() })

		users := make([]*fixture.User, rows)

		for i := range users {
			name := fmt.Sprintf("u%05d", i/2) // two of each name, so the key breaks ties
			users[i] = &fixture.User{Name: name, Email: strconv.Itoa(i), Age: i}
		}

		_, err = app.Users.InsertMany(ctx, users)
		require.NoError(t, err)

		for _, statement := range []string{
			`CREATE INDEX by_name ON users (name, id)`,
			`CREATE INDEX by_name_desc ON users (name DESC, id)`,
			`ANALYZE`,
		} {
			_, err := target.DB.ExecContext(ctx, statement)
			require.NoError(t, err)
		}

		for name, q := range map[string]*ant.Query[fixture.User]{
			"ascending":  app.Users.OrderBy(&fixture.Users.Name),
			"descending": app.Users.OrderByDesc(&fixture.Users.Name),
		} {
			t.Run(name, func(t *testing.T) {
				deep, err := q.After(ctx, "", rows-101)
				require.NoError(t, err)

				page, err := q.After(ctx, deep.Next, 10)
				require.NoError(t, err)
				require.Len(t, page.Items, 10)

				skipped, plan := explain(t, target, seen)
				require.LessOrEqual(t, skipped, 2, "rows read before the page:\n%s", plan)
			})
		}
	})
}

// explain returns how many rows the statement read and dropped, and its plan.
// SQLite does not count them, so there a plan counts as all of them unless it
// searches one index from the cursor's name on, with nothing left to sort.
func explain(t *testing.T, target testdb.Target, s *last) (int, string) {
	t.Helper()

	command, column := "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) ", 0

	if target.Name == "sqlite" {
		command, column = "EXPLAIN QUERY PLAN ", 3
	}

	rows, err := target.DB.QueryContext(t.Context(), command+s.sql, s.args...)
	require.NoError(t, err)

	defer rows.Close()

	names, err := rows.Columns()
	require.NoError(t, err)

	var plan strings.Builder

	for rows.Next() {
		values := make([]any, len(names))

		for i := range values {
			values[i] = new(any)
		}

		var line string

		values[column] = &line
		require.NoError(t, rows.Scan(values...))
		plan.WriteString(line + "\n")
	}

	require.NoError(t, rows.Err())

	text := plan.String()

	if target.Name == "sqlite" {
		if single.MatchString(text) {
			return 0, text
		}

		return 1 << 30, text
	}

	if m := removed.FindStringSubmatch(text); m != nil {
		n, err := strconv.Atoi(m[1])
		require.NoError(t, err)

		return n, text
	}

	return 0, text
}
