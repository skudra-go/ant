package relations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Employee reaches the reports of its reports through its own model. Reach comes
// before the key it goes over.
type Employee struct {
	Number int64  `ant:"column=staff_no"`
	BossID *int64 `ant:"column=reports_to"`
	Name   string
	Team   []Employee
	Reach  []Employee
}

var Employees = ant.Fields[Employee]()

func (Employee) Configure(b *ant.ModelBuilder[Employee]) {
	b.HasManyThrough(&Employees.Reach, &Employees.BossID, &Employees.BossID)
	b.HasMany(&Employees.Team).ForeignKey(&Employees.BossID)
	b.Table("through_employees")
	b.Key(&Employees.Number).NotGenerated()
}

type EmployeeDB struct {
	ant.Context
	Employees ant.Table[Employee]
}

// Guild and Guest have a relation each that goes through the other.
type Guild struct {
	ID      int64
	GuestID int64
	Visits  []Visit
}

type Guest struct {
	ID      int64
	GuildID int64
	Visits  []Visit
}

type Visit struct {
	ID      int64
	GuildID int64
	GuestID int64
}

var (
	Guilds = ant.Fields[Guild]()
	Guests = ant.Fields[Guest]()
	Visits = ant.Fields[Visit]()
)

func (Guild) Configure(b *ant.ModelBuilder[Guild]) {
	b.Table("through_guilds")
	b.Key(&Guilds.ID).NotGenerated()
	b.HasManyThrough(&Guilds.Visits, &Guests.GuildID, &Visits.GuestID)
}

func (Guest) Configure(b *ant.ModelBuilder[Guest]) {
	b.Table("through_guests")
	b.Key(&Guests.ID).NotGenerated()
	b.HasManyThrough(&Guests.Visits, &Guilds.GuestID, &Visits.GuildID)
}

func (Visit) Configure(b *ant.ModelBuilder[Visit]) {
	b.Table("through_visits")
	b.Key(&Visits.ID).NotGenerated()
}

type GuildDB struct {
	ant.Context
	Guilds ant.Table[Guild]
	Guests ant.Table[Guest]
	Visits ant.Table[Visit]
}

// A HasManyThrough may go through the model that declares it, whose Configure is
// still running then: Open waited for itself (#812).
func TestThroughItsOwnModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)
		ctx := t.Context()
		db, err := ant.Wrap[EmployeeDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		_, err = db.Employees.InsertMany(ctx, []*Employee{
			{Number: 1, Name: "Ada"},
			{Number: 2, BossID: new(int64(1)), Name: "Bo"},
			{Number: 3, BossID: new(int64(1)), Name: "Cy"},
			{Number: 4, BossID: new(int64(2)), Name: "Di"},
			{Number: 5, BossID: new(int64(3)), Name: "Ed"},
			{Number: 6, BossID: new(int64(4)), Name: "Flo"},
		})
		require.NoError(t, err)

		names := func(rows []Employee) []string {
			out := []string{}

			for _, r := range rows {
				out = append(out, r.Name)
			}

			return out
		}

		all, err := db.Employees.Query().
			Include(&Employees.Reach).
			Include(&Employees.Team).
			OrderBy(&Employees.Number).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, all, 6)
		require.ElementsMatch(t, []string{"Di", "Ed"}, names(all[0].Reach))
		require.ElementsMatch(t, []string{"Bo", "Cy"}, names(all[0].Team))
		require.ElementsMatch(t, []string{"Flo"}, names(all[1].Reach))
		require.Empty(t, all[2].Reach)

		n, err := db.Employees.Where(ant.Has(&Employees.Reach)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		related, err := ant.Related(db, all[0], &Employees.Reach).All(ctx)
		require.NoError(t, err)
		require.Len(t, related, 2)
	})
}

func TestThroughEachOther(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)
		ctx := t.Context()
		db, err := ant.Wrap[GuildDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		require.NoError(t, db.Guilds.Insert(ctx, &Guild{ID: 1, GuestID: 8}))

		require.NoError(
			t,
			db.Guests.Insert(ctx, &Guest{ID: 7, GuildID: 1}, &Guest{ID: 8, GuildID: 2}),
		)

		require.NoError(
			t,
			db.Visits.Insert(ctx, &Visit{ID: 1, GuestID: 7}, &Visit{ID: 2, GuildID: 1}),
		)

		guild, err := db.Guilds.Query().Include(&Guilds.Visits).First(ctx)
		require.NoError(t, err)
		require.Equal(t, []Visit{{ID: 1, GuestID: 7}}, guild.Visits)

		guest, err := db.Guests.Query().
			Include(&Guests.Visits).
			Where(ant.Eq(&Guests.ID, 8)).
			First(ctx)
		require.NoError(t, err)
		require.Equal(t, []Visit{{ID: 2, GuildID: 1}}, guest.Visits)
	})
}

// Ledgerless has no key, so nothing can go through it.
type Ledgerless struct {
	OwnerID int64
}

type LedgerOwner struct {
	ID     int64
	Visits []Visit
}

var (
	Ledgerlesses = ant.Fields[Ledgerless]()
	LedgerOwners = ant.Fields[LedgerOwner]()
)

func (LedgerOwner) Configure(b *ant.ModelBuilder[LedgerOwner]) {
	b.HasManyThrough(&LedgerOwners.Visits, &Ledgerlesses.OwnerID, &Visits.GuestID)
}

type LedgerlessDB struct {
	ant.Context
	Owners ant.Table[LedgerOwner]
}

func TestThroughAModelWithoutAKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)

		_, err := ant.Wrap[LedgerlessDB](target.Dialect, target.DB)
		require.ErrorIs(t, err, ant.ErrNoForeignKey)
		require.ErrorContains(t, err, "Ledgerless has no single-column primary key")
	})
}
