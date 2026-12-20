package fixture

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Ticket has a column of each shape the typed helpers once refused: a nullable
// time, text and integer, a uuid, a decimal, an sql.Null and a soft delete
// (#171, #174).
type Ticket struct {
	ID        int64
	DueAt     *time.Time
	Nick      *string
	Votes     *int
	Ref       uuid.UUID
	Amount    decimal.Decimal
	Score     sql.Null[float64]
	DeletedAt ant.DeletedAt
	Notes     []TicketNote
	LastNote  *TicketNote

	NoteTotal  decimal.Decimal               `ant:"computed"`
	NoteMost   sql.Null[decimal.Decimal]     `ant:"computed"`
	NoteAvg    sql.Null[float64]             `ant:"computed"`
	NoteLast   sql.Null[*time.Time]          `ant:"computed"`
	NoteFirst  sql.Null[sql.Null[time.Time]] `ant:"computed"`
	NoteLegacy sql.Null[sql.NullTime]        `ant:"computed"`
}

func (Ticket) Configure(b *ant.ModelBuilder[Ticket]) {
	b.Table("tickets")
	b.HasMany(&Tickets.Notes).ForeignKey(&TicketNotes.TicketID)
	b.HasOne(&Tickets.LastNote).ForeignKey(&TicketNotes.TicketID).Latest(&TicketNotes.At)
}

// TicketNote belongs to a ticket, at a time that may be unknown.
type TicketNote struct {
	ID       int64
	TicketID int64
	At       *time.Time
	AtValue  time.Time `ant:"default"`
	Seen     sql.Null[time.Time]
	Legacy   sql.NullTime
	Cost     decimal.Decimal
}

func (TicketNote) Configure(b *ant.ModelBuilder[TicketNote]) { b.Table("ticket_notes") }

// TicketDB holds tickets and their notes.
type TicketDB struct {
	ant.Context
	Tickets     ant.Table[Ticket]
	TicketNotes ant.Table[TicketNote]
}

var (
	Tickets     = ant.Fields[Ticket]()
	TicketNotes = ant.Fields[TicketNote]()
)

// OpenTickets makes the tickets and ticket_notes tables and opens TicketDB on
// them.
func OpenTickets(t *testing.T, target testdb.Target) *TicketDB {
	t.Helper()
	ctx := t.Context()

	for _, ddl := range []string{
		fmt.Sprintf(`CREATE TABLE tickets (
			id BIGINT PRIMARY KEY,
			due_at %[1]s NULL,
			nick VARCHAR(40) NULL,
			votes INT NULL,
			ref %[2]s NOT NULL,
			amount NUMERIC(12,2) NOT NULL,
			score %[3]s NULL,
			deleted_at %[1]s NULL)`,
			Timestamps[target.Name],
			Uuids[target.Name],
			Doubles[target.Name],
		),
		fmt.Sprintf(`CREATE TABLE ticket_notes (
			id BIGINT PRIMARY KEY,
			ticket_id BIGINT NOT NULL,
			at %[1]s NULL,
			at_value %[1]s NOT NULL DEFAULT %[2]s,
			seen %[1]s NULL,
			legacy %[1]s NULL,
			cost NUMERIC(12,2) NOT NULL)`,
			Timestamps[target.Name],
			TimestampDefaults[target.Name],
		),
	} {
		_, err := target.DB.ExecContext(ctx, ddl)
		require.NoError(t, err)
	}

	t.Cleanup(func() {
		_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE ticket_notes")
		_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE tickets")
	})

	db, err := ant.Open[TicketDB](ctx, target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	return db
}

// TicketID returns the key of t, for RowIDs.
func TicketID(t *Ticket) int64 { return t.ID }
