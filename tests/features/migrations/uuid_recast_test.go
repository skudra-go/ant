package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// ShipmentV1 keeps its reference as text, and a check and two partial indexes
// compare it with a string.
type ShipmentV1 struct {
	ID   int64
	Ref  string
	Note string
}

func (ShipmentV1) Configure(b *ant.ModelBuilder[ShipmentV1]) {
	b.Table("shipments")
	b.Column(&ShipmentV1s.Ref).Default("'11111111-1111-1111-1111-111111111111'")
	b.Check("shipments_ref_set", "ref <> '00000000-0000-0000-0000-000000000000'")
	b.Index(&ShipmentV1s.Note).Where("ref = '11111111-1111-1111-1111-111111111111'")
	b.Index(&ShipmentV1s.ID).Where("ref <> '11111111-1111-1111-1111-111111111111'").Concurrently()
}

// ShipmentV2 has a uuid in its place, and is the same otherwise.
type ShipmentV2 struct {
	ID   int64
	Ref  string
	Note string
}

func (ShipmentV2) Configure(b *ant.ModelBuilder[ShipmentV2]) {
	b.Table("shipments")
	b.Column(&ShipmentV2s.Ref).Type("uuid").Default("'11111111-1111-1111-1111-111111111111'")
	b.Check("shipments_ref_set", "ref <> '00000000-0000-0000-0000-000000000000'")
	b.Index(&ShipmentV2s.Note).Where("ref = '11111111-1111-1111-1111-111111111111'")
	b.Index(&ShipmentV2s.ID).Where("ref <> '11111111-1111-1111-1111-111111111111'").Concurrently()
}

type ShipmentV1DB struct {
	ant.Context
	Shipments ant.Table[ShipmentV1]
}

type ShipmentV2DB struct {
	ant.Context
	Shipments ant.Table[ShipmentV2]
}

var (
	ShipmentV1s = ant.Fields[ShipmentV1]()
	ShipmentV2s = ant.Fields[ShipmentV2]()
)

// PostgreSQL has no operator between a uuid and text either, so what compares
// the column goes before its type changes and comes back after, as for an enum
// (#781).
func TestTextColumnBecomesAUUIDAndBack(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[ShipmentV1DB](p, "diff", "start")
		must[ShipmentV1DB](p, "up")
		p.sql("INSERT INTO shipments (note) VALUES ('a')")

		p.sql(
			"INSERT INTO shipments (ref, note) VALUES ('22222222-2222-2222-2222-222222222222', 'b')",
		)

		moved := func(t *testing.T, columnType string) {
			require.Equal(t, columnType, scalar[string](
				p,
				"SELECT format_type(atttypid, NULL) FROM pg_attribute WHERE attrelid = 'shipments'::regclass AND attname = 'ref'",
			))

			require.Equal(
				t,
				"11111111-1111-1111-1111-111111111111,22222222-2222-2222-2222-222222222222",
				scalar[string](p, "SELECT string_agg(ref::text, ',' ORDER BY id) FROM shipments"),
			)

			require.Equal(t, 2, scalar[int](
				p,
				"SELECT count(*) FROM pg_index WHERE indrelid = 'shipments'::regclass AND indpred IS NOT NULL AND indisvalid",
			))

			require.Equal(
				t,
				"11111111-1111-1111-1111-111111111111",
				scalar[string](
					p,
					"WITH added AS (INSERT INTO shipments (note) VALUES ('c') RETURNING ref) SELECT ref::text FROM added",
				),
				"the default is kept",
			)

			p.sql("DELETE FROM shipments WHERE note = 'c'")

			_, err := p.target.DB.ExecContext(
				t.Context(),
				"INSERT INTO shipments (ref, note) VALUES ('00000000-0000-0000-0000-000000000000', '')",
			)
			require.ErrorContains(t, err, "shipments_ref_set", "the check is back")
		}

		must[ShipmentV2DB](p, "diff", "touuid")
		must[ShipmentV2DB](p, "up")
		require.Contains(t, must[ShipmentV2DB](p, "drift"), "No drift")
		moved(t, "uuid")

		must[ShipmentV1DB](p, "diff", "totext")
		must[ShipmentV1DB](p, "up")
		require.Contains(t, must[ShipmentV1DB](p, "drift"), "No drift")
		moved(t, "text")
	})
}
