package migrations

import (
	"context"
	"crypto/rand"
	"database/sql"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/migrate"
)

const rightsPassword = "Ant_test_1!"

// rights is what a user gets to migrate with, and what is taken from it once there
// is nothing left to create. @hist is the schema of the history, @home the
// database of the connection, and @user the user.
type rights struct{ before, grant, revoke, after []string }

var rightsOf = map[string]rights{
	"postgres": {
		before: []string{"CREATE ROLE @user LOGIN PASSWORD '" + rightsPassword + "'"},
		// The role owns the schema, and still may create none.
		grant: []string{
			"CREATE SCHEMA @hist AUTHORIZATION @user",
			"DO $$ BEGIN EXECUTE format('GRANT USAGE, CREATE ON SCHEMA %I TO @user', current_schema()); END $$",
		},
		revoke: []string{
			"ALTER SCHEMA @hist OWNER TO CURRENT_USER",
			"GRANT USAGE ON SCHEMA @hist TO @user",
			"DO $$ BEGIN EXECUTE format('REVOKE CREATE ON SCHEMA %I FROM @user', current_schema()); END $$",
		},
		after: []string{"DROP SCHEMA @hist CASCADE", "DROP OWNED BY @user", "DROP ROLE @user"},
	},
	"mysql":   mysqlRights,
	"mariadb": mysqlRights,
	"sqlserver": {
		before: []string{
			"CREATE LOGIN @user WITH PASSWORD = '" + rightsPassword + "'",
			"CREATE USER @user FOR LOGIN @user",
		},
		grant: []string{
			"CREATE SCHEMA @hist",
			"GRANT CREATE TABLE TO @user",
			"GRANT ALTER, SELECT, INSERT, UPDATE, DELETE ON SCHEMA::@hist TO @user",
			"GRANT ALTER, SELECT, INSERT, UPDATE, DELETE ON SCHEMA::dbo TO @user",
		},
		revoke: []string{
			"REVOKE CREATE TABLE FROM @user",
			"REVOKE ALTER ON SCHEMA::@hist FROM @user",
			"REVOKE ALTER ON SCHEMA::dbo FROM @user",
		},
		after: []string{"DROP LOGIN @user"},
	},
}

var mysqlRights = rights{
	before: []string{"CREATE USER @user@'%' IDENTIFIED BY '" + rightsPassword + "'"},
	grant: []string{
		"CREATE SCHEMA @hist",
		"GRANT SELECT, INSERT, UPDATE, DELETE, CREATE ON @hist.* TO @user@'%'",
		"GRANT SELECT, INSERT, UPDATE, DELETE, CREATE ON @home.* TO @user@'%'",
	},
	revoke: []string{
		"REVOKE CREATE ON @hist.* FROM @user@'%'",
		"REVOKE CREATE ON @home.* FROM @user@'%'",
	},
	after: []string{"DROP SCHEMA @hist", "DROP USER @user@'%'"},
}

type rightsDB struct{ ant.Context }

// A user migrates with the rights its migrations need and no more. A database
// checks the right to create a schema or a table before it looks whether it is
// there, so what exists must not be asked for: not an administrator's empty schema
// on the first deploy, and not the history table on any later one.
func TestUpNeedsNoRightToCreateWhatIsThere(t *testing.T) {
	servers := []string{"postgres", "mysql", "mariadb", "sqlserver"}

	testdb.ForOnly(t, servers, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		r := rightsOf[target.Name]
		id := strings.ToLower(rand.Text())
		user, schema := "u_"+id, "hist_"+id

		var home string

		if strings.HasPrefix(target.Name, "m") {
			require.NoError(t, target.DB.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&home))
		}

		names := strings.NewReplacer("@user", user, "@hist", schema, "@home", home)

		run := func(ctx context.Context, statements []string) {
			t.Helper()

			for _, statement := range statements {
				_, err := target.DB.ExecContext(ctx, names.Replace(statement))
				require.NoError(t, err, statement)
			}
		}

		run(ctx, r.before)

		// The pools of the user must be closed before it can go.
		var pools []*sql.DB

		t.Cleanup(func() {
			for _, pool := range pools {
				pool.Close()
			}

			run(context.Background(), r.after)
		})

		run(ctx, r.grant)

		open := func() *rightsDB {
			pool, err := sql.Open(
				target.Dialect.DriverName(),
				dsnFor(t, target, user),
			)
			require.NoError(t, err)

			pools = append(pools, pool)
			db, err := ant.Wrap[rightsDB](target.Dialect, pool)
			require.NoError(t, err)

			return db
		}

		config := migrate.Config{
			FS: fstest.MapFS{
				"versions/0001_things.sql": {Data: []byte("CREATE TABLE things (id int);")},
			},
			HistorySchema: schema,
		}

		states := func(db *rightsDB) migrate.State {
			t.Helper()

			entries, err := migrate.Status(ctx, db, config)
			require.NoError(t, err)
			require.Len(t, entries, 1)

			return entries[0].State
		}

		db := open()
		require.Equal(t, migrate.Pending, states(db))
		require.NoError(t, migrate.Up(ctx, db, config), "into an empty schema")
		require.NoError(t, migrate.Up(ctx, db, config), "again")

		run(ctx, r.revoke)

		db = open()
		require.NoError(t, migrate.Up(ctx, db, config), "with nothing left to create")
		require.Equal(t, migrate.Done, states(db))
	})
}

