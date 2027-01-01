package lifecycle

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// hookLog is the context key of the names of the hooks that ran.
type hookLog struct{}

func logHook(ctx context.Context, name string) error {
	if log, ok := ctx.Value(hookLog{}).(*[]string); ok {
		*log = append(*log, name)
	}

	return nil
}

type leaseholderKey struct{}

var (
	errNoLeaseholder = errors.New("no leaseholder")
	errNoClerk       = errors.New("no clerk")
)

// Leased and Clerked are two mixins with the same hooks, which Go promotes to no model
// that embeds both.
type Leased struct{ HolderID int64 }

func (l *Leased) Validate(ctx context.Context) error {
	if l.HolderID < 0 {
		return errNoLeaseholder
	}

	return logHook(ctx, "leased.Validate")
}

func (l *Leased) BeforeInsert(ctx context.Context) error {
	holder, ok := ctx.Value(leaseholderKey{}).(int64)
	if !ok {
		return errNoLeaseholder
	}

	l.HolderID = holder

	return logHook(ctx, "leased.BeforeInsert")
}

func (*Leased) AfterInsert(ctx context.Context) error { return logHook(ctx, "leased.AfterInsert") }
func (*Leased) BeforeUpdate(ctx context.Context) error {
	return logHook(ctx, "leased.BeforeUpdate")
}
func (*Leased) AfterUpdate(ctx context.Context) error { return logHook(ctx, "leased.AfterUpdate") }
func (*Leased) BeforeDelete(ctx context.Context) error {
	return logHook(ctx, "leased.BeforeDelete")
}
func (*Leased) AfterDelete(ctx context.Context) error { return logHook(ctx, "leased.AfterDelete") }
func (*Leased) AfterLoad(ctx context.Context) error   { return logHook(ctx, "leased.AfterLoad") }
func (*Leased) AfterInclude(ctx context.Context) error {
	return logHook(ctx, "leased.AfterInclude")
}

type Clerked struct{ Clerk string }

func (c *Clerked) Validate(ctx context.Context) error {
	if c.Clerk == "-" {
		return errNoClerk
	}

	return logHook(ctx, "clerked.Validate")
}

func (c *Clerked) BeforeInsert(ctx context.Context) error {
	c.Clerk = "ann"

	return logHook(ctx, "clerked.BeforeInsert")
}

func (*Clerked) AfterInsert(ctx context.Context) error {
	return logHook(ctx, "clerked.AfterInsert")
}
func (*Clerked) BeforeUpdate(ctx context.Context) error {
	return logHook(ctx, "clerked.BeforeUpdate")
}
func (*Clerked) AfterUpdate(ctx context.Context) error {
	return logHook(ctx, "clerked.AfterUpdate")
}
func (*Clerked) BeforeDelete(ctx context.Context) error {
	return logHook(ctx, "clerked.BeforeDelete")
}
func (*Clerked) AfterDelete(ctx context.Context) error {
	return logHook(ctx, "clerked.AfterDelete")
}
func (*Clerked) AfterLoad(ctx context.Context) error { return logHook(ctx, "clerked.AfterLoad") }
func (*Clerked) AfterInclude(ctx context.Context) error {
	return logHook(ctx, "clerked.AfterInclude")
}

// Deed embeds both, after a field of its own, so that neither is at its start.
type Deed struct {
	ID    int64
	Title string
	Leased
	Clerked
}

var Deeds = ant.Fields[Deed]()

func (Deed) Configure(b *ant.ModelBuilder[Deed]) {
	b.Column(&Deeds.Title).Length(40)
	b.Index(&Deeds.Title).Unique()
}

// leaseBase embeds both itself, so a model that embeds it gets no hook from it.
type leaseBase struct {
	ID int64
	Leased
	Clerked
}

// Charter gets the hooks from two levels down.
type Charter struct {
	Title string
	leaseBase
}

// Permit has a hook of its own, which hides both as in Go, and calls one of them.
type Permit struct {
	ID    int64
	Title string
	Leased
	Clerked
}

func (p *Permit) BeforeInsert(ctx context.Context) error { return p.Clerked.BeforeInsert(ctx) }

// EmbeddedHooksDB holds the models.
type EmbeddedHooksDB struct {
	ant.Context
	Deeds    ant.Table[Deed]
	Charters ant.Table[Charter]
	Permits  ant.Table[Permit]
}

