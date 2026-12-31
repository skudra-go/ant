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

type LegacyCustomer struct {
	ant.Base
}

type ManualTimestampCustomer struct {
	ant.Base
}

func (ManualTimestampCustomer) Configure(b *ant.ModelBuilder[ManualTimestampCustomer]) {
	b.Table("legacy_customers")
	b.NoTimestamps()
}

type NullableTimestampCustomer struct {
	ID        int64
	Name      string
	CreatedAt *time.Time
	UpdatedAt *time.Time
}

func (NullableTimestampCustomer) Configure(b *ant.ModelBuilder[NullableTimestampCustomer]) {
	b.Table("legacy_customers")
}

type RenamedTimestampCustomer struct {
	ID        int64
	CreatedAt time.Time `ant:"column=updated_at"`
}

func (RenamedTimestampCustomer) Configure(b *ant.ModelBuilder[RenamedTimestampCustomer]) {
	b.Table("legacy_customers")
}

type LegacyCustomerDB struct {
	ant.Context
	Customers ant.Table[LegacyCustomer]
	Manual    ant.Table[ManualTimestampCustomer]
	Nullable  ant.Table[NullableTimestampCustomer]
	Renamed   ant.Table[RenamedTimestampCustomer]
}

func nullableTimeType(target testdb.Target) string {
	switch target.Name {
	case "postgres":
		return "TIMESTAMPTZ"
	case "sqlserver":
		return "DATETIME2"
	default:
		return "DATETIME"
	}
}

// Reading NULL into a field that cannot hold it names the model, the field and
// the fix, and keeps database/sql's error wrapped (#405).
func TestConformanceNullInPlainFieldNamesTheField(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(
			ctx,
			"CREATE TABLE null_customers (id "+fixture.Serials[target.Name]+
				", name VARCHAR(20) NULL, joined "+nullableTimeType(target)+" NULL)",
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

func TestConformanceNullInAutomaticTimestampExplainsBackfill(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		timeType := nullableTimeType(target)

		_, err := target.DB.ExecContext(
			ctx,
			"CREATE TABLE legacy_customers (id "+fixture.Serials[target.Name]+
				", name VARCHAR(20) NOT NULL, created_at "+timeType+" NULL, updated_at "+timeType+" NULL)",
		)
		require.NoError(t, err)

		db, err := ant.Open[LegacyCustomerDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		customer := &NullableTimestampCustomer{Name: "Ada"}
		require.NoError(t, db.Nullable.Insert(ctx, customer))

		got, err := db.Nullable.Find(ctx, customer.ID)
		require.NoError(t, err)
		require.Nil(t, got.CreatedAt)
		require.Nil(t, got.UpdatedAt)

		got.Name = "Ada Lovelace"
		require.NoError(t, db.Nullable.Update(ctx, got))

		got, err = db.Nullable.Find(ctx, customer.ID)
		require.NoError(t, err)
		require.Equal(t, "Ada Lovelace", got.Name)
		require.Nil(t, got.CreatedAt)
		require.Nil(t, got.UpdatedAt)

		_, err = db.Customers.All(ctx)
		require.ErrorContains(t, err, "LegacyCustomer.Base.CreatedAt is NULL in the database")

		require.ErrorContains(
			t,
			err,
			"if legacy_customers.created_at contains NULLs, backfill them",
		)

		require.ErrorContains(t, err, "NOT NULL")
		require.NotContains(t, err.Error(), "make it *time.Time")

		_, err = db.Manual.All(ctx)
		require.ErrorContains(
			t,
			err,
			"ManualTimestampCustomer.Base.CreatedAt is NULL in the database",
		)

		require.ErrorContains(t, err, "make it *time.Time")

		_, err = db.Renamed.All(ctx)
		require.ErrorContains(t, err, "RenamedTimestampCustomer.CreatedAt is NULL in the database")

		require.ErrorContains(
			t,
			err,
			"if legacy_customers.updated_at contains NULLs, backfill them",
		)

		_, err = ant.Raw[LegacyCustomer](db, "SELECT NULL AS created_at").All(ctx)
		require.ErrorContains(t, err, "LegacyCustomer.Base.CreatedAt is NULL in the database")
		require.ErrorContains(t, err, "otherwise, check the query or use a nullable result field")

		_, err = ant.Raw[LegacyCustomer](
			db,
			"SELECT 'not-an-id' AS id, NULL AS created_at",
		).All(ctx)
		require.ErrorContains(t, err, "not-an-id")
		require.NotContains(t, err.Error(), "backfill")

		stamp := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		_, err = ant.Raw[int](db, "UPDATE legacy_customers SET created_at = ?", stamp).Exec(ctx)
		require.NoError(t, err)

		_, err = db.Customers.Find(ctx, customer.ID)
		require.ErrorContains(t, err, "LegacyCustomer.Base.UpdatedAt is NULL in the database")

		require.ErrorContains(
			t,
			err,
			"if legacy_customers.updated_at contains NULLs, backfill them",
		)

		require.ErrorContains(t, err, "NOT NULL")
		require.NotContains(t, err.Error(), "make it *time.Time")

		_, err = ant.Raw[int](db, "UPDATE legacy_customers SET updated_at = created_at").Exec(ctx)
		require.NoError(t, err)

		backfilled, err := db.Customers.Find(ctx, customer.ID)
		require.NoError(t, err)
		require.Equal(t, stamp, backfilled.CreatedAt)
		require.Equal(t, stamp, backfilled.UpdatedAt)
	})
}
