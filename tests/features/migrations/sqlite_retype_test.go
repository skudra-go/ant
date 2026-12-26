package migrations

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

type (
	// Meter1 is a table as it began, with text and a float.
	Meter1 struct {
		ID    int64
		Num   string
		Price float64
		Taken string
		Valid string
		Ratio string
	}

	// Meter2 has the types its columns should have had.
	Meter2 struct {
		ID    int64
		Num   int64
		Price int64
		Taken time.Time
		Valid bool
		Ratio *float64
	}

	MeterDB1 struct {
		ant.Context
		Meters ant.Table[Meter1]
	}

	MeterDB2 struct {
		ant.Context
		Meters ant.Table[Meter2]
	}
)

func (Meter1) Configure(b *ant.ModelBuilder[Meter1]) { b.Table("meters") }
func (Meter2) Configure(b *ant.ModelBuilder[Meter2]) { b.Table("meters") }

// SQLite keeps a value that does not convert to a column's new type as it was,
// and every read of its row fails from then on. The file stops at one, before the
// old table is dropped, and says which column it is of (#719).
func TestSQLiteRetypeRefusesWhatCannotBeRead(t *testing.T) {
	const good = "INSERT INTO meters (num, price, taken, valid, ratio) VALUES ('12', 3.0, '2026-12-25 01:02:03', '1', '0.5')"

	eachSQLite(t, func(t *testing.T, p *project) {
		must[MeterDB1](p, "diff", "start")
		must[MeterDB1](p, "up")
		p.sql(good)
		must[MeterDB2](p, "diff", "retype")

		for column, value := range map[string]string{
			"num":   "'abc'",
			"price": "2.7",
			"taken": "'yesterday'",
			"valid": "'maybe'",
			"ratio": "'half'",
		} {
			p.sql(good)
			p.sql("UPDATE meters SET " + column + " = " + value + " WHERE id = 2")

			out, err := run[MeterDB2](p, "up")
			require.Error(t, err, out)

			require.ErrorContains(
				t,
				err,
				"meters."+column+" holds a value that is not one of its new type",
			)

			require.Equal(t, 2, scalar[int](p, "SELECT count(*) FROM meters"), "nothing is lost")

			p.sql("DELETE FROM meters WHERE id = 2")
			p.sql("UPDATE sqlite_sequence SET seq = 1 WHERE name = 'meters'")
		}

		// Converted as the INSERT that copies the rows says, the file runs.
		p.sql(good)
		p.sql("UPDATE meters SET price = 2.7 WHERE id = 2")

		const file = "versions/0002_retype.up.sql"

		text := p.read(file)
		copied := strings.Replace(
			text,
			`SELECT "id", "num", "price"`,
			`SELECT "id", "num", round("price")`,
			1,
		)
		require.NotEqual(t, text, copied)
		p.write(file, copied)
		must[MeterDB2](p, "up")

		db := open[MeterDB2](p)

		rows, err := db.Meters.OrderBy(&meters2.ID).All(t.Context())
		require.NoError(t, err)
		require.Len(t, rows, 2)

		for i, price := range []int64{3, 3} {
			require.EqualValues(t, 12, rows[i].Num)
			require.Equal(t, price, rows[i].Price)
			require.True(t, rows[i].Valid)
			require.InDelta(t, 0.5, *rows[i].Ratio, 0)
			require.Equal(t, time.Date(2026, 12, 25, 1, 2, 3, 0, time.UTC), rows[i].Taken)
		}
	})
}

var meters2 = ant.Fields[Meter2]()
