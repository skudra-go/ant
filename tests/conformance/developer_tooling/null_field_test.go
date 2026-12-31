package developer_tooling

import (
	"database/sql"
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
	UpdatedAt sql.Null[time.Time]
}

func (NullableTimestampCustomer) Configure(b *ant.ModelBuilder[NullableTimestampCustomer]) {
	b.Table("legacy_customers")
}

type DefaultTimestampCustomer struct {
	ID        int64
	Name      string
	CreatedAt *time.Time `ant:"default=CURRENT_TIMESTAMP"`
}

func (DefaultTimestampCustomer) Configure(b *ant.ModelBuilder[DefaultTimestampCustomer]) {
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
	Defaulted ant.Table[DefaultTimestampCustomer]
}

type TimestampView struct {
	CreatedAt time.Time
}

func (TimestampView) Configure(b *ant.ModelBuilder[TimestampView]) {
	b.View("timestamp_view")
	b.NoKey()
}

type ReadOnlyTimestamps struct {
	ID         int64
	CreatedAt  time.Time `ant:"readonly"`
	UpdatedAt  time.Time `ant:"computed"`
	ArchivedID int64
	Archived   *ArchivedTimestamp
}

type ArchivedTimestamp struct {
	ID        int64
	CreatedAt time.Time
}

func (ArchivedTimestamp) Configure(b *ant.ModelBuilder[ArchivedTimestamp]) {
	b.Schema("archive")
	b.Table("events")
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

// A result struct with a timestamp-shaped field does not imply a table (#863).
func TestConformanceNullTimestampInRawResult(t *testing.T) {
	type TimestampResult struct {
		CreatedAt time.Time
	}

	type EmptyDB struct {
		ant.Context
	}

	type TimestampDB struct {
		ant.Context
		Results ant.Table[TimestampResult]
	}

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[EmptyDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		const query = "SELECT NULL AS created_at"

		_, err = ant.Raw[TimestampResult](db, query).All(ctx)
		require.ErrorContains(t, err, "TimestampResult.CreatedAt is NULL")
		require.ErrorContains(t, err, "make it *time.Time or sql.Null[time.Time]")
		require.NotContains(t, err.Error(), "backfill")

		registered, err := ant.Open[TimestampDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { registered.Close() })

		_, err = ant.Raw[TimestampResult](ant.Session(registered), query).First(ctx)
		require.ErrorContains(
			t,
			err,
			"if timestamp_results.created_at contains NULLs, backfill them",
		)

		_, err = ant.Raw[TimestampResult](db, query).First(ctx)
		require.ErrorContains(t, err, "make it *time.Time or sql.Null[time.Time]")
		require.NotContains(t, err.Error(), "backfill")

		_, err = ant.FromRaw[TimestampResult](db, query).All(ctx)
		require.ErrorContains(t, err, "make it *time.Time")
		require.NotContains(t, err.Error(), "backfill")

		raw := ant.FromRaw[TimestampResult](registered, query)
		count := 0

		for _, err := range raw.Each(ctx) {
			require.ErrorContains(
				t,
				err,
				"if timestamp_results.created_at contains NULLs, backfill them",
			)

			count++
		}

		require.Equal(t, 1, count)
	})
}

func TestConformanceNullTimestampUsesModelConfiguration(t *testing.T) {
	type TimestampDB struct {
		ant.Context
		View     ant.Table[TimestampView]
		ReadOnly ant.Table[ReadOnlyTimestamps]
	}

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[TimestampDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		const created = "SELECT NULL AS created_at"

		t.Run("read-only model", func(t *testing.T) {
			_, err := ant.Raw[TimestampView](db, created).All(ctx)
			require.ErrorContains(t, err, "make it *time.Time")
			require.NotContains(t, err.Error(), "backfill")
		})

		t.Run("read-only field", func(t *testing.T) {
			_, err := ant.Raw[ReadOnlyTimestamps](db, created).All(ctx)
			require.ErrorContains(t, err, "make it *time.Time")
			require.NotContains(t, err.Error(), "backfill")
		})

		t.Run("computed field", func(t *testing.T) {
			_, err := ant.Raw[ReadOnlyTimestamps](db, "SELECT NULL AS updated_at").All(ctx)
			require.ErrorContains(t, err, "make it *time.Time")
			require.NotContains(t, err.Error(), "backfill")
		})

		t.Run("schema-qualified model reached through a relation", func(t *testing.T) {
			_, err := ant.Raw[ArchivedTimestamp](db, created).All(ctx)
			require.ErrorContains(
				t,
				err,
				"if archive.events.created_at contains NULLs, backfill them",
			)
		})
	})
}

