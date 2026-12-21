package migrations

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// locking are the databases where a session that only read a table keeps others
// from changing it, and up can limit how long it waits for that.
var locking = []string{"postgres", "mysql", "mariadb", "sqlserver"}

// hold keeps items locked until the function it returns is called.
func (p *project) hold() func() {
	p.t.Helper()

	tx, err := p.target.DB.BeginTx(p.t.Context(), &sql.TxOptions{})
	require.NoError(p.t, err)

	query := "SELECT count(*) FROM items"

	if p.target.Name == "sqlserver" {
		query += " WITH (TABLOCK, HOLDLOCK)"
	}

	var n int
	require.NoError(p.t, tx.QueryRowContext(p.t.Context(), query).Scan(&n))

	release := func() { _ = tx.Rollback() }
	p.t.Cleanup(release)

	return release
}

// A change that waits for a lock keeps every later query of the table waiting
// behind it, so up gives up, and says what to change (#184).
func TestLockTimeout(t *testing.T) {
	// It holds a transaction open, which a CREATE INDEX CONCURRENTLY in any other
	// test would wait behind.
	fixture.Serial(t)

	eachOf(t, locking, func(t *testing.T, p *project) {
		p.config.HistoryTable = "timeout_history"
		p.write("versions/0001_items.up.sql", "CREATE TABLE items (id int);")
		must[V1DB](p, "up")
		p.write("versions/0002_name.up.sql", "ALTER TABLE items ADD name varchar(50);")

		release := p.hold()

		started := time.Now()
		_, err := run[V1DB](p, "up", "--lock-timeout", "1s")
		require.ErrorContains(t, err, "It waited 1s for a lock")
		require.ErrorContains(t, err, "--lock-timeout")
		require.Less(t, time.Since(started), 20*time.Second)
		require.Equal(t, []string{"id"}, p.columns("items"))

		release()

		if !p.rollsBack() {
			must[V1DB](p, "repair")
		}

		must[V1DB](p, "up")
		require.Equal(t, []string{"id", "name"}, p.columns("items"))
	})
}

func TestLockTimeoutByDefault(t *testing.T) {
	// It holds a transaction open, which a CREATE INDEX CONCURRENTLY in any other
	// test would wait behind.
	fixture.Serial(t)

	eachOf(t, []string{"postgres", "sqlserver"}, func(t *testing.T, p *project) {
		p.config.HistoryTable = "default_timeout_history"
		p.write("versions/0001_items.up.sql", "CREATE TABLE items (id int);")
		must[V1DB](p, "up")
		p.write("versions/0002_name.up.sql", "ALTER TABLE items ADD name varchar(50);")

		release := p.hold()

		t.Run("a migration in a transaction waits five seconds", func(t *testing.T) {
			_, err := run[V1DB](p, "up")
			require.ErrorContains(t, err, "It waited 5s for a lock")
		})

		t.Run("0 waits for as long as it takes", func(t *testing.T) {
			time.AfterFunc(migrate.DefaultLockTimeout+time.Second, release)
			must[V1DB](p, "up", "--lock-timeout", "0")
			require.Equal(t, []string{"id", "name"}, p.columns("items"))
		})
	})
}

// up runs on a connection of the application's pool, which gets it back as it
// was.
func TestLockTimeoutStaysOutOfThePool(t *testing.T) {
	setting := map[string]string{
		"postgres":  "SELECT current_setting('lock_timeout')",
		"mysql":     "SELECT concat(@@SESSION.lock_wait_timeout, ' ', @@SESSION.innodb_lock_wait_timeout)",
		"mariadb":   "SELECT concat(@@SESSION.lock_wait_timeout, ' ', @@SESSION.innodb_lock_wait_timeout)",
		"sqlserver": "SELECT @@LOCK_TIMEOUT",
	}

	eachOf(t, locking, func(t *testing.T, p *project) {
		db := open[V1DB](p)
		db.DB().SetMaxOpenConns(1)

		read := func(ctx context.Context) string {
			var out string
			require.NoError(t, db.DB().QueryRowContext(ctx, setting[p.target.Name]).Scan(&out))

			return out
		}

		before := read(t.Context())
		config := p.config
		config.LockTimeout = 3 * time.Second

		p.write("versions/0001_items.up.sql", "CREATE TABLE items (id int);")
		p.write("versions/0002_plain.up.sql", "-- ant:no-transaction\nCREATE TABLE more (id int);")
		require.NoError(t, migrate.Up(t.Context(), db, config))
		require.Equal(t, before, read(t.Context()))

		p.write("versions/0003_bad.up.sql", "INSERT INTO items (nope) VALUES (1);")
		require.Error(t, migrate.Up(t.Context(), db, config))
		require.Equal(t, before, read(t.Context()), "after a failure too")
	})
}

func TestLockTimeoutValues(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/0001_items.up.sql", "CREATE TABLE items (id int);")

		for _, bad := range []string{"30", "-1s", "soon"} {
			_, err := run[V1DB](p, "up", "--lock-timeout", bad)
			require.ErrorContains(t, err, "such as 30s")
		}

		require.Empty(t, p.columns("items"))
		must[V1DB](p, "up", "--lock-timeout", "30s")
	})
}
