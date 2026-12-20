package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// Parcel's state is an enum that everything which can depend on a column does: a
// default, a check, a partial index, a generated column, and a foreign key from
// another table.

type StateV1 struct {
	ID     int64
	State  string
	Label  string
	IsOpen bool
}

func (StateV1) Configure(b *ant.ModelBuilder[StateV1]) {
	b.Table("states")

	b.Column(&StateV1s.State).
		Enum("state_kind", "open", "closed", "parked").
		Default("'closed'").
		Unique()

	b.Column(&StateV1s.IsOpen).Generated("state = 'open'")
	b.Check("states_label", "state <> 'parked' OR label <> ''")
	b.Index(&StateV1s.Label).Where("state = 'open'")
}

// StateRef points at a state by its enum.
type StateRef struct {
	ID    int64
	State string
}

func (StateRef) Configure(b *ant.ModelBuilder[StateRef]) {
	b.Column(&StateRefs.State).Enum("state_kind", "open", "closed", "parked")
	b.ForeignKey(ant.F(&StateRefs.State)).References(ant.F(&StateV1s.State))
}

type StateV1DB struct {
	ant.Context
	States ant.Table[StateV1]
	Refs   ant.Table[StateRef]
}

// StateV2 has no closed, which was the default, and sorts the rest another way. A
// new column and a new table use the enum too.
type StateV2 struct {
	ID     int64
	State  string
	Label  string
	IsOpen bool
	Before string
}

func (StateV2) Configure(b *ant.ModelBuilder[StateV2]) {
	b.Table("states")

	b.Column(&StateV2s.State).
		Enum("state_kind", "parked", "open", "lost").
		Default("'lost'").
		Unique()

	b.Column(&StateV2s.Before).Enum("state_kind", "parked", "open", "lost").Default("'lost'")
	b.Column(&StateV2s.IsOpen).Generated("state = 'open'")
	b.Check("states_label", "state <> 'parked' OR label <> ''")
	b.Index(&StateV2s.Label).Where("state = 'open'")
}

type StateRefV2 struct {
	ID    int64
	State string
}

func (StateRefV2) Configure(b *ant.ModelBuilder[StateRefV2]) {
	b.Table("state_refs")
	b.Column(&StateRefV2s.State).Enum("state_kind", "parked", "open", "lost")
	b.ForeignKey(ant.F(&StateRefV2s.State)).References(ant.F(&StateV2s.State))
}

type StateLog struct {
	ID    int64
	State string
}

func (StateLog) Configure(b *ant.ModelBuilder[StateLog]) {
	b.Column(&StateLogs.State).Enum("state_kind", "parked", "open", "lost")
}

type StateV2DB struct {
	ant.Context
	States ant.Table[StateV2]
	Refs   ant.Table[StateRefV2]
	Logs   ant.Table[StateLog]
}

var (
	StateV1s    = ant.Fields[StateV1]()
	StateV2s    = ant.Fields[StateV2]()
	StateRefs   = ant.Fields[StateRef]()
	StateRefV2s = ant.Fields[StateRefV2]()
	StateLogs   = ant.Fields[StateLog]()
)

// PostgreSQL can't remove a value of an enum or move one, so the migration makes
// the type again and moves its columns over. It held only a warning before, which
// up refused (#466).
func TestEnumIsRebuilt(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[StateV1DB](p, "diff", "start")
		must[StateV1DB](p, "up")
		p.sql("INSERT INTO states (state, label) VALUES ('open', 'a'), ('closed', 'b')")
		p.sql("INSERT INTO state_refs (state) VALUES ('open')")

		out := must[StateV2DB](p, "diff", "states")
		require.Contains(t, out, "rebuild enum state_kind without closed")

		t.Run("a row that holds the value stops it, and nothing is left", func(t *testing.T) {
			_, err := run[StateV2DB](p, "up")
			require.ErrorContains(t, err, `invalid input value for enum state_kind: "closed"`)
			require.ErrorContains(t, err, "was rolled back")

			require.Equal(
				t,
				3,
				scalar[int](
					p,
					"SELECT count(*) FROM pg_enum WHERE enumtypid = 'state_kind'::regtype",
				),
			)
		})

		p.sql("UPDATE states SET state = 'parked' WHERE state = 'closed'")
		must[StateV2DB](p, "up")
		require.Contains(t, must[StateV2DB](p, "drift"), "No drift")

		require.Equal(
			t,
			"parked,open",
			scalar[string](p, "SELECT string_agg(state::text, ',' ORDER BY state) FROM states"),
			"in the models' order",
		)

		require.Equal(
			t,
			0,
			scalar[int](p, "SELECT count(*) FROM pg_type WHERE typname LIKE 'ant_old%'"),
		)

		p.sql("INSERT INTO states (label) VALUES ('c')")

		require.Equal(
			t,
			"lost",
			scalar[string](p, "SELECT state::text FROM states WHERE label = 'c'"),
		)
	})
}
