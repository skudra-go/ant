package developer_tooling

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Plan is a model with an integer key.
type Plan struct {
	ID   int64
	Name string
}

// Seat has a composite key.
type Seat struct {
	Row   int
	Num   int
	Label string
}

func (Seat) Configure(b *ant.ModelBuilder[Seat]) {
	b.CompositeKey(ant.F(&Seats.Row), ant.F(&Seats.Num))
}

// Invite is keyed by a token that must never reach a log.
type Invite struct {
	Token string
	Email string
}

func (Invite) Configure(b *ant.ModelBuilder[Invite]) {
	b.Key(&Invites.Token)
	b.Column(&Invites.Token).Sensitive()
}

// PlanRow is a row a raw statement reads.
type PlanRow struct {
	Name string
}

var (
	Plans   = ant.Fields[Plan]()
	Seats   = ant.Fields[Seat]()
	Invites = ant.Fields[Invite]()
)

// NotFoundDB holds the models the not-found tests read.
type NotFoundDB struct {
	ant.Context
	Plans   ant.Table[Plan]
	Seats   ant.Table[Seat]
	Invites ant.Table[Invite]
}

// Every way of not finding a row says which model it looked in, and the key
// when it looked one up, while errors.Is(err, ErrNotFound) and KindOf keep
// working. "ant: not found" alone could not tell the lookups apart in a log
// (#432).
func TestConformanceNotFoundNamesModelAndKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[NotFoundDB](ctx, target.Dialect, target.DSN, ant.WithTracking(true))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		reload := &Plan{ID: 99999, Name: "gone"}

		_, find := db.Plans.Find(ctx, int64(99999))
		_, findIn := db.Plans.Where(ant.Eq(&Plans.Name, "x")).Find(ctx, int64(99999))
		_, first := db.Plans.Where(ant.Eq(&Plans.Name, "x")).First(ctx)
		_, single := db.Plans.Where(ant.Eq(&Plans.Name, "x")).Single(ctx)
		_, tableFirst := db.Plans.First(ctx)
		_, findKey := db.Seats.FindKey(ctx, 3, 7)
		_, findOneKey := db.Plans.FindKey(ctx, int64(99999))

		_, projected := ant.Project[PlanRow](
			db.Plans.Where(ant.Eq(&Plans.Name, "x")),
			ant.Into(&PlanRows.Name, &Plans.Name),
		).First(ctx)

		_, raw := ant.Raw[PlanRow](db, "SELECT name FROM plans WHERE id = 99999").First(ctx)

		cases := []struct {
			name string
			err  error
			want string
		}{
			{"Table.Find", find, "ant: not found: Plan 99999"},
			{"Query.Find", findIn, "ant: not found: Plan 99999"},
			{"First", first, "ant: not found: Plan"},
			{"Single", single, "ant: not found: Plan"},
			{"Table.First", tableFirst, "ant: not found: Plan"},
			{"FindKey", findKey, "ant: not found: Seat [3 7]"},
			{"FindKey of one column", findOneKey, "ant: not found: Plan 99999"},
			{"DeleteByID", db.Plans.DeleteByID(ctx, int64(99999)), "ant: not found: Plan 99999"},
			{"Reload", db.Plans.Reload(ctx, reload), "ant: not found: Plan 99999"},
			{"Project.First", projected, "ant: not found: Plan"},
			{"Raw.First", raw, "ant: not found: PlanRow"},
		}

		for _, c := range cases {
			require.ErrorIs(t, c.err, ant.ErrNotFound, c.name)
			require.EqualError(t, c.err, c.want, c.name)
			require.Equal(t, ant.KindNotFound, ant.KindOf(c.err), c.name)

			nf, ok := errors.AsType[*ant.NotFoundError](c.err)
			require.True(t, ok, c.name)
			require.NotEmpty(t, nf.Model, c.name)
		}

		// A sensitive key stays out of the text, but the error still names
		// the model and says a key was looked up.
		_, err = db.Invites.Find(ctx, "secret-token")
		require.ErrorIs(t, err, ant.ErrNotFound)
		require.EqualError(t, err, "ant: not found: Invite [redacted]")
		require.NotContains(t, err.Error(), "secret-token")
	})
}

// PlanRows are the field probes of PlanRow.
var PlanRows = ant.Fields[PlanRow]()
