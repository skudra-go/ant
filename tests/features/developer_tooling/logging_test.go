package developer_tooling

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/tests/features/fixture"
)

func TestLogging(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()

		var out bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))

		t.Run("statements log at debug, without values", func(t *testing.T) {
			out.Reset()

			db := fixture.Open[fixture.AppDB](t, target, ant.WithLogger(logger))
			_, err := db.Users.Where(ant.Eq(&Users.Name, "secret-value")).All(ctx)
			require.NoError(t, err)
			require.Contains(t, out.String(), "level=DEBUG")
			require.Contains(t, out.String(), "SELECT")

			require.NotContains(
				t,
				out.String(),
				"secret-value",
				"values stay out of logs by default",
			)
		})

		t.Run("statements log their row count", func(t *testing.T) {
			out.Reset()

			db := fixture.Open[fixture.AppDB](t, target, ant.WithLogger(logger))
			fixture.Seed(t, db)
			out.Reset()

			_, err := db.Users.All(ctx)
			require.NoError(t, err)
			require.Contains(t, out.String(), "rows=3")
		})

		t.Run("LogValues opts in", func(t *testing.T) {
			out.Reset()

			db := fixture.Open[fixture.AppDB](t, target, ant.WithLogger(logger, ant.LogValues()))
			_, err := db.Users.Where(ant.Eq(&Users.Name, "visible-value")).All(ctx)
			require.NoError(t, err)
			require.Contains(t, out.String(), "visible-value")
		})

		// A nullable column is a pointer field, and a pointer's address says
		// nothing, so LogValues shows what it points at.
		t.Run("LogValues shows what a pointer holds", func(t *testing.T) {
			out.Reset()

			db := fixture.Open[fixture.AppDB](t, target, ant.WithLogger(logger, ant.LogValues()))
			bio := "pointed-at-bio"
			require.NoError(
				t,
				db.Users.Insert(ctx, &fixture.User{Name: "p", Email: "p@x", Bio: &bio}),
			)

			require.NoError(t, db.Users.Insert(ctx, &fixture.User{Name: "n", Email: "n@x"}))

			_, err := db.Users.Where(ant.Eq(&Users.Bio, &bio)).All(ctx)
			require.NoError(t, err)
			require.Contains(t, out.String(), "pointed-at-bio")
			require.NotContains(t, out.String(), "0x", "no address is logged")
		})

		t.Run("failures log at error", func(t *testing.T) {
			out.Reset()

			db := fixture.Open[fixture.AppDB](t, target, ant.WithLogger(logger))
			_, err := ant.Raw[any](db, `SELEC`).Exec(ctx)
			require.Error(t, err)
			require.Contains(t, out.String(), "level=ERROR")
		})

		t.Run("slow statements log at warning", func(t *testing.T) {
			out.Reset()

			db := fixture.Open[fixture.AppDB](
				t,
				target,
				ant.WithLogger(logger, ant.SlowThreshold(time.Nanosecond)),
			)

			// A statement can take less than one tick of the clock on Windows, and
			// then no time at all, so run it until one takes some.
			for range 10_000 {
				_, err := db.Users.All(ctx)
				require.NoError(t, err)

				if strings.Contains(out.String(), "level=WARN") {
					return
				}
			}

			t.Fatal("no statement logged at warning")
		})
	})
}

func TestDevelopmentLogging(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		var out bytes.Buffer

		db := fixture.Open[fixture.AppDB](t, target, ant.WithDevelopmentLogger(&out, nil))
		_, err := ant.Raw[int](db, "SELECT 1").All(t.Context())
		require.NoError(t, err)
		require.Contains(t, out.String(), "rows:1 SELECT 1")
	})
}

// ToSQL shows a query's statement.
func TestInspection(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		q := db.Users.Where(ant.Gt(&Users.Age, 18)).OrderBy(&Users.Name).Limit(5)

		text, args, err := q.ToSQL(t.Context())
		require.NoError(t, err)

		// Each database writes its own quotes and placeholders.
		d := db.Dialect()
		require.Contains(
			t,
			text,
			"WHERE "+d.Quote("users")+"."+d.Quote("age")+" > "+d.Placeholder(1)+
				" ORDER BY "+d.Quote("users")+"."+d.Quote("name"),
		)

		// SQL Server pages with OFFSET ... FETCH, which binds the offset too.
		require.Equal(t, 18, args[0])
		require.Equal(t, 5, args[len(args)-1])

		x := 1
		//antvet:ignore not a probe, on purpose: the test checks the error
		_, _, err = db.Users.Where(ant.Gt(&x, 0)).ToSQL(t.Context())
		require.ErrorIs(t, err, ant.ErrNotProbe)
	})
}

// Explain returns the database's plan for a query.
func TestExplain(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		fixture.Lacks(t, target, dialect.ExplainPlan)

		db := fixture.Open[fixture.AppDB](t, target)
		q := db.Users.Where(ant.Gt(&Users.Age, 18)).OrderBy(&Users.Name).Limit(5)

		plan, err := q.Explain(t.Context())
		require.NoError(t, err)
		require.Contains(t, plan, "users")
	})
}
