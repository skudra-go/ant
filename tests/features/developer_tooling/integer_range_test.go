package developer_tooling

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// rangeWidthSmallint is a Go int bound to a declared SMALLINT column. The DDL
// below creates the column the same way the model declares it (#473).
type rangeWidthSmallint struct {
	ID     int64
	Credit int
}

func (rangeWidthSmallint) Configure(b *ant.ModelBuilder[rangeWidthSmallint]) {
	b.Table("range_width_smallint")
	b.Column(&rangeWidthSmallintFields.Credit).Type("smallint")
}

var rangeWidthSmallintFields = ant.Fields[rangeWidthSmallint]()

type rangeWidthSmallintDB struct {
	ant.Context
	Credits ant.Table[rangeWidthSmallint]
}

const rangeWidthSmallintDDL = `CREATE TABLE IF NOT EXISTS range_width_smallint (
	id     bigserial PRIMARY KEY,
	credit smallint NOT NULL
)`

// rangeWidthInteger covers the int4 reach: an int into an INTEGER column (#473).
type rangeWidthInteger struct {
	ID     int64
	Credit int
}

func (rangeWidthInteger) Configure(b *ant.ModelBuilder[rangeWidthInteger]) {
	b.Table("range_width_integer")
	b.Column(&rangeWidthIntegerFields.Credit).Type("integer")
}

var rangeWidthIntegerFields = ant.Fields[rangeWidthInteger]()

type rangeWidthIntegerDB struct {
	ant.Context
	Credits ant.Table[rangeWidthInteger]
}

const rangeWidthIntegerDDL = `CREATE TABLE IF NOT EXISTS range_width_integer (
	id     bigserial PRIMARY KEY,
	credit integer NOT NULL
)`

// TestIntegerOverflowIsInvalid drives the real PostgreSQL encode path: before
// the fix a value too wide for a declared narrow integer column failed inside
// pgx with no SQLSTATE and KindOf answered KindInternal. The write boundary now
// returns the same ValidationError/KindInvalid the server's 22003 gives (#473).
func TestIntegerOverflowIsInvalid(t *testing.T) {
	fixture.RunWith(t, rangeWidthSmallintDDL, func(t *testing.T, db *rangeWidthSmallintDB) {
		ctx := t.Context()

		// The reproduction: 100000 into smallint.
		err := db.Credits.Insert(ctx, &rangeWidthSmallint{Credit: 100000})
		require.Equal(t, ant.KindInvalid, ant.KindOf(err))

		var validation *ant.ValidationError
		require.True(t, errors.As(err, &validation), "want ValidationError, got %T: %v", err, err)
		require.Equal(t, "rangeWidthSmallint", validation.Model)
		require.Equal(t, "Credit", validation.Field)
		require.ErrorContains(t, validation.Err, "smallint")

		// The rejected row never reached the database.
		n, err := db.Credits.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, n)

		// Both signed boundaries are accepted and stored.
		most := &rangeWidthSmallint{Credit: 32767}
		require.NoError(t, db.Credits.Insert(ctx, most))
		require.NoError(t, db.Credits.Insert(ctx, &rangeWidthSmallint{Credit: -32768}))

		// Update with Set is the other path the issue names.
		_, setErr := db.Credits.Where(ant.Eq(&rangeWidthSmallintFields.ID, most.ID)).
			Update(ctx, ant.Set(&rangeWidthSmallintFields.Credit, 100000))
		require.Equal(t, ant.KindInvalid, ant.KindOf(setErr))

		require.True(
			t,
			errors.As(setErr, &validation),
			"want ValidationError from Set, got %T: %v",
			setErr,
			setErr,
		)

		require.Equal(t, "Credit", validation.Field)

		// An in-range Set succeeds and changes the row.
		changed, err := db.Credits.Where(ant.Eq(&rangeWidthSmallintFields.ID, most.ID)).
			Update(ctx, ant.Set(&rangeWidthSmallintFields.Credit, 32766))
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		// The failed Set did not alter the stored value.
		rows, err := db.Credits.Where(ant.Eq(&rangeWidthSmallintFields.ID, most.ID)).All(ctx)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, 32766, rows[0].Credit)
	})
}

// TestIntegerOverflowIntegerColumn checks the int4 width on the encode path.
func TestIntegerOverflowIntegerColumn(t *testing.T) {
	fixture.RunWith(t, rangeWidthIntegerDDL, func(t *testing.T, db *rangeWidthIntegerDB) {
		ctx := t.Context()

		err := db.Credits.Insert(ctx, &rangeWidthInteger{Credit: 1 << 31})
		require.Equal(t, ant.KindInvalid, ant.KindOf(err))

		var validation *ant.ValidationError
		require.True(t, errors.As(err, &validation))
		require.ErrorContains(t, validation.Err, "integer")

		// Max int32 fits.
		require.NoError(t, db.Credits.Insert(ctx, &rangeWidthInteger{Credit: 1<<31 - 1}))
	})
}

// rangeWidthBare is the literal issue shape: a Go int with no declared column
// type, written to a SMALLINT table created outside ant. Ant has no width
// metadata for it, so the postgres dialect translates pgx's client-side encode
// failure to 22003 and KindOf still answers KindInvalid (#473).
type rangeWidthBare struct {
	ID     int64
	Credit int
}

func (rangeWidthBare) Configure(b *ant.ModelBuilder[rangeWidthBare]) {
	b.Table("range_width_bare")
}

type rangeWidthBareDB struct {
	ant.Context
	Credits ant.Table[rangeWidthBare]
}

const rangeWidthBareDDL = `CREATE TABLE IF NOT EXISTS range_width_bare (
	id     bigint PRIMARY KEY,
	credit smallint NOT NULL
)`

func TestIntegerOverflowUndeclaredColumnMapsToInvalid(t *testing.T) {
	fixture.Postgres(
		t,
		"pgx's own encode error for a table made outside ant",
		func(t *testing.T, target fixture.Target) {
			db := fixture.OpenWith[rangeWidthBareDB](t, target, rangeWidthBareDDL)
			ctx := t.Context()

			err := db.Credits.Insert(ctx, &rangeWidthBare{ID: 1, Credit: 100000})
			require.Equal(t, ant.KindInvalid, ant.KindOf(err))
			require.Equal(t, "22003", ant.SQLState(err))

			// The driver error stays intact (Decision 45): this is a translation,
			// not a wrap into a ValidationError.
			var validation *ant.ValidationError
			require.False(t, errors.As(err, &validation))

			// A value inside the column's width still writes.
			require.NoError(t, db.Credits.Insert(ctx, &rangeWidthBare{ID: 2, Credit: 32767}))
		},
	)
}
