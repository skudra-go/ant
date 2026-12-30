package value_handling

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/secure"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Holder signs in with an email that the table does not show.
type Holder struct {
	ID    int64
	Name  string
	Email secure.Exact[string] `ant:"unique"`
	Phone *secure.Exact[string]
}

func (Holder) Configure(b *ant.ModelBuilder[Holder]) { b.Index(&Holders.Phone) }

type HoldersDB struct {
	ant.Context
	Holders ant.Table[Holder]
}

var Holders = ant.Fields[Holder]()

// A secure.Exact column is encrypted, and rows are still found by it: every way to write
// a row stores what Eq looks for.
func TestEncryptedLookup(t *testing.T) {
	fixture.Serial(t) // secure.SetKeys is process-wide

	old, now := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		require.NoError(t, secure.SetKeys("2025", map[string][]byte{"2025": old}))

		ctx := t.Context()
		db := fixture.Open[HoldersDB](t, target, ant.WithTracking(true))
		require.NoError(t, db.EnsureCreated(ctx))

		find := func(email string) string {
			t.Helper()

			h, err := db.Holders.NoTracking().
				Where(ant.In(&Holders.Email, secure.EachKey(email)...)).
				First(ctx)
			require.NoError(t, err, email)
			require.Equal(t, email, h.Email.V)

			return h.Name
		}

		// Insert, and a change that SaveChanges finds.
		ann := &Holder{
			Name:  "Ann",
			Email: secure.NewExact("ann@a.lv"),
			Phone: new(secure.NewExact("123")),
		}
		require.NoError(t, db.Holders.Insert(ctx, ann))
		require.Equal(t, "Ann", find("ann@a.lv"))

		ann.Email.V = "ann@b.lv"

		require.NoError(t, db.SaveChanges(ctx))
		require.Equal(t, "Ann", find("ann@b.lv"))

		_, err := db.Holders.InsertMany(ctx, []*Holder{
			{Name: "Bob", Email: secure.NewExact("bob@a.lv")},
			{Name: "Cid", Email: secure.NewExact("cid@a.lv")},
		})
		require.NoError(t, err)
		require.Equal(t, "Bob", find("bob@a.lv"))

		n, err := db.Holders.Where(ant.Eq(&Holders.Email, secure.NewExact("cid@a.lv"))).
			Update(ctx, ant.Set(&Holders.Email, secure.NewExact("cid@b.lv")))
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		require.Equal(t, "Cid", find("cid@b.lv"))

		// The unique index holds, and an upsert meets it.
		err = db.Holders.Insert(ctx, &Holder{Name: "Eve", Email: secure.NewExact("bob@a.lv")})
		require.True(t, ant.IsUniqueViolation(err), "%v", err)

		if dialect.Supports(target.Dialect, dialect.OnConflict) {
			bob := &Holder{Name: "Bobby", Email: secure.NewExact("bob@a.lv")}
			_, err = db.Holders.Upsert(ctx, bob, ant.OnConflict(&Holders.Email))
			require.NoError(t, err)
			require.Equal(t, "Bobby", find("bob@a.lv"))
		}

		// NULL is no value, and a pointer column is looked up as any other.
		n, err = db.Holders.Where(ant.IsNull(&Holders.Phone)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		n, err = db.Holders.Where(ant.Eq(&Holders.Phone, new(secure.NewExact("123")))).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		raw, err := ant.Raw[string](db, "SELECT email FROM holders").All(ctx)
		require.NoError(t, err)

		for _, text := range raw {
			require.NotContains(t, text, ".lv")
		}

		// After a rotation, EachKey finds the rows of both keys, and a write moves one on.
		require.NoError(t, secure.SetKeys("2026", map[string][]byte{"2025": old, "2026": now}))
		require.Equal(t, "Cid", find("cid@b.lv"))

		n, err = db.Holders.Where(ant.Eq(&Holders.Email, secure.NewExact("cid@b.lv"))).
			Update(ctx, ant.Set(&Holders.Name, "nobody"))
		require.NoError(t, err)
		require.Zero(t, n, "the row still has the old key")

		n, err = db.Holders.Where(ant.In(&Holders.Email, secure.EachKey("cid@b.lv")...)).
			Update(ctx, ant.Set(&Holders.Email, secure.NewExact("cid@b.lv")))
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		exists, err := db.Holders.
			Where(ant.Eq(&Holders.Email, secure.NewExact("cid@b.lv"))).
			Exists(ctx)
		require.NoError(t, err)
		require.True(t, exists)
	})
}
