package developer_tooling

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// A connection that is lost while a statement runs is the database being
// unavailable, whatever the driver says about it: ErrInvalidConn, an unexpected
// end of the stream, or a connection reset. It is not run again by itself, since
// the server may have run the statement.
func TestALostConnectionIsUnavailable(t *testing.T) {
	servers := []string{"postgres", "mysql", "mariadb", "sqlserver"}

	testdb.ForOnly(t, servers, func(t *testing.T, target testdb.Target) {
		type DB struct{ ant.Context }

		for _, reset := range []bool{false, true} {
			t.Run(fmt.Sprintf("reset=%v", reset), func(t *testing.T) {
				ctx := t.Context()

				db, err := ant.Wrap[DB](
					target.Dialect,
					target.Cut(t, target.Dialect.DriverName(), reset),
				)
				require.NoError(t, err)

				check := func(t *testing.T, err error) {
					t.Helper()
					require.Error(t, err)
					t.Logf("%T: %v", err, err)
					require.Equal(t, ant.KindUnavailable, ant.KindOf(err), "%v", err)
					require.False(t, ant.IsRetryable(err))
				}

				t.Run("query", func(t *testing.T) {
					_, err := ant.Raw[int](db, "SELECT 1 /* "+testdb.CutMarker+" */").All(ctx)
					check(t, err)
				})

				t.Run("exec", func(t *testing.T) {
					_, err := ant.Raw[int](
						db,
						"UPDATE nothing SET x = 1 /* "+testdb.CutMarker+" */",
					).Exec(ctx)
					check(t, err)
				})

				t.Run("in a transaction", func(t *testing.T) {
					runs := 0
					err := db.Tx(
						ctx,
						func(tx *DB) error {
							runs++

							_, err := ant.Raw[int](
								tx,
								"UPDATE nothing SET x = 1 /* "+testdb.CutMarker+" */",
							).Exec(ctx)

							return err
						},
						ant.Attempts(3),
					)
					check(t, err)
					require.Equal(t, 1, runs)
				})
			})
		}
	})
}
