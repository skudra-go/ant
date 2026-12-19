package developer_tooling

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
	"github.com/stretchr/testify/require"
)

// tableLog records the table each statement names, keyed by its first word.
type tableLog struct {
	mu     sync.Mutex
	tables []string
}

func (l *tableLog) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	word, _, _ := strings.Cut(strings.TrimSpace(s.SQL), " ")
	l.tables = append(l.tables, strings.ToUpper(word)+" "+s.Table)

	return ctx, nil
}

func (*tableLog) After(context.Context, *ant.Statement, ant.Outcome) {}

func (l *tableLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	taken := l.tables
	l.tables = nil

	return taken
}

// An interceptor learns the one table a statement reads or writes, from the
// model ant built it for, and no table when there are several or none ant
// knows (#433).
func TestStatementTable(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		log := &tableLog{}
		db, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithTracking(true),
			ant.WithInterceptor(log),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		users := fixture.Users
		author := &fixture.User{Name: "author", Email: "author@x"}

		require.NoError(t, db.Users.Insert(ctx, author))
		require.Contains(t, log.take(), "INSERT users")

		require.NoError(t, db.Posts.Insert(ctx, &fixture.Post{UserID: author.ID, Title: "one"}))
		require.Contains(t, log.take(), "INSERT posts")

		_, err = db.Users.InsertMany(
			ctx,
			[]*fixture.User{{Name: "many", Email: "many@x"}},
		)
		require.NoError(t, err)
		require.Contains(t, log.take(), "INSERT users")

		_, err = db.Users.Where(ant.Eq(&users.Name, "author")).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT users"}, log.take())

		_, err = db.Users.Where(ant.Eq(&users.Name, "author")).Count(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT users"}, log.take())

		_, err = db.Users.Include(&users.Posts).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT users", "SELECT posts"}, log.take())

		_, err = db.Posts.IncludeJoined(&fixture.Posts.User).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT "}, log.take())

		_, err = db.Users.Where(ant.Eq(&users.Name, "many")).Update(ctx, ant.Set(&users.Age, 2))
		require.NoError(t, err)
		require.Contains(t, log.take(), "UPDATE users")

		tracked, err := db.Users.Where(ant.Eq(&users.Name, "author")).First(ctx)
		require.NoError(t, err)
		log.take()

		tracked.Age = 40

		require.NoError(t, db.SaveChanges(ctx))
		require.Contains(t, log.take(), "UPDATE users")

		_, err = ant.Raw[fixture.User](db, "SELECT * FROM users").All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT "}, log.take())

		_, err = db.Users.Where(ant.Eq(&users.Name, "many")).Delete(ctx)
		require.NoError(t, err)
		require.Contains(t, log.take(), "DELETE users")
	})
}
