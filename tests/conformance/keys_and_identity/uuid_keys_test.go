package keys_and_identity

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// GuidCustomer has a UUID key in SQL Server's uniqueidentifier column.
type GuidCustomer struct {
	ID    uuid.UUID
	Email string
	Ref   *uuid.UUID
}

func (GuidCustomer) Configure(b *ant.ModelBuilder[GuidCustomer]) {
	b.Table("guid_customers")
	ant.GenerateKey(b, &GuidCustomers.ID, uuid.New)
}

var GuidCustomers = ant.Fields[GuidCustomer]()

// GuidTicket's key is made by the database, NEWID(), and read back.
type GuidTicket struct {
	ID    uuid.UUID `ant:"default=NEWID()"`
	Title string
}

func (GuidTicket) Configure(b *ant.ModelBuilder[GuidTicket]) { b.Table("guid_tickets") }

type GuidDB struct {
	ant.Context
	Customers ant.Table[GuidCustomer]
	Tickets   ant.Table[GuidTicket]
}

var GuidTickets = ant.Fields[GuidTicket]()

// A uuid.UUID read from a uniqueidentifier is the UUID that was written: SQL
// Server's driver gives its bytes in another order, and every key read came
// back as another UUID, so a tracked save failed with a false conflict (#373).
func TestConformanceUUIDInUniqueidentifier(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		for _, stmt := range []string{
			"CREATE TABLE guid_customers (id UNIQUEIDENTIFIER PRIMARY KEY, email NVARCHAR(100) NOT NULL, ref UNIQUEIDENTIFIER NULL)",
			"CREATE TABLE guid_tickets (id UNIQUEIDENTIFIER NOT NULL DEFAULT NEWID() PRIMARY KEY, title NVARCHAR(100) NOT NULL)",
		} {
			_, err := target.DB.ExecContext(ctx, stmt)
			require.NoError(t, err)
		}

		db, err := ant.Open[GuidDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		ref := uuid.New()
		c := &GuidCustomer{Email: "ana@example.com", Ref: &ref}
		require.NoError(t, db.Customers.Insert(ctx, c))

		got, err := db.Customers.Where(ant.Eq(&GuidCustomers.Email, "ana@example.com")).First(ctx)
		require.NoError(t, err)
		require.Equal(t, c.ID, got.ID)
		require.Equal(t, ref, *got.Ref)

		n, err := db.Customers.Where(ant.Eq(&GuidCustomers.ID, got.ID)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		s := ant.Session(db)
		cust, err := s.Customers.Find(ctx, c.ID)
		require.NoError(t, err)

		cust.Email = "ana.new@example.com"

		require.NoError(t, s.SaveChanges(ctx))

		ticket := &GuidTicket{Title: "first"}
		require.NoError(t, db.Tickets.Insert(ctx, ticket))
		require.NotEqual(t, uuid.Nil, ticket.ID)

		stored, err := db.Tickets.Find(ctx, ticket.ID)
		require.NoError(t, err, "the key read back is the stored one")
		require.Equal(t, ticket.ID, stored.ID)
	})
}
