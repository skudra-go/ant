package developer_tooling

import (
	"bytes"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/qb"
	"github.com/skudra-go/ant/schema"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func openDevelopmentDB(t *testing.T, target testdb.Target, options ...ant.Option) *fixture.AppDB {
	t.Helper()
	db, err := ant.Open[fixture.AppDB](t.Context(), target.Dialect, target.DSN, options...)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	return db
}

func TestDevelopmentLogging(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		var (
			out   bytes.Buffer
			level slog.LevelVar
		)
		level.Set(slog.LevelDebug)

		db := openDevelopmentDB(t, target, ant.WithDevelopmentLogger(&out, &level))
		out.Reset()

		_, err := ant.Raw[string](db, "SELECT ? /* kept: ? */", "private-value").All(ctx)
		require.NoError(t, err)

		line := out.String()
		require.Regexp(t, `development_logger_test\.go:\d+`, line)
		require.Contains(t, line, "ms")
		require.Contains(t, line, "rows:1")
		require.Contains(t, line, "SELECT "+target.Dialect.Placeholder(1)+" /* kept: ? */")
		require.NotContains(t, line, "private-value")
		require.NotContains(t, line, "\x1b")
		require.Equal(t, 1, strings.Count(line, "\n"))

		level.Set(slog.LevelWarn)
		out.Reset()

		_, err = ant.Raw[int](db, "SELECT 1").All(ctx)
		require.NoError(t, err)
		require.Empty(t, out.String())

		_, err = ant.Raw[any](db, "SELEC").Exec(ctx)
		require.Error(t, err)
		require.Contains(t, out.String(), "ERROR "+ant.SafeErrorText(err))

		var dev bytes.Buffer

		session := ant.Session(db, ant.WithDevelopmentLogger(&dev, nil, ant.LogValues()))
		text := "O'Reilly?"
		_, err = ant.Raw[string](
			session,
			"SELECT COALESCE(?, ?)",
			&text,
			qb.Secret{V: "hidden-value"},
		).All(ctx)
		require.NoError(t, err)
		require.Contains(t, dev.String(), "'O''Reilly?'")
		require.Contains(t, dev.String(), "[redacted]")
		require.NotContains(t, dev.String(), "hidden-value")

		dev.Reset()

		_, err = ant.Raw[string](session, "SELECT ?", "a\nb\x1b[31m").All(ctx)
		require.NoError(t, err)
		require.Contains(t, dev.String(), `a\nb\x1b[31m`)
		require.Equal(t, 1, strings.Count(dev.String(), "\n"))

		dev.Reset()

		secret := sql.Null[any]{V: qb.Secret{V: "hidden-value"}, Valid: true}
		values, err := ant.Raw[string](session, "SELECT ?", secret).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"hidden-value"}, values)
		require.Contains(t, dev.String(), "SELECT [redacted]")
		require.NotContains(t, dev.String(), "hidden-value")

		dev.Reset()

		_, err = ant.Raw[any](session, "SELEC ?", secret).Exec(ctx)
		require.Error(t, err)
		require.Contains(t, dev.String(), "ERROR "+ant.SafeErrorText(err))
		require.NotContains(t, dev.String(), "hidden-value")

		dev.Reset()

		_, err = ant.Raw[string](session, "SELECT ?", unboundString("unconverted-value")).All(ctx)
		require.Error(t, err)
		require.Contains(t, dev.String(), "SELECT "+target.Dialect.Placeholder(1))
		require.NotContains(t, dev.String(), "unconverted-value")

		dev.Reset()

		_, err = ant.Raw[any](
			session,
			"SELECT ?, ?",
			"visible",
			unboundString("opaque-driver-value"),
		).Exec(ctx)
		require.ErrorContains(t, err, "opaque-driver-value")

		require.Contains(
			t,
			dev.String(),
			"SELECT "+fixtureLiteral(t, target, "visible")+", "+target.Dialect.Placeholder(2),
		)

		require.Contains(t, dev.String(), ant.SafeErrorText(err))
		require.NotContains(t, dev.String(), "opaque-driver-value")

		dev.Reset()

		_, err = ant.Raw[any](session, "SELEC").Exec(ctx)
		require.Error(t, err)
		require.Contains(t, dev.String(), "ERROR ")
		require.NotContains(t, dev.String(), "ERROR ERROR:")
	})
}

func fixtureLiteral(t *testing.T, target testdb.Target, value string) string {
	t.Helper()

	d, err := schema.Of(target.Dialect)
	require.NoError(t, err)

	return d.Literal(value)
}

type unboundString string

func (v unboundString) Value() (driver.Value, error) { return nil, errors.New(string(v)) }

