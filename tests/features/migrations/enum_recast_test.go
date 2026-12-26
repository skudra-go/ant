package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// PhaseV1 keeps its phase as text, and a check and two partial indexes compare it
// with a string.
type PhaseV1 struct {
	ID    int64
	Phase string
	Note  string
}

func (PhaseV1) Configure(b *ant.ModelBuilder[PhaseV1]) {
	b.Table("phases")
	b.Column(&PhaseV1s.Phase).Default("'open'")
	b.Check("phases_note", "phase <> 'done' OR note <> ''")
	b.Index(&PhaseV1s.Note).Where("phase = 'open'")
	b.Index(&PhaseV1s.ID).Where("phase = 'done'").Concurrently()
}

// PhaseV2 has an enum in its place, and is the same otherwise.
type PhaseV2 struct {
	ID    int64
	Phase string
	Note  string
}

func (PhaseV2) Configure(b *ant.ModelBuilder[PhaseV2]) {
	b.Table("phases")
	b.Column(&PhaseV2s.Phase).Enum("phase_kind", "open", "done").Default("'open'")
	b.Check("phases_note", "phase <> 'done' OR note <> ''")
	b.Index(&PhaseV2s.Note).Where("phase = 'open'")
	b.Index(&PhaseV2s.ID).Where("phase = 'done'").Concurrently()
}

// PhaseV3 has another enum with the same values.
type PhaseV3 struct {
	ID    int64
	Phase string
	Note  string
}

func (PhaseV3) Configure(b *ant.ModelBuilder[PhaseV3]) {
	b.Table("phases")
	b.Column(&PhaseV3s.Phase).Enum("stage_kind", "open", "done").Default("'open'")
	b.Check("phases_note", "phase <> 'done' OR note <> ''")
	b.Index(&PhaseV3s.Note).Where("phase = 'open'")
	b.Index(&PhaseV3s.ID).Where("phase = 'done'").Concurrently()
}

type PhaseV1DB struct {
	ant.Context
	Phases ant.Table[PhaseV1]
}

type PhaseV2DB struct {
	ant.Context
	Phases ant.Table[PhaseV2]
}

type PhaseV3DB struct {
	ant.Context
	Phases ant.Table[PhaseV3]
}

var (
	PhaseV1s = ant.Fields[PhaseV1]()
	PhaseV2s = ant.Fields[PhaseV2]()
	PhaseV3s = ant.Fields[PhaseV3]()
)

// PostgreSQL has no operator between an enum and text, so a check or a partial
// index that compares the column goes before its type changes and comes back
// after, whichever way it changes.
func TestTextColumnBecomesAnEnumAndBack(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[PhaseV1DB](p, "diff", "start")
		must[PhaseV1DB](p, "up")
		p.sql("INSERT INTO phases (phase, note) VALUES ('open', 'a'), ('done', 'b')")

		moved := func(t *testing.T, columnType string) {
			require.Equal(t, columnType, scalar[string](
				p,
				"SELECT format_type(atttypid, NULL) FROM pg_attribute WHERE attrelid = 'phases'::regclass AND attname = 'phase'",
			))

			require.Equal(t, "open,done", scalar[string](p,
				"SELECT string_agg(phase::text, ',' ORDER BY id) FROM phases"))

			require.Equal(t, 2, scalar[int](
				p,
				"SELECT count(*) FROM pg_index WHERE indrelid = 'phases'::regclass AND indpred IS NOT NULL AND indisvalid",
			))

			_, err := p.target.DB.ExecContext(
				t.Context(),
				"INSERT INTO phases (phase, note) VALUES ('done', '')",
			)
			require.ErrorContains(t, err, "phases_note", "the check is back")
		}

		must[PhaseV2DB](p, "diff", "toenum")
		must[PhaseV2DB](p, "up")
		require.Contains(t, must[PhaseV2DB](p, "drift"), "No drift")
		moved(t, "phase_kind")

		must[PhaseV3DB](p, "diff", "toother")
		must[PhaseV3DB](p, "up")
		require.Contains(t, must[PhaseV3DB](p, "drift"), "No drift")
		moved(t, "stage_kind")

		must[PhaseV1DB](p, "diff", "totext")
		must[PhaseV1DB](p, "up")
		require.Contains(t, must[PhaseV1DB](p, "drift"), "No drift")
		moved(t, "text")
	})
}