// Go promotes no method that two embedded structs have, so neither hook of two mixins
// ran, and a row was stored without its tenant (#843). Now both run, in order.
func TestConformanceHooksOfTwoEmbeddedStructs(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[EmbeddedHooksDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(t.Context()))

		var log []string

		ctx := context.WithValue(t.Context(), hookLog{}, &log)
		ctx = context.WithValue(ctx, leaseholderKey{}, int64(7))

		ran := func(t *testing.T, hooks ...string) {
			t.Helper()

			var want []string

			for _, hook := range hooks {
				want = append(want, "leased."+hook, "clerked."+hook)
			}

			require.Equal(t, want, log)

			log = nil
		}

		t.Run("each write and read", func(t *testing.T) {
			s := ant.Session(db)
			deed := &Deed{Title: "a"}

			require.NoError(t, s.Deeds.Insert(ctx, deed))
			ran(t, "Validate", "BeforeInsert", "AfterInsert")

			deed.Title = "b"

			require.NoError(t, s.SaveChanges(ctx))
			ran(t, "Validate", "BeforeUpdate", "AfterUpdate")

			rows, err := db.Deeds.Where(ant.Eq(&Deeds.ID, deed.ID)).All(ctx)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, Leased{HolderID: 7}, rows[0].Leased)
			require.Equal(t, Clerked{Clerk: "ann"}, rows[0].Clerked)
			ran(t, "AfterLoad", "AfterInclude")

			require.NoError(t, ant.Remove(ctx, s, deed))
			require.NoError(t, s.SaveChanges(ctx))
			ran(t, "BeforeDelete", "AfterDelete")
		})

		t.Run("bulk insert", func(t *testing.T) {
			_, err := db.Deeds.InsertMany(ctx, []*Deed{{Title: "c", Clerked: Clerked{Clerk: "-"}}})
			require.ErrorIs(t, err, errNoClerk)

			log = nil

			_, err = db.Deeds.InsertMany(ctx, []*Deed{{Title: "c"}})
			require.NoError(t, err)
			ran(t, "Validate")
		})

		t.Run("upsert", func(t *testing.T) {
			if !fixture.Has(target, dialect.OnConflict) {
				t.Skip("no upsert on " + target.Name)
			}

			log = nil
			deed := &Deed{Title: "d"}

			_, err := db.Deeds.Upsert(
				ctx,
				deed,
				ant.OnConflict(&Deeds.Title).DoUpdate(ant.F(&Deeds.Title)),
			)
			require.NoError(t, err)
			ran(t, "Validate", "BeforeInsert", "AfterInsert")
			require.Equal(t, int64(7), deed.HolderID)
		})

		t.Run("an error ends the write", func(t *testing.T) {
			log = nil

			noHolder := context.WithValue(ctx, leaseholderKey{}, nil)

			require.ErrorIs(t, db.Deeds.Insert(noHolder, &Deed{Title: "refused"}), errNoLeaseholder)
			require.NotContains(t, log, "clerked.BeforeInsert")

			n, err := db.Deeds.Where(ant.Eq(&Deeds.Title, "refused")).Count(ctx)
			require.NoError(t, err)
			require.Zero(t, n)

			log = nil
		})

		t.Run("without hooks", func(t *testing.T) {
			require.NoError(
				t,
				db.Deeds.Insert(ant.WithoutHooks(t.Context()), &Deed{Title: "plain"}),
			)

			require.Empty(t, log)
		})

		t.Run("two levels down", func(t *testing.T) {
			charter := &Charter{Title: "a"}

			require.NoError(t, db.Charters.Insert(ctx, charter))
			ran(t, "Validate", "BeforeInsert", "AfterInsert")
			require.Equal(t, int64(7), charter.HolderID)
			require.Equal(t, "ann", charter.Clerk)
		})

		t.Run("one of the model's own hides them", func(t *testing.T) {
			permit := &Permit{Title: "a"}

			require.NoError(t, db.Permits.Insert(ctx, permit))
			require.Zero(t, permit.HolderID)
			require.Equal(t, "ann", permit.Clerk)

			require.Equal(
				t,
				[]string{
					"leased.Validate",
					"clerked.Validate",
					"clerked.BeforeInsert",
					"leased.AfterInsert",
					"clerked.AfterInsert",
				},
				log,
			)
		})
	})
}
