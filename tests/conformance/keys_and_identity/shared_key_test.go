package keys_and_identity

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/schema"
)

// Owner shares its key with a Badge, which knows its owner, and with a Locker, which
// only the owner knows of. A Note is about an owner by its key too, but that relation
// has no constraint, so the key is the note's own.
type Owner struct {
	ID     int64
	Name   string
	Badge  *Badge
	Locker *Locker
	Note   *Note
}

type Badge struct {
	OwnerID int64
	Code    string `ant:"unique"`
	Owner   *Owner
}

type Locker struct {
	OwnerID int64
	Code    string
}

type Note struct {
	ID   int64
	Text string
}

type OwnerDB struct {
	ant.Context
	Owners  ant.Table[Owner]
	Badges  ant.Table[Badge]
	Lockers ant.Table[Locker]
	Notes   ant.Table[Note]
}

var (
	Owners  = ant.Fields[Owner]()
	Badges  = ant.Fields[Badge]()
	Lockers = ant.Fields[Locker]()
	Notes   = ant.Fields[Note]()
)

func (Owner) Configure(b *ant.ModelBuilder[Owner]) {
	b.HasOne(&Owners.Badge).ForeignKey(&Badges.OwnerID).OnDelete(ant.Cascade)
	b.HasOne(&Owners.Locker).ForeignKey(&Lockers.OwnerID).OnDelete(ant.Cascade)
	b.HasOne(&Owners.Note).ForeignKey(&Notes.ID).NoForeignKey()
}

func (Badge) Configure(b *ant.ModelBuilder[Badge]) {
	b.Key(&Badges.OwnerID)
	b.Column(&Badges.Code).Length(40)
}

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

// Such a row saved without a parent was given the next number of the sequence too, so it
// was another parent's (#827).
func TestConformanceZeroSharedKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openOwners(t, target)

		owners := []*Owner{{Name: "ann"}, {Name: "ben"}, {Name: "cat"}, {Name: "dan"}}
		_, err := db.Owners.InsertMany(ctx, owners)
		require.NoError(t, err)

		for name, write := range map[string]func() error{
			"Insert": func() error { return db.Badges.Insert(ctx, &Badge{Code: "a"}) },
			"Insert of two": func() error {
				return db.Badges.Insert(ctx, &Badge{Code: "a"}, &Badge{Code: "b"})
			},
			"InsertMany": func() error {
				_, err := db.Badges.InsertMany(ctx, []*Badge{{Code: "a"}, {Code: "b"}})

				return err
			},
			"Upsert": func() error {
				_, err := db.Badges.Upsert(ctx, &Badge{Code: "a"}, ant.OnConflict(&Badges.Code))

				return err
			},
			"FirstOrCreate": func() error {
				_, _, err := db.Badges.FirstOrCreate(ctx, &Badge{Code: "a"}, ant.Eq(&Badges.Code, "a"))

				return err
			},
			"SaveChanges": func() error {
				session := ant.Session(db)
				if err := ant.Add(ctx, session, &Badge{Code: "a"}); err != nil {
					return err
				}

				return session.SaveChanges(ctx)
			},
			"a child only the parent knows of": func() error {
				return db.Lockers.Insert(ctx, &Locker{Code: "a"})
			},
		} {
			t.Run(name, func(t *testing.T) {
				require.ErrorIs(t, write(), ant.ErrZeroKey)

				badges, err := db.Badges.Count(ctx)
				require.NoError(t, err)

				lockers, err := db.Lockers.Count(ctx)
				require.NoError(t, err)

				require.Zero(t, badges+lockers)
			})
		}

		t.Run("with the parent's key", func(t *testing.T) {
			require.NoError(t, db.Badges.Insert(ctx, &Badge{OwnerID: owners[3].ID, Code: "d"}))

			badge, err := db.Badges.Find(ctx, owners[3].ID)
			require.NoError(t, err)
			require.Equal(t, "d", badge.Code)
		})

		t.Run("a relation without a constraint leaves the key generated", func(t *testing.T) {
			note := &Note{Text: "free"}
			require.NoError(t, db.Notes.Insert(ctx, note))
			require.NotZero(t, note.ID)
		})
	})
}

func noDrift(t *testing.T, target testdb.Target) {
	t.Helper()

	var out bytes.Buffer

	require.NoError(
		t,
		migrate.Run[OwnerDB](t.Context(), target.Dialect, []string{"drift"}, migrate.Config{
			Dir:    t.TempDir(),
			DSN:    target.DSN,
			Out:    &out,
			Ignore: []string{"posts", "users"}, // created by testdb.ResetSchema
		}),
		out.String(),
	)
}

// A shared key is no identity column. One made before that was so stays as it is.
func TestConformanceSharedKeyColumn(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		want, err := ant.SchemaOf[OwnerDB](target.Dialect)
		require.NoError(t, err)
		require.True(t, want.Table(schema.Ref{Name: "owners"}).Column("id").Identity)
		require.True(t, want.Table(schema.Ref{Name: "notes"}).Column("id").Identity)
		require.False(t, want.Table(schema.Ref{Name: "badges"}).Column("owner_id").Identity)
		require.False(t, want.Table(schema.Ref{Name: "lockers"}).Column("owner_id").Identity)

		// The tables as they were made before, whose keys are identity columns.
		want.Table(schema.Ref{Name: "badges"}).Column("owner_id").Identity = true
		want.Table(schema.Ref{Name: "lockers"}).Column("owner_id").Identity = true

		// SQL Server refused this one, so the constraint is without the cascade there.
		if target.Name == "sqlserver" {
			t.Skip("an identity column can't be a cascading foreign key")
		}

		d, err := schema.Of(target.Dialect)
		require.NoError(t, err)

		plan, err := schema.Diff(nil, want)
		require.NoError(t, err)

		statements, err := schema.Statements(d, plan)
		require.NoError(t, err)

		for _, statement := range statements {
			_, err := target.DB.ExecContext(ctx, statement)
			require.NoError(t, err)
		}

		noDrift(t, target)
	})
}

// The models as they are now have the tables they make.
func TestConformanceSharedKeyHasNoDrift(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		openOwners(t, target)
		noDrift(t, target)
	})
}
