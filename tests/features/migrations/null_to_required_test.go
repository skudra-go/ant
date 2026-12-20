package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// A column that may hold NULL becomes required, with a default: the rows that
// hold NULL take the default. The migration failed on them before (#462).

type ParcelV1 struct {
	ID     int64
	Note   *string
	Weight *int64
	Code   *string
}

func (ParcelV1) Configure(b *ant.ModelBuilder[ParcelV1]) { b.Table("parcels") }

type ParcelV1DB struct {
	ant.Context
	Parcels ant.Table[ParcelV1]
}

// ParcelV2 requires a note, and a weight that becomes text as well.
type ParcelV2 struct {
	ID     int64
	Note   string
	Weight string
	Code   *string
}

func (ParcelV2) Configure(b *ant.ModelBuilder[ParcelV2]) {
	b.Table("parcels")
	b.Column(&ParcelV2s.Note).Default("'none'")
	b.Column(&ParcelV2s.Weight).Length(20).Default("'unknown'")
}

type ParcelV2DB struct {
	ant.Context
	Parcels ant.Table[ParcelV2]
}

var ParcelV2s = ant.Fields[ParcelV2]()

func TestRequiredColumnTakesItsDefaultForNull(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		must[ParcelV1DB](p, "diff", "start")
		must[ParcelV1DB](p, "up")
		p.sql("INSERT INTO parcels (note, weight) VALUES ('fragile', 7), (NULL, NULL)")

		out := must[ParcelV2DB](p, "diff", "required")
		require.Contains(t, out, "fill NULL with 'none'")
		require.NotContains(t, out, "fails if any row holds NULL")

		must[ParcelV2DB](p, "up")

		rows, err := open[ParcelV2DB](p).Parcels.OrderBy(&ParcelV2s.ID).All(t.Context())
		require.NoError(t, err)
		require.Len(t, rows, 2)
		require.Equal(t, "fragile", rows[0].Note)
		require.Equal(t, "7", rows[0].Weight)
		require.Equal(t, "none", rows[1].Note)
		require.Equal(t, "unknown", rows[1].Weight)

		require.Contains(t, must[ParcelV2DB](p, "drift"), "No drift")
	})
}

// ParcelV3 requires a code with no default, so nothing says what to fill it with.
type ParcelV3 struct {
	ID     int64
	Note   *string
	Weight *int64
	Code   string
}

func (ParcelV3) Configure(b *ant.ModelBuilder[ParcelV3]) { b.Table("parcels") }

type ParcelV3DB struct {
	ant.Context
	Parcels ant.Table[ParcelV3]
}

// ParcelV4 requires a code that no two rows share.
type ParcelV4 struct {
	ID     int64
	Note   *string
	Weight *int64
	Code   string
}

func (ParcelV4) Configure(b *ant.ModelBuilder[ParcelV4]) {
	b.Table("parcels")
	b.Column(&ParcelV4s.Code).Length(20).Default("'none'").Unique("parcels_code_key")
}

type ParcelV4DB struct {
	ant.Context
	Parcels ant.Table[ParcelV4]
}

var ParcelV4s = ant.Fields[ParcelV4]()

func TestRequiredColumnWithNothingToFillItWith(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		must[ParcelV1DB](p, "diff", "start")

		const warning = "parcels.code becomes NOT NULL, which fails if any row holds NULL"

		t.Run("with no default, the warning stays", func(t *testing.T) {
			require.Contains(t, must[ParcelV3DB](p, "diff", "code", "--dry-run"), warning)
		})

		t.Run("one default for every row would break a unique column", func(t *testing.T) {
			require.Contains(t, must[ParcelV4DB](p, "diff", "code", "--dry-run"), warning)
		})
	})
}
