package developer_tooling

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Ticket is keyed by a code that must never reach a log. Its guests are linked
// through Admission.
type Ticket struct {
	Code   string
	Seat   string
	Guests []Guest
}

func (Ticket) Configure(b *ant.ModelBuilder[Ticket]) {
	b.Key(&Tickets.Code)
	b.Column(&Tickets.Code).Sensitive()
	b.ManyToMany(&Tickets.Guests).Through("admissions").PivotColumns("ticket_code", "guest_id")
}

type Guest struct {
	ID   int64
	Name string
}

// Admission is the join table of Ticket.Guests. Its own column isn't marked.
type Admission struct {
	ID         int64
	TicketCode string
	GuestID    int64
	Revoked    bool
}

func (Admission) Configure(b *ant.ModelBuilder[Admission]) {
	b.Filter("revoked", func(context.Context) ant.Cond {
		return ant.Eq(&Admissions.Revoked, false)
	})
}

// Show has badges, whose generated number must never reach a log.
type Show struct {
	ID     int64
	Name   string
	Badges []Badge
}

type Badge struct {
	ID     int64
	ShowID int64
	Label  string
}

func (Badge) Configure(b *ant.ModelBuilder[Badge]) { b.Column(&Badges.ID).Sensitive() }

var (
	Badges     = ant.Fields[Badge]()
	Tickets    = ant.Fields[Ticket]()
	Admissions = ant.Fields[Admission]()
)

// TicketDB holds the models of the tests about sensitive values in errors.
type TicketDB struct {
	ant.Context
	Shows      ant.Table[Show]
	Badges     ant.Table[Badge]
	Tickets    ant.Table[Ticket]
	Guests     ant.Table[Guest]
	Admissions ant.Table[Admission]
}

// An error that names a row prints [redacted] for the value of a Sensitive
// column, since errors end up in the logs the column is kept out of (#740).
func TestConformanceErrorsHideSensitiveColumns(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[TicketDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		t.Run("a child that was not loaded", func(t *testing.T) {
			show := &Show{Name: "opera", Badges: []Badge{{Label: "crew"}}}
			require.NoError(t, db.Shows.Insert(ctx, show))

			session := ant.Session(db)
			loaded, err := session.Shows.Find(ctx, show.ID)
			require.NoError(t, err)

			loaded.Badges = []Badge{{ID: show.Badges[0].ID, Label: "press"}}
			err = session.SaveChanges(ctx)
			require.ErrorIs(t, err, ant.ErrNotTracked)
			require.ErrorContains(t, err, "Badge [redacted] was put into a relation")
		})

		t.Run("a link its join model hides", func(t *testing.T) {
			ticket := &Ticket{Code: "secret-link", Seat: "1A"}
			require.NoError(t, db.Tickets.Insert(ctx, ticket))

			guest := &Guest{Name: "Ann"}
			require.NoError(t, db.Guests.Insert(ctx, guest))

			require.NoError(t, db.Admissions.Insert(
				ctx,
				&Admission{TicketCode: "secret-link", GuestID: guest.ID, Revoked: true},
			))

			err := ant.Link(ctx, db, ticket, &Tickets.Guests, guest)
			require.ErrorIs(t, err, ant.ErrConcurrency)
			require.ErrorContains(t, err, "links [redacted] to [redacted]")
			require.NotContains(t, err.Error(), "secret")
		})
	})
}
