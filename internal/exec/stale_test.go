package exec

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

var errStale = errors.New("stale")

func init() {
	RegisterStale(func(err error) bool { return errors.Is(err, errStale) })
}

// refusing is a driver whose connections fail their first statements.
type refusing struct {
	driver.Conn
	err  error
	left *int // how many more statements fail
	ran  *int
}

func (r refusing) Connect(context.Context) (driver.Conn, error) { return r, nil }
func (r refusing) Driver() driver.Driver                        { return nil }
func (r refusing) Close() error                                 { return nil }

func (r refusing) fail() error {
	*r.ran++

	if *r.left == 0 {
		return nil
	}

	*r.left--

	return r.err
}

func (r refusing) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(1), r.fail()
}

func (r refusing) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	if err := r.fail(); err != nil {
		return nil, err
	}

	return none{}, nil
}

type none struct{ driver.Rows }

func (none) Columns() []string { return nil }
func (none) Close() error      { return nil }

// A stale statement runs again until a connection takes it. One that every
// connection refuses gives its error after one run for each, and any other error
// comes back at once.
func TestAStaleStatementRunsAgain(t *testing.T) {
	other := errors.New("syntax error")

	for _, c := range []struct {
		name  string
		err   error
		fails int
		idle  int
		ran   int
		want  error
	}{
		{"it works", nil, 0, 1, 1, nil},
		{"once stale", errStale, 1, 1, 2, nil},
		{"with no connection kept open", errStale, 1, -1, 2, nil},
		{"always stale", errStale, 100, 1, 2, errStale},
		{"another error", other, 100, 1, 1, other},
	} {
		run := func(t *testing.T, statement func(Executor) error) {
			left, ran := c.fails, 0

			db := sql.OpenDB(refusing{err: c.err, left: &left, ran: &ran})
			defer db.Close()

			db.SetMaxIdleConns(c.idle)

			require.ErrorIs(t, statement(DB(db)), c.want)
			require.Equal(t, c.ran, ran)
		}

		t.Run(c.name+", exec", func(t *testing.T) {
			run(t, func(e Executor) error {
				_, err := e.ExecContext(t.Context(), "UPDATE")

				return err
			})
		})

		t.Run(c.name+", query", func(t *testing.T) {
			run(t, func(e Executor) error {
				rows, err := e.QueryContext(t.Context(), "SELECT")
				if err != nil {
					return err
				}

				return rows.Close()
			})
		})
	}
}

// On a connection of its own or in a transaction, the failure may have ended the
// transaction, so running the statement again is for whoever began it.
func TestAStaleStatementOnAHeldConnectionRunsOnce(t *testing.T) {
	left, ran := 1, 0

	db := sql.OpenDB(refusing{err: errStale, left: &left, ran: &ran})
	defer db.Close()

	conn, err := db.Conn(t.Context())
	require.NoError(t, err)

	defer conn.Close()

	_, err = Conn(conn).ExecContext(t.Context(), "UPDATE")
	require.ErrorIs(t, err, errStale)
	require.Equal(t, 1, ran)
}
