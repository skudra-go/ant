package value_handling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Int8RoundTrip stores a signed one-byte Go int8 in a signed integer column.
// SQL Server maps int8 to SMALLINT (its TINYINT is unsigned, 0..255), and
// go-mssqldb otherwise encodes a bare int8 as that unsigned byte, wrapping a
// negative value (-5 is persisted as 251). The SQL Server dialect binds int8 as
// int64 to prevent it. The wide scan below reads the persisted column as int64
// to assert the exact stored value directly, independent of how scanning the
// wrapped narrow number back into an int8 field converts or rejects it.
type Int8RoundTrip struct {
	ID    int64
	Delta int8
}

type Int8RoundTripsDB struct {
	ant.Context
	Int8RoundTrips ant.Table[Int8RoundTrip]
}

var Int8RoundTripFields = ant.Fields[Int8RoundTrip]()

func TestSQLServerInt8SignedRoundTrip(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		db := fixture.Open[Int8RoundTripsDB](t, target)
		ctx := t.Context()
		require.NoError(t, db.EnsureCreated(ctx))

		table := meta.TableName("Int8RoundTrip")
		column := meta.ColumnName("Delta")

		for _, v := range []int8{-128, -5, 0, 127} {
			// ID is a database-generated identity key: leave it zero so SQL
			// Server assigns it (an explicit value needs IDENTITY_INSERT).
			row := &Int8RoundTrip{Delta: v}
			require.NoError(t, db.Int8RoundTrips.Insert(ctx, row))
			id := row.ID
			require.NotZero(t, id)

			// Round trip through the int8 field.
			got, err := db.Int8RoundTrips.Find(ctx, id)
			require.NoError(t, err)
			require.Equal(t, v, got.Delta, "int8 %d must round-trip through the field", v)

			// An Eq condition bound from the same int8 value must resolve the row.
			found, err := db.Int8RoundTrips.Where(ant.Eq(&Int8RoundTripFields.Delta, v)).First(ctx)
			require.NoError(t, err)
			require.Equal(t, id, found.ID)
			require.Equal(t, v, found.Delta)

			// The persisted SMALLINT must hold the signed number, not its unsigned
			// byte wrap. This is the assertion that fails without the int8->int64
			// bind coercion.
			var stored int64
			// The raw connection speaks SQL Server's native @p1 placeholder;
			// ant's ? -> @p1 rewrite happens only inside Bind.
			query := "SELECT " + column + " FROM " + table + " WHERE id = @p1"
			require.NoError(t, target.DB.QueryRowContext(ctx, query, id).Scan(&stored))
			require.Equal(t, int64(v), stored, "persisted value for int8 %d must be signed", v)
		}
	})
}
