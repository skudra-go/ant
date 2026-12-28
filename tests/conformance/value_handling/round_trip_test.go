package value_handling

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"math"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// ulid stores its 16 bytes and reads them, or its text, as oklog/ulid does.
type ulid [16]byte

func (u ulid) Value() (driver.Value, error) { return u[:], nil }

func (u *ulid) Scan(src any) error {
	b, ok := src.([]byte)
	if !ok || len(b) != len(u) {
		return errors.New("ulid: bad data size when unmarshaling")
	}

	copy(u[:], b)

	return nil
}

// Parts has a field of each type that took a value and lost it in a column ant
// made for it.
type Parts struct {
	ID    int64
	Token ulid
	From  net.IP
	Via   sql.Null[net.IP]
	Took  sql.Null[time.Duration]
	Owner uuid.NullUUID
	Price decimal.NullDecimal
	Limit uint
}

func (Parts) Configure(b *ant.ModelBuilder[Parts]) { b.Table("conf_parts") }

var PartsFields = ant.Fields[Parts]()

type partsDB struct {
	ant.Context
	Parts ant.Table[Parts]
}

func eachParts(t *testing.T, fn func(t *testing.T, target testdb.Target, db *partsDB)) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[partsDB](
			t.Context(),
			target.Dialect,
			target.DSN,
			ant.WithTracking(false),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(t.Context()))

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE conf_parts")
		})

		fn(t, target, db)
	})
}

// A value written to a column ant made reads back the same, and is found by a
// condition on it.
func TestConformanceValuesReadBackFromTheirColumns(t *testing.T) {
	eachParts(t, func(t *testing.T, _ testdb.Target, db *partsDB) {
		ctx := t.Context()

		full := &Parts{
			Token: ulid{0xb5, 0xd3, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 0xff},
			From:  net.IP{10, 0, 0, 1},
			Via:   sql.Null[net.IP]{V: net.IP{10, 0, 0, 2}, Valid: true},
			Took:  sql.Null[time.Duration]{V: time.Hour, Valid: true},
			Owner: uuid.NullUUID{UUID: uuid.New(), Valid: true},
			Price: decimal.NewNullDecimal(decimal.RequireFromString("12.5")),
			Limit: math.MaxInt64,
		}

		empty := &Parts{}

		require.NoError(t, db.Parts.Insert(ctx, full, empty))

		got, err := db.Parts.Find(ctx, full.ID)
		require.NoError(t, err)
		require.True(t, full.Price.Decimal.Equal(got.Price.Decimal))

		got.Price = full.Price
		require.Equal(t, full, got)

		got, err = db.Parts.Find(ctx, empty.ID)
		require.NoError(t, err)
		require.Equal(t, empty, got)

		for name, cond := range map[string]ant.Cond{
			"Token": ant.Eq(&PartsFields.Token, full.Token),
			"From":  ant.Between(&PartsFields.From, full.From, full.From),
			"Via":   ant.Between(&PartsFields.Via, full.Via, full.Via),
			"Took":  ant.Eq(&PartsFields.Took, full.Took),
			"Owner": ant.Eq(&PartsFields.Owner, full.Owner),
		} {
			n, err := db.Parts.Where(cond).Count(ctx)
			require.NoError(t, err, name)
			require.Equal(t, int64(1), n, name)
		}
	})
}

// A uint past an int64's range is stored whole or refused. SQLite and SQL Server
// stored -1, which then failed every read of the table.
func TestConformanceUintIsNeverStoredNegative(t *testing.T) {
	type limit uint

	eachParts(t, func(t *testing.T, target testdb.Target, db *partsDB) {
		ctx := t.Context()

		err := db.Parts.Insert(ctx, &Parts{Limit: math.MaxUint})

		if target.Name == "mysql" || target.Name == "mariadb" {
			require.NoError(t, err, "the column is unsigned")

			got, err := db.Parts.First(ctx)
			require.NoError(t, err)
			require.Equal(t, uint(math.MaxUint), got.Limit)

			return
		}

		require.Error(t, err)

		big := limit(math.MaxUint)

		for _, v := range []any{uint(math.MaxUint), big, &big} {
			_, err = ant.Raw[Parts](
				db,
				"UPDATE conf_parts SET "+target.Dialect.Quote("limit")+" = ?",
				v,
			).Exec(ctx)
			require.Error(t, err)
		}

		n, err := db.Parts.Where().Count(ctx)
		require.NoError(t, err)
		require.Zero(t, n)
	})
}

type labels []string

type grade string

type Tagged struct {
	ID     int64
	Plain  []string
	Named  labels
	Grades []grade
	Big    sql.Null[uint64]
}

func (Tagged) Configure(b *ant.ModelBuilder[Tagged]) { b.Table("conf_tagged") }

var TaggedFields = ant.Fields[Tagged]()

type taggedDB struct {
	ant.Context
	Tagged ant.Table[Tagged]
}

// A nil slice is NULL whatever its type is called, and an sql.Null[uint64] holds
// all of its range.
func TestConformanceNamedSlicesAndNullsOnPostgres(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[taggedDB](ctx, target.Dialect, target.DSN, ant.WithTracking(false))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		empty := &Tagged{}
		none := &Tagged{Plain: []string{}, Named: labels{}, Grades: []grade{}}

		full := &Tagged{
			Plain:  []string{"a"},
			Named:  labels{"b"},
			Grades: []grade{"c"},
			Big:    sql.Null[uint64]{V: math.MaxUint64, Valid: true},
		}
		require.NoError(t, db.Tagged.Insert(ctx, empty, none, full))

		for name, cond := range map[string]ant.Cond{
			"Plain":  ant.IsNull(&TaggedFields.Plain),
			"Named":  ant.IsNull(&TaggedFields.Named),
			"Grades": ant.IsNull(&TaggedFields.Grades),
		} {
			n, err := db.Tagged.Where(cond).Count(ctx)
			require.NoError(t, err, name)
			require.Equal(t, int64(1), n, name)
		}

		for _, want := range []*Tagged{empty, none, full} {
			got, err := db.Tagged.Find(ctx, want.ID)
			require.NoError(t, err)
			require.Equal(t, want, got)
		}

		// In raw SQL a nil list is an empty one, whatever its type is called.
		n, err := db.Tagged.Where(ant.SQLCond("'x' <> ALL(?)", []grade(nil))).Count(ctx)
		require.NoError(t, err)
		require.Equal(t, int64(3), n)

		// An update writes a nil slice as an insert does.
		_, err = db.Tagged.Where(ant.Eq(&TaggedFields.ID, full.ID)).
			Update(ctx, ant.Set(&TaggedFields.Grades, nil))
		require.NoError(t, err)

		got, err := db.Tagged.Find(ctx, full.ID)
		require.NoError(t, err)
		require.Nil(t, got.Grades)
	})
}

type NullLists struct {
	ID    int64
	Maybe sql.Null[[]string]
	Extra *sql.Null[map[string]any]
	Raw   sql.Null[[]byte]
}

type nullListsDB struct {
	ant.Context
	Lists ant.Table[NullLists]
}

// No driver writes or reads an sql.Null of a slice or a map, so Open says so.
func TestConformanceNullOfAListIsRefused(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		_, err := ant.Wrap[nullListsDB](target.Dialect, target.DB)
		require.ErrorIs(t, err, ant.ErrNoColumnType)
		require.ErrorContains(t, err, "NullLists.Maybe")
		require.ErrorContains(t, err, "NullLists.Extra")
		require.NotContains(t, err.Error(), "NullLists.Raw")
	})
}
