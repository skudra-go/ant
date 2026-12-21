package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// Crate gets a required enum column once it has rows.
type CrateV1 struct {
	ID   int64
	Name string
}

func (CrateV1) Configure(b *ant.ModelBuilder[CrateV1]) { b.Table("crates") }

type CrateV2 struct {
	ID    int64
	Name  string
	State string
}

func (CrateV2) Configure(b *ant.ModelBuilder[CrateV2]) {
	b.Table("crates")
	b.Column(&CrateV2s.State).Enum("crate_state", "packed", "sent")
}

type (
	CrateV1DB struct {
		ant.Context
		Crates ant.Table[CrateV1]
	}

	CrateV2DB struct {
		ant.Context
		Crates ant.Table[CrateV2]
	}
)

var CrateV2s = ant.Fields[CrateV2]()

// Rows already in the table take the enum's first value. Where a check keeps the
// values, they were given an empty text, which the check refuses (#613).
func TestARequiredEnumColumnOnATableWithRows(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		must[CrateV1DB](p, "diff", "start")
		must[CrateV1DB](p, "up")

		db := open[CrateV1DB](p)
		require.NoError(t, db.Crates.Insert(t.Context(), &CrateV1{Name: "a"}))

		must[CrateV2DB](p, "diff", "state")
		must[CrateV2DB](p, "up")
		require.Contains(t, must[CrateV2DB](p, "drift"), "No drift")

		crate, err := open[CrateV2DB](p).Crates.First(t.Context())
		require.NoError(t, err)
		require.Equal(t, "packed", crate.State)
	})
}
