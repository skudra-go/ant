package migrations

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/migrate"
)

// Config.Connect makes the pool of the commands, for an application that opens its own
// and gives it to ant.Wrap: a driver under another name, one wrapped for tracing, or a
// connector whose password changes.
func TestConnect(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		var (
			pools []*sql.DB
			got   []string
		)

		p.config.DSN = ""

		p.config.Connect = func(_ context.Context, dsn string) (*sql.DB, error) {
			pool, err := sql.Open(p.target.Dialect.DriverName(), p.target.DSN)
			pools, got = append(pools, pool), append(got, dsn)

			return pool, err
		}

		must[V1DB](p, "diff", "start")
		must[V1DB](p, "check")
		must[V1DB](p, "schema-dump")
		require.Empty(t, pools, "a command that needs no database makes no pool")

		require.Contains(t, must[V1DB](p, "up"), "(from Config.Connect)")

		commands := [][]string{
			{"status"},
			{"drift"},
			{"baseline"},
			{"repair"},
			{"seed"},
			{"db-show"},
			{"up", "--dry-run"},
		}

		for _, command := range commands {
			must[V1DB](p, command...)
		}

		_, err := run[V1DB](p, "reset", "--confirm", "another")
		require.ErrorIs(t, err, migrate.ErrUnconfirmed)

		require.Len(t, pools, len(commands)+2)

		for i, pool := range pools {
			require.Empty(t, got[i], "no DSN was given")
			require.ErrorContains(t, pool.Ping(), "database is closed")
		}

		t.Run("it gets the DSN that was given", func(t *testing.T) {
			require.Contains(t, must[V1DB](p, "status", "--dsn", "from-a-flag"), "(from --dsn)")
			require.Equal(t, "from-a-flag", got[len(got)-1])
		})

		t.Run("its error stops the command", func(t *testing.T) {
			refused := errors.New("no credentials")

			p.config.Connect = func(context.Context, string) (*sql.DB, error) {
				return nil, refused
			}

			_, err := run[V1DB](p, "status")
			require.ErrorIs(t, err, refused)

			p.config.Connect = func(context.Context, string) (*sql.DB, error) { return nil, nil }
			_, err = run[V1DB](p, "status")
			require.ErrorContains(t, err, "Config.Connect returned no pool")
		})

		t.Run("a pool that cannot connect is closed", func(t *testing.T) {
			var pool *sql.DB

			p.config.Connect = func(context.Context, string) (*sql.DB, error) {
				pool = sql.OpenDB(refusing{})

				return pool, nil
			}

			_, err := run[V1DB](p, "status")
			require.ErrorIs(t, err, errRefusing)
			require.ErrorContains(t, pool.Ping(), "database is closed")
		})
	})
}

var errRefusing = errors.New("refused")

// refusing is a connector with no database behind it.
type refusing struct{}

func (refusing) Connect(context.Context) (driver.Conn, error) { return nil, errRefusing }
func (refusing) Driver() driver.Driver                        { return nil }
