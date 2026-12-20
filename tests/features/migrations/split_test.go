package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/schema"
)

// PostgreSQL builds an index online only outside a transaction. A diff that has
// more than the index writes two files, so that the rest keeps its transaction
// (#382).

type TripV1 struct {
	ID     int64
	Code   string
	Status string
}

func (TripV1) Configure(b *ant.ModelBuilder[TripV1]) { b.Table("trips") }

type TripV1DB struct {
	ant.Context
	Trips ant.Table[TripV1]
}

// TripV2 gains a column, turns Code into a number, and gets an online index.
type TripV2 struct {
	ID     int64
	Code   int64
	Status string
	Seats  int
}

func (TripV2) Configure(b *ant.ModelBuilder[TripV2]) {
	b.Table("trips")
	b.Index(&TripV2s.Status).Concurrently()
}

type TripV2DB struct {
	ant.Context
	Trips ant.Table[TripV2]
}

var TripV2s = ant.Fields[TripV2]()

func TestOnlineIndexGetsAFileOfItsOwn(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[TripV1DB](p, "diff", "start")
		must[TripV1DB](p, "up")
		p.sql("INSERT INTO trips (code, status) VALUES ('not a number', 'open')")

		t.Run("a dry run shows both files and writes none", func(t *testing.T) {
			out := must[TripV2DB](p, "diff", "number", "--dry-run")
			require.Contains(t, out, "-- File 1 of 2: 0002_number.up.sql")
			require.Contains(t, out, "-- File 2 of 2: 0003_number_indexes.up.sql")
			require.False(t, p.exists("versions/0002_number.up.sql"))
		})

		out := must[TripV2DB](p, "diff", "number")
		require.Contains(t, out, "0002_number.up.sql")
		require.Contains(t, out, "0003_number_indexes.up.sql")

		rest, index := p.read(
			"versions/0002_number.up.sql",
		), p.read(
			"versions/0003_number_indexes.up.sql",
		)
		require.NotContains(t, rest, schema.NoTransaction)
		require.NotContains(t, rest, "INDEX")
		require.Contains(t, index, schema.NoTransaction)
		require.Contains(t, index, `CREATE INDEX CONCURRENTLY "trips_status_idx"`)
		require.NotContains(t, index, "ALTER TABLE")
		require.Contains(t, must[TripV2DB](p, "check"), "OK")

		t.Run("a failure leaves nothing of the first file", func(t *testing.T) {
			_, err := run[TripV2DB](p, "up")
			require.ErrorContains(t, err, "0002_number failed and was rolled back")
			require.Equal(t, []string{"id", "code", "status"}, p.columns("trips"))
		})

		t.Run("once the rows are fixed, up goes on with no repair", func(t *testing.T) {
			p.sql("UPDATE trips SET code = '12'")
			must[TripV2DB](p, "up")
			require.Contains(t, must[TripV2DB](p, "drift"), "No drift")
		})
	})
}

func TestSplitFilesNamedByTime(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[TripV1DB](p, "diff", "start")

		t.Run("each gets a time of its own", func(t *testing.T) {
			p.config.Name = migrate.Timestamped
			out := must[TripV2DB](p, "diff", "number", "--dry-run")
			require.Contains(t, out, "-- File 2 of 2: ")
		})

		t.Run("names with one version between them stay one file", func(t *testing.T) {
			p.config.Name = func(n migrate.Next) string {
				return n.Time.Format("20060102") + "_" + n.Name + ".up.sql"
			}

			out := must[TripV2DB](p, "diff", "number", "--dry-run")
			require.NotContains(t, out, "-- File 2")
			require.Contains(t, out, schema.NoTransaction)
			require.Contains(t, out, "CONCURRENTLY")
			require.Contains(t, out, "ALTER TABLE")
		})
	})
}

type SeatV1 struct {
	ID    int64
	Class string
}

func (SeatV1) Configure(b *ant.ModelBuilder[SeatV1]) {
	b.Table("seats")
	b.Column(&SeatV1s.Class).Enum("seat_class", "economy")
}

type SeatV1DB struct {
	ant.Context
	Seats ant.Table[SeatV1]
}

var SeatV1s = ant.Fields[SeatV1]()

// SeatV2 adds a value to the enum and uses it as the default, which PostgreSQL
// allows only once the value is committed.
type SeatV2 struct {
	ID    int64
	Class string
	Row   int
}

func (SeatV2) Configure(b *ant.ModelBuilder[SeatV2]) {
	b.Table("seats")
	b.Column(&SeatV2s.Class).Enum("seat_class", "economy", "business").Default("'business'")
}

type SeatV2DB struct {
	ant.Context
	Seats ant.Table[SeatV2]
}

var SeatV2s = ant.Fields[SeatV2]()

func TestNewEnumValueIsCommittedBeforeItsUse(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[SeatV1DB](p, "diff", "start")
		must[SeatV1DB](p, "up")

		must[SeatV2DB](p, "diff", "business")

		values, rest := p.read(
			"versions/0002_business_values.up.sql",
		), p.read(
			"versions/0003_business.up.sql",
		)
		require.Contains(t, values, "ADD VALUE")
		require.NotContains(t, values+rest, schema.NoTransaction, "both run in a transaction")

		must[SeatV2DB](p, "up")
		p.sql("INSERT INTO seats (row) VALUES (4)")
		require.Equal(t, "business", scalar[string](p, "SELECT class::text FROM seats"))
	})
}