// Without the schema, up makes it, and status says that nothing has run.
func TestUpMakesTheHistorySchema(t *testing.T) {
	servers := []string{"postgres", "mysql", "mariadb", "sqlserver"}

	testdb.ForOnly(t, servers, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[rightsDB](target.Dialect, target.DB)
		require.NoError(t, err)

		config := migrate.Config{
			FS: fstest.MapFS{
				"versions/0001_things.sql": {Data: []byte("CREATE TABLE things (id int);")},
			},
			HistorySchema: "hist_" + strings.ToLower(rand.Text()),
		}

		t.Cleanup(func() {
			drop := "DROP SCHEMA " + config.HistorySchema

			if target.Name == "postgres" {
				drop += " CASCADE"
			}

			// SQL Server drops no schema with a table in it, and the test's
			// database goes with both.
			if target.Name != "sqlserver" {
				_, err := target.DB.ExecContext(context.Background(), drop)
				require.NoError(t, err)
			}
		})

		entries, err := migrate.Status(ctx, db, config)
		require.NoError(t, err)
		require.Equal(t, migrate.Pending, entries[0].State)
		require.NoError(t, migrate.Up(ctx, db, config))
		require.NoError(t, migrate.Up(ctx, db, config))
	})
}

func dsnFor(t *testing.T, target testdb.Target, user string) string {
	t.Helper()

	if strings.HasPrefix(target.Name, "m") {
		cfg, err := mysql.ParseDSN(target.DSN)
		require.NoError(t, err)

		cfg.User, cfg.Passwd = user, rightsPassword

		return cfg.FormatDSN()
	}

	u, err := url.Parse(target.DSN)
	require.NoError(t, err)

	u.User = url.UserPassword(user, rightsPassword)

	return u.String()
}

type rightsThing struct{ ID int64 }

func (rightsThing) Configure(b *ant.ModelBuilder[rightsThing]) { b.Schema("ant_rights_test") }

type rightsCreatedDB struct {
	ant.Context
	Things ant.Table[rightsThing]
}

// EnsureCreated asks for no schema that is there either.
func TestEnsureCreatedNeedsNoRightToCreateWhatIsThere(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		user := "u_" + strings.ToLower(rand.Text())

		run := func(ctx context.Context, statement string) {
			t.Helper()

			_, err := target.DB.ExecContext(ctx, statement)
			require.NoError(t, err, statement)
		}

		run(ctx, "CREATE ROLE "+user+" LOGIN PASSWORD '"+rightsPassword+"'")
		run(ctx, "CREATE SCHEMA ant_rights_test AUTHORIZATION "+user)

		run(
			ctx,
			"DO $$ BEGIN EXECUTE format('GRANT USAGE ON SCHEMA %I TO "+user+"', current_schema()); END $$",
		)

		pool, err := sql.Open(target.Dialect.DriverName(), dsnFor(t, target, user))
		require.NoError(t, err)

		t.Cleanup(func() {
			pool.Close()
			run(context.Background(), "DROP SCHEMA ant_rights_test CASCADE")
			run(context.Background(), "DROP OWNED BY "+user)
			run(context.Background(), "DROP ROLE "+user)
		})

		db, err := ant.Wrap[rightsCreatedDB](target.Dialect, pool)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))
		require.NoError(t, db.EnsureCreated(ctx))
	})
}
