package keys_and_identity

import (
	"database/sql"
	"testing"

	"github.com/google/uuid"
	mssql "github.com/microsoft/go-mssqldb"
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

// GuidShelf and GuidGenre are joined through guid_shelf_genres, whose keys are
// uniqueidentifiers too.
type GuidShelf struct {
	ID     uuid.UUID
	Genres []GuidGenre
}

func (GuidShelf) Configure(b *ant.ModelBuilder[GuidShelf]) {
	b.Table("guid_shelves")
	ant.GenerateKey(b, &GuidShelves.ID, uuid.New)

	b.ManyToMany(&GuidShelves.Genres).
		Through("guid_shelf_genres").
		PivotColumns("shelf_id", "genre_id")
}

var GuidShelves = ant.Fields[GuidShelf]()

type GuidGenre struct {
	ID uuid.UUID
}

func (GuidGenre) Configure(b *ant.ModelBuilder[GuidGenre]) {
	b.Table("guid_genres")
	ant.GenerateKey(b, &GuidGenres.ID, uuid.New)
}

var GuidGenres = ant.Fields[GuidGenre]()

// GuidShapes holds one value in each shape a Go field can give a UUID.
type GuidShapes struct {
	ID      int64
	Plain   uuid.UUID
	Pointer *uuid.UUID
	Null    sql.Null[uuid.UUID]
	Own     uuid.NullUUID
	Driver  mssql.UniqueIdentifier
	None    sql.Null[uuid.UUID]
}

func (GuidShapes) Configure(b *ant.ModelBuilder[GuidShapes]) { b.Table("guid_shapes") }

var GuidShape = ant.Fields[GuidShapes]()

type GuidShelfDB struct {
	ant.Context
	Shelves ant.Table[GuidShelf]
	Genres  ant.Table[GuidGenre]
	Shapes  ant.Table[GuidShapes]
}

// Every way of reading a row gives the UUID that was written, in every shape,
// and the driver's own type, which puts the bytes in order itself, is not turned
// round a second time (#373).
func TestConformanceUUIDShapesInUniqueidentifier(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		for _, stmt := range []string{
			"CREATE TABLE guid_shelves (id UNIQUEIDENTIFIER PRIMARY KEY)",
			"CREATE TABLE guid_genres (id UNIQUEIDENTIFIER PRIMARY KEY)",
			"CREATE TABLE guid_shelf_genres (shelf_id UNIQUEIDENTIFIER NOT NULL, genre_id UNIQUEIDENTIFIER NOT NULL)",
			`CREATE TABLE guid_shapes (
				id BIGINT IDENTITY PRIMARY KEY,
				plain UNIQUEIDENTIFIER NOT NULL,
				pointer UNIQUEIDENTIFIER NULL,
				[null] UNIQUEIDENTIFIER NULL,
				own UNIQUEIDENTIFIER NULL,
				driver UNIQUEIDENTIFIER NOT NULL,
				none UNIQUEIDENTIFIER NULL
			)`,
		} {
			_, err := target.DB.ExecContext(ctx, stmt)
			require.NoError(t, err)
		}

		db, err := ant.Open[GuidShelfDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		id := uuid.New()
		want := GuidShapes{
			Plain:   id,
			Pointer: &id,
			Null:    sql.Null[uuid.UUID]{V: id, Valid: true},
			Own:     uuid.NullUUID{UUID: id, Valid: true},
			Driver:  mssql.UniqueIdentifier(id),
		}
		require.NoError(t, db.Shapes.Insert(ctx, &want))

		// Two rows, so a destination used again for the next row is swapped once.
		second := want
		second.ID = 0
		require.NoError(t, db.Shapes.Insert(ctx, &second))

		rows, err := db.Shapes.OrderBy(&GuidShape.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []*GuidShapes{&want, &second}, rows)

		scalars, err := ant.Raw[uuid.UUID](db, "SELECT plain FROM guid_shapes").All(ctx)
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{id, id}, scalars)

		plucked, err := ant.Pluck(ctx, db.Shapes.Query(), &GuidShape.Plain)
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{id, id}, plucked)

		shelf := &GuidShelf{Genres: []GuidGenre{{}, {}}}
		require.NoError(t, db.Shelves.Insert(ctx, shelf))

		found, err := db.Shelves.Include(&GuidShelves.Genres).Find(ctx, shelf.ID)
		require.NoError(t, err)
		require.ElementsMatch(t, shelf.Genres, found.Genres)
	})
}
