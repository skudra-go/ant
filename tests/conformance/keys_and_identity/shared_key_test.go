package keys_and_identity

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Owner shares its key with a Badge, which knows its owner, and with a Locker, which
// only the owner knows of.
type Owner struct {
	ID     int64
	Name   string
	Badge  *Badge
	Locker *Locker
}

type Badge struct {
	OwnerID int64
	Code    string
	Owner   *Owner
}

type Locker struct {
	OwnerID int64
	Code    string
}

type OwnerDB struct {
	ant.Context
	Owners  ant.Table[Owner]
	Badges  ant.Table[Badge]
	Lockers ant.Table[Locker]
}

var (
	Owners  = ant.Fields[Owner]()
	Badges  = ant.Fields[Badge]()
	Lockers = ant.Fields[Locker]()
)

func (Owner) Configure(b *ant.ModelBuilder[Owner]) {
	b.HasOne(&Owners.Locker).ForeignKey(&Lockers.OwnerID)
}

func (Badge) Configure(b *ant.ModelBuilder[Badge]) { b.Key(&Badges.OwnerID) }

func (Locker) Configure(b *ant.ModelBuilder[Locker]) { b.Key(&Lockers.OwnerID) }

func openOwners(t *testing.T, target testdb.Target) *OwnerDB {
	t.Helper()

	db, err := ant.Open[OwnerDB](t.Context(), target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db
}

// Rows whose key is also the foreign key to their parent, saved several at once with
// parents that were new as well, were inserted without their key. The database made
// one, which was another parent's.
func TestConformanceSharedKeysOfNewParents(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if target.Name == "sqlserver" {
			t.Skip(
				"SQL Server takes no key of the application's in an identity column: NotGenerated is needed",
			)
		}

		ctx := t.Context()
		db := openOwners(t, target)

		// Owners who were here before, with neither a badge nor a locker.
		stored := make([]*Owner, 12)
		for i := range stored {
			stored[i] = &Owner{Name: "stored"}
		}

		_, err := db.Owners.InsertMany(ctx, stored)
		require.NoError(t, err)

		session := ant.Session(db)
		badges := map[string]string{}

		for _, name := range []string{"ann", "ben", "cat", "dan", "eve", "fay"} {
			require.NoError(t, ant.Add(ctx, session, &Owner{
				Name:   name,
				Badge:  &Badge{Code: name},
				Locker: &Locker{Code: name},
			}))

			badges[name] = name
		}

		// The badge leads to its new owner, or to a stored one.
		require.NoError(t, ant.Add(ctx, session, &Badge{Code: "gus", Owner: &Owner{Name: "gus"}}))
		require.NoError(t, ant.Add(ctx, session, &Badge{Code: "stored", Owner: stored[4]}))

		badges["gus"], badges["stored"] = "gus", "stored"

		require.NoError(t, session.SaveChanges(ctx))

		owners, err := db.Owners.IncludeOne(&Owners.Badge).IncludeOne(&Owners.Locker).All(ctx)
		require.NoError(t, err)
		require.Len(t, owners, len(stored)+7)

		found := map[string]string{}

		for _, o := range owners {
			if o.Badge != nil {
				found[o.Name] = o.Badge.Code
			}

			if o.Locker != nil {
				require.Equal(t, o.Name, o.Locker.Code)
			}
		}

		require.Equal(t, badges, found)

		lockers, err := db.Lockers.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 6, lockers)
	})
}
