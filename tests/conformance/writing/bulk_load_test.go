package writing

import (
	"database/sql/driver"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres/pgxext"
	"github.com/skudra-go/ant/internal/testdb"
)

// shouted stores itself in capitals, through a method only its pointer has.
type shouted string

func (s *shouted) Value() (driver.Value, error) { return strings.ToUpper(string(*s)), nil }

// Parcel has a field of each kind that a loader cannot bind as it is.
type Parcel struct {
	ID    int64
	Label shouted
	Extra *ant.JSON[map[string]int]
	Tags  ant.JSON[[]string]
	At    time.Time
	Local time.Time
	Maybe *time.Time
}

// ParcelDB holds it.
type ParcelDB struct {
	ant.Context
	Parcels ant.Table[Parcel]
}

// Parcels is Parcel's probe.
var Parcels = ant.Fields[Parcel]()

const parcelDDL = `CREATE TABLE parcels (id BIGSERIAL PRIMARY KEY, label TEXT NOT NULL, extra JSONB NULL,
	tags JSONB NOT NULL, at TIMESTAMPTZ NOT NULL, local TIMESTAMP NOT NULL, maybe TIMESTAMPTZ NULL)`

// Rows loaded with COPY are stored as Insert stores them, a nil pointer whose
// type converts itself among them.
func TestCopyStoresWhatInsertStores(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(ctx, parcelDDL)
		require.NoError(t, err)

		db, err := ant.Open[ParcelDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)

		t.Cleanup(func() { _ = db.Close() })

		at := time.Date(2026, 3, 1, 23, 30, 0, 0, time.FixedZone("east", 3*3600))

		rows := func() []*Parcel {
			return []*Parcel{
				{
					Label: "a",
					Tags:  ant.JSON[[]string]{V: []string{"x"}},
					At:    at,
					Local: at,
					Maybe: &at,
				},
				{
					Label: "b",
					Extra: &ant.JSON[map[string]int]{V: map[string]int{"n": 1}},
					At:    at,
					Local: at,
				},
			}
		}

		require.NoError(t, db.Parcels.InsertOnly(ctx, rows()...))

		copied, err := pgxext.Copy(ctx, db, rows())
		require.NoError(t, err)
		require.EqualValues(t, 2, copied)

		stored, err := ant.Raw[string](
			db,
			"SELECT concat_ws('|', label, extra::text, tags::text, at AT TIME ZONE 'UTC', local, maybe AT TIME ZONE 'UTC') FROM parcels ORDER BY id",
		).All(ctx)
		require.NoError(t, err)
		require.Len(t, stored, 4)
		require.Equal(t, stored[:2], stored[2:])
		require.Contains(t, stored[0], "A|")
	})
}

// Parcels that set the key on some rows only are refused: COPY takes one list
// of columns, so the others would load a zero key.
func TestPrepareBulkRefusesMixedRows(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[ParcelDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		_, err = ant.PrepareBulk(db, []*Parcel{{ID: 7}, {}})
		require.ErrorContains(t, err, "bulk load needs ID set on every row or none")

		_, err = ant.PrepareBulk(db, []*Parcel{{}, nil})
		require.ErrorIs(t, err, ant.ErrNilEntity)

		none, err := ant.PrepareBulk(db, []*Parcel{{}, {}})
		require.NoError(t, err)
		require.NotContains(t, none.Columns, "id")

		all, err := ant.PrepareBulk(db, []*Parcel{{ID: 7}, {ID: 8}})
		require.NoError(t, err)
		require.Equal(t, "id", all.Columns[0])
		require.EqualValues(t, 7, all.Rows[0][0])
	})
}