func TestDevelopmentLoggingBatchCaller(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		var out bytes.Buffer

		ctx := t.Context()
		db := openDevelopmentDB(t, target, ant.WithDevelopmentLogger(&out, nil))
		user := &fixture.User{Name: "test", Email: "caller@example.com"}
		require.NoError(t, db.Users.Insert(ctx, user))
		out.Reset()

		_, err := db.Posts.InsertMany(ctx, []*fixture.Post{{UserID: user.ID, Title: "post"}})
		require.NoError(t, err)
		require.Contains(t, out.String(), "INSERT INTO "+target.Dialect.Quote("posts"))
		require.NotContains(t, out.String(), "slices/iter.go")

		for line := range strings.Lines(out.String()) {
			require.Regexp(t, `development_logger_test\.go:\d+`, line)
		}

		out.Reset()

		const levels = 4

		users, err := includePostsAndAuthors(db.Users.Query(), levels).All(ctx)
		require.NoError(t, err)
		require.Len(t, users, 1)
		require.Len(t, users[0].Posts, 1)
		require.Contains(t, out.String(), "FROM "+target.Dialect.Quote("posts"))
		require.Equal(t, 1+2*levels, strings.Count(out.String(), "\n"))
		require.NotContains(t, out.String(), "slices/iter.go")

		for line := range strings.Lines(out.String()) {
			require.Regexp(t, `development_logger_test\.go:\d+`, line)
		}
	})
}

func includePostsAndAuthors(q *ant.Query[fixture.User], levels int) *ant.Query[fixture.User] {
	if levels == 0 {
		return q
	}

	return q.Include(
		&fixture.Users.Posts,
		func(posts *ant.Query[fixture.Post]) *ant.Query[fixture.Post] {
			return posts.IncludeOne(
				&fixture.Posts.User,
				func(users *ant.Query[fixture.User]) *ant.Query[fixture.User] {
					return includePostsAndAuthors(users, levels-1)
				},
			)
		},
	)
}

func TestDevelopmentLoggingTimeReplay(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		var out bytes.Buffer

		db := openDevelopmentDB(t, target, ant.WithDevelopmentLogger(&out, nil, ant.LogValues()))

		ddl := fmt.Sprintf(
			"CREATE TABLE logger_moments (at %s NOT NULL)",
			fixture.Timestamps[target.Name],
		)
		_, err := target.DB.ExecContext(ctx, ddl)
		require.NoError(t, err)

		at := time.Date(2026, 12, 25, 20, 25, 25, 123456789, time.FixedZone("west", -5*60*60))
		for _, value := range []time.Time{at, {}} {
			out.Reset()

			_, err = ant.Raw[any](db, "INSERT INTO logger_moments (at) VALUES (?)", value).Exec(ctx)
			require.NoError(t, err)
			insert := loggedSQL(t, &out, "INSERT ")
			out.Reset()

			n, err := ant.Raw[int](
				db,
				"SELECT COUNT(*) FROM logger_moments WHERE at = ?",
				value,
			).First(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, *n)
			selection := loggedSQL(t, &out, "SELECT ")

			var replayed int

			require.NoError(t, target.DB.QueryRowContext(ctx, selection).Scan(&replayed))
			require.Equal(t, 1, replayed, selection)

			_, err = target.DB.ExecContext(ctx, "DELETE FROM logger_moments")
			require.NoError(t, err)
			_, err = target.DB.ExecContext(ctx, insert)
			require.NoError(t, err, insert)

			n, err = ant.Raw[int](
				db,
				"SELECT COUNT(*) FROM logger_moments WHERE at = ?",
				value,
			).First(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, *n, insert)

			_, err = target.DB.ExecContext(ctx, "DELETE FROM logger_moments")
			require.NoError(t, err)
		}
	})
}

func loggedSQL(t *testing.T, out *bytes.Buffer, verb string) string {
	t.Helper()

	_, statement, found := strings.Cut(out.String(), " "+verb)
	require.True(t, found, "no %s in %q", verb, out.String())
	require.Equal(t, 1, strings.Count(out.String(), "\n"))

	return verb + strings.TrimSuffix(statement, "\n")
}

func TestDevelopmentLoggingSharedOption(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		var out bytes.Buffer

		option := ant.WithDevelopmentLogger(&out, nil)
		first := openDevelopmentDB(t, target, option)
		second := openDevelopmentDB(t, target, option)

		const statements = 8

		ctx := t.Context()
		errs := make(chan error, statements)

		var running sync.WaitGroup

		for i := range statements {
			db := first

			if i%2 == 1 {
				db = second
			}

			running.Go(func() {
				_, err := ant.Raw[int](db, "SELECT 1").All(ctx)
				errs <- err
			})
		}

		running.Wait()
		close(errs)

		for err := range errs {
			require.NoError(t, err)
		}

		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		require.Len(t, lines, statements)

		for _, line := range lines {
			require.True(t, strings.HasSuffix(line, "rows:1 SELECT 1"), "%q", line)
		}
	})
}

func TestDevelopmentLoggingSlow(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		var out bytes.Buffer

		db := openDevelopmentDB(
			t,
			target,
			ant.WithDevelopmentLogger(&out, slog.LevelWarn, ant.SlowThreshold(time.Nanosecond)),
		)

		for range 10_000 {
			out.Reset()

			_, err := db.Users.Where(ant.Eq(&fixture.Users.ID, 0)).All(t.Context())
			require.NoError(t, err)

			if out.Len() > 0 {
				require.Contains(t, out.String(), " SLOW rows:0 SELECT ")

				return
			}
		}

		t.Fatal("no slow statement was logged")
	})
}
