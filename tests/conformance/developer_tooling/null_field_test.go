package developer_tooling

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// NullCustomer maps nullable columns of an existing table to plain fields.
type NullCustomer struct {
	ID     int64
	Name   string
	Joined time.Time
}

type NullCustomerDB struct {
	ant.Context
	Customers ant.Table[NullCustomer]
}

// Reading NULL into a field that cannot hold it names the model, the field and
// the fix, and keeps database/sql's error wrapped (#405).
func TestConformanceNullInPlainFieldNamesTheField(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		timeType := map[string]string{
			"postgres":  "TIMESTAMPTZ",
			"sqlserver": "DATETIME2",
		}[target.Name]

		if timeType == "" {
			timeType = "DATETIME"
		}

		_, err := target.DB.ExecContext(
			ctx,
			"CREATE TABLE null_customers (id "+fixture.Serials[target.Name]+
				", name VARCHAR(20) NULL, joined "+timeType+" NULL)",
		)
		require.NoError(t, err)

		db, err := ant.Open[NullCustomerDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		_, err = target.DB.ExecContext(
			ctx,
			"INSERT INTO null_customers (name, joined) VALUES (NULL, NULL)",
		)
		require.NoError(t, err)

		_, err = db.Customers.All(ctx)
		require.ErrorContains(t, err, "NullCustomer.Name is NULL in the database")
		require.ErrorContains(t, err, "make it *string")
		require.ErrorContains(t, err, "converting NULL to string")

		_, err = target.DB.ExecContext(ctx, "UPDATE null_customers SET name = 'a'")
		require.NoError(t, err)

		_, err = db.Customers.All(ctx)
		require.ErrorContains(t, err, "NullCustomer.Joined is NULL in the database")
		require.ErrorContains(t, err, "make it *time.Time")
	})
}