// NULL timestamps on a stored model identify the column to backfill (#863).
func TestConformanceNullInAutomaticTimestampExplainsBackfill(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		timeType := nullableTimeType(target)

		_, err := target.DB.ExecContext(
			ctx,
			"CREATE TABLE legacy_customers (id "+fixture.Serials[target.Name]+
				", name VARCHAR(20) NOT NULL, created_at "+timeType+
				" NULL DEFAULT CURRENT_TIMESTAMP, updated_at "+timeType+" NULL)",
		)
		require.NoError(t, err)

		db, err := ant.Open[LegacyCustomerDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		customer := &NullableTimestampCustomer{Name: "Ada"}
		require.NoError(t, db.Nullable.Insert(ctx, customer))

		t.Run("nullable inserts and updates keep NULLs", func(t *testing.T) {
			got, err := db.Nullable.Find(ctx, customer.ID)
			require.NoError(t, err)
			require.Nil(t, got.CreatedAt)
			require.False(t, got.UpdatedAt.Valid)

			got.Name = "Ada Lovelace"
			require.NoError(t, db.Nullable.Update(ctx, got))

			got, err = db.Nullable.Find(ctx, customer.ID)
			require.NoError(t, err)
			require.Equal(t, "Ada Lovelace", got.Name)
			require.Nil(t, got.CreatedAt)
			require.False(t, got.UpdatedAt.Valid)
		})

		t.Run("a declared default supplies a nullable timestamp on insert", func(t *testing.T) {
			row := &DefaultTimestampCustomer{Name: "Grace"}
			require.NoError(t, db.Defaulted.Insert(ctx, row))

			got, err := db.Defaulted.Find(ctx, row.ID)
			require.NoError(t, err)
			require.NotNil(t, got.CreatedAt)
			require.False(t, got.CreatedAt.IsZero())
		})

		t.Run("NoTimestamps", func(t *testing.T) {
			_, err := db.Manual.Find(ctx, customer.ID)
			require.ErrorContains(
				t,
				err,
				"ManualTimestampCustomer.Base.CreatedAt is NULL in the database",
			)

			require.ErrorContains(t, err, "make it *time.Time")
		})

		t.Run("renamed column", func(t *testing.T) {
			_, err := db.Renamed.Find(ctx, customer.ID)
			require.ErrorContains(
				t,
				err,
				"RenamedTimestampCustomer.CreatedAt is NULL in the database",
			)

			require.ErrorContains(
				t,
				err,
				"if legacy_customers.updated_at contains NULLs, backfill them",
			)
		})

		t.Run("raw query on a registered model", func(t *testing.T) {
			_, err := ant.Raw[LegacyCustomer](db, "SELECT NULL AS created_at").All(ctx)
			require.ErrorContains(t, err, "LegacyCustomer.Base.CreatedAt is NULL in the database")

			require.ErrorContains(
				t,
				err,
				"otherwise, check the query or use a nullable result field",
			)
		})

		t.Run("earlier conversion failure", func(t *testing.T) {
			_, err := ant.Raw[LegacyCustomer](
				db,
				"SELECT 'not-an-id' AS id, NULL AS created_at",
			).All(ctx)
			require.ErrorContains(t, err, "not-an-id")
			require.NotContains(t, err.Error(), "backfill")
		})

		t.Run("backfill both timestamps", func(t *testing.T) {
			_, err := db.Customers.Find(ctx, customer.ID)
			require.ErrorContains(t, err, "LegacyCustomer.Base.CreatedAt is NULL in the database")

			require.ErrorContains(
				t,
				err,
				"if legacy_customers.created_at contains NULLs, backfill them",
			)

			require.ErrorContains(t, err, "NOT NULL")
			require.NotContains(t, err.Error(), "make it *time.Time")

			stamp := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
			_, err = ant.Raw[int](
				db,
				"UPDATE legacy_customers SET created_at = ? WHERE id = ?",
				stamp,
				customer.ID,
			).Exec(ctx)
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

			_, err = ant.Raw[int](
				db,
				"UPDATE legacy_customers SET updated_at = created_at WHERE id = ?",
				customer.ID,
			).Exec(ctx)
			require.NoError(t, err)

			backfilled, err := db.Customers.Find(ctx, customer.ID)
			require.NoError(t, err)
			require.Equal(t, stamp, backfilled.CreatedAt)
			require.Equal(t, stamp, backfilled.UpdatedAt)
		})
	})
}
