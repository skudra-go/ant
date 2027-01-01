package change_tracking

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type (
	// Treatise counts its writes, those of its glosses among them.
	Treatise struct {
		ID        int64
		Title     string
		UpdatedAt time.Time
		DeletedAt ant.DeletedAt
		Version   int64 `ant:"version"`
		Glosses   []Gloss
	}

	// Gloss touches its treatise.
	Gloss struct {
		ID         int64
		TreatiseID int64
		Body       string
		Treatise   *Treatise
	}

	// Ledger has a version and no time, and its lines refer to it by its code.
	Ledger struct {
		ID      int64
		Code    string `ant:"unique"`
		Title   string
		Version int `ant:"version"`
		Lines   []LedgerLine
	}

	// LedgerLine touches its ledger.
	LedgerLine struct {
		ID         int64
		LedgerCode string
		Body       string
		Ledger     *Ledger
	}

	TreatiseDB struct {
		ant.Context
		Treatises ant.Table[Treatise]
		Glosses   ant.Table[Gloss]
		Ledgers   ant.Table[Ledger]
		Lines     ant.Table[LedgerLine]
	}
)

var (
	Treatises   = ant.Fields[Treatise]()
	Glosses     = ant.Fields[Gloss]()
	Ledgers     = ant.Fields[Ledger]()
	LedgerLines = ant.Fields[LedgerLine]()
)

func (Gloss) Configure(b *ant.ModelBuilder[Gloss]) { b.BelongsTo(&Glosses.Treatise).Touch() }

func (Ledger) Configure(b *ant.ModelBuilder[Ledger]) {
	b.Column(&Ledgers.Code).Length(20)
	b.HasMany(&Ledgers.Lines).ForeignKey(&LedgerLines.LedgerCode).References(&Ledgers.Code)
}

func (LedgerLine) Configure(b *ant.ModelBuilder[LedgerLine]) {
	b.Column(&LedgerLines.LedgerCode).Length(20)

	b.BelongsTo(&LedgerLines.Ledger).
		ForeignKey(&LedgerLines.LedgerCode).
		References(&Ledgers.Code).
		Touch()
}

// A touch is an edit of the parent: it moves the version on, so that an ETag made of it
// changes, once for each save, and the session knows the version it gave (#904).
func TestConformanceTouchMovesTheVersion(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		root, err := ant.Open[TreatiseDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)

		defer root.Close()

		require.NoError(t, root.EnsureCreated(ctx))

		// open stores a treatise of two glosses, and loads it into a session.
		open := func(t *testing.T) (*TreatiseDB, *Treatise) {
			t.Helper()

			stored := &Treatise{Title: "old", Glosses: []Gloss{{Body: "one"}, {Body: "two"}}}
			require.NoError(t, root.Treatises.Insert(ctx, stored))
			require.EqualValues(t, 1, stored.Version, "an insert with its glosses is one write")

			s := ant.Session(root)
			treatise, err := s.Treatises.
				Include(&Treatises.Glosses, func(q *ant.Query[Gloss]) *ant.Query[Gloss] {
					return q.OrderBy(&Glosses.ID)
				}).
				Find(ctx, stored.ID)
			require.NoError(t, err)
			require.EqualValues(t, 1, treatise.Version)

			return s, treatise
		}

		version := func(t *testing.T, id int64) int64 {
			t.Helper()

			row, err := root.Treatises.WithDeleted().Find(ctx, id)
			require.NoError(t, err)

			return row.Version
		}

		for name, write := range map[string]func(s *TreatiseDB, treatise *Treatise) error{
			"a gloss edited": func(s *TreatiseDB, treatise *Treatise) error {
				treatise.Glosses[0].Body = "edited"

				return s.SaveChanges(ctx)
			},
			"two glosses edited": func(s *TreatiseDB, treatise *Treatise) error {
				treatise.Glosses[0].Body, treatise.Glosses[1].Body = "edited", "edited"

				return s.SaveChanges(ctx)
			},
			"the treatise and a gloss edited": func(s *TreatiseDB, treatise *Treatise) error {
				treatise.Title, treatise.Glosses[0].Body = "both", "edited"

				return s.SaveChanges(ctx)
			},
			"a gloss added": func(s *TreatiseDB, treatise *Treatise) error {
				treatise.Glosses = append(treatise.Glosses, Gloss{Body: "three"})

				return s.SaveChanges(ctx)
			},
			"a gloss removed": func(s *TreatiseDB, treatise *Treatise) error {
				treatise.Glosses = treatise.Glosses[:1]

				return s.SaveChanges(ctx)
			},
			"a gloss inserted by itself": func(s *TreatiseDB, treatise *Treatise) error {
				return s.Glosses.Insert(ctx, &Gloss{TreatiseID: treatise.ID, Body: "three"})
			},
			"a gloss updated by itself": func(s *TreatiseDB, treatise *Treatise) error {
				treatise.Glosses[0].Body = "whole"

				return s.Glosses.Update(ctx, &treatise.Glosses[0])
			},
			"in a transaction": func(s *TreatiseDB, treatise *Treatise) error {
				treatise.Glosses[0].Body = "edited"

				return s.Tx(ctx, func(tx *TreatiseDB) error { return tx.SaveChanges(ctx) })
			},
		} {
			t.Run(name, func(t *testing.T) {
				s, treatise := open(t)
				require.NoError(t, write(s, treatise))
				require.EqualValues(t, 2, version(t, treatise.ID))
				require.EqualValues(t, 2, treatise.Version)

				changed, err := s.HasChanges(ctx)
				require.NoError(t, err)
				require.False(t, changed)

				treatise.Title = "new"

				require.NoError(t, s.SaveChanges(ctx))
				require.EqualValues(t, 3, version(t, treatise.ID))
			})
		}

		t.Run("both treatises of a gloss that moves", func(t *testing.T) {
			s, from := open(t)
			to := &Treatise{Title: "other"}
			require.NoError(t, s.Treatises.Insert(ctx, to))

			from.Glosses[0].TreatiseID = to.ID

			require.NoError(t, s.SaveChanges(ctx))
			require.EqualValues(t, 2, version(t, from.ID))
			require.EqualValues(t, 2, version(t, to.ID))
			require.EqualValues(t, 2, from.Version)
			require.EqualValues(t, 2, to.Version)
		})

		t.Run("no session", func(t *testing.T) {
			treatise := &Treatise{Title: "old"}
			require.NoError(t, root.Treatises.Insert(ctx, treatise))

			require.NoError(
				t,
				root.Glosses.Insert(ctx, &Gloss{Body: "one", TreatiseID: treatise.ID}),
			)

			require.EqualValues(t, 2, version(t, treatise.ID))

			treatise.Title = "stale"

			require.ErrorIs(t, root.Treatises.Update(ctx, treatise), ant.ErrConcurrency)
		})

		t.Run("no session, with the treatise in the gloss", func(t *testing.T) {
			treatise := &Treatise{Title: "old"}
			require.NoError(t, root.Treatises.Insert(ctx, treatise))
			require.NoError(t, root.Glosses.Insert(ctx, &Gloss{Body: "one", Treatise: treatise}))
			require.EqualValues(t, version(t, treatise.ID), treatise.Version)

			treatise.Title = "new"

			require.NoError(t, root.Treatises.Update(ctx, treatise))

			before, undo := treatise.Version, errors.New("undo")

			require.ErrorIs(
				t,
				root.Tx(ctx, func(tx *TreatiseDB) error {
					gloss := &Gloss{Body: "two", Treatise: treatise}
					if err := tx.Glosses.Insert(ctx, gloss); err != nil {
						return err
					}

					require.Equal(t, before+1, treatise.Version)

					return undo
				}),
				undo,
			)

			require.Equal(t, before, treatise.Version)
			require.NoError(t, root.Treatises.Update(ctx, treatise))
		})

		t.Run("another copy of the treatise in the gloss", func(t *testing.T) {
			s, treatise := open(t)
			other := *treatise
			other.Glosses = nil

			require.NoError(t, s.Glosses.Insert(ctx, &Gloss{Body: "three", Treatise: &other}))
			require.EqualValues(t, 2, version(t, treatise.ID))
			require.EqualValues(t, 2, treatise.Version)

			treatise.Title = "new"

			require.NoError(t, s.SaveChanges(ctx))
		})

		t.Run("no session, with a treatise of a key alone in the gloss", func(t *testing.T) {
			stored := &Treatise{Title: "old"}
			require.NoError(t, root.Treatises.Insert(ctx, stored))

			stub := &Treatise{ID: stored.ID}
			require.NoError(t, root.Glosses.Insert(ctx, &Gloss{Body: "one", Treatise: stub}))
			require.EqualValues(t, 2, version(t, stored.ID))
			require.Equal(t, Treatise{ID: stored.ID}, *stub)
		})

		t.Run("a rollback takes the version back", func(t *testing.T) {
			s, treatise := open(t)
			undo := errors.New("undo")

			treatise.Glosses[0].Body = "edited"

			require.ErrorIs(
				t,
				s.Tx(ctx, func(tx *TreatiseDB) error {
					if err := tx.SaveChanges(ctx); err != nil {
						return err
					}

					require.EqualValues(t, 2, treatise.Version)

					return undo
				}),
				undo,
			)

			require.EqualValues(t, 1, treatise.Version)
			require.NoError(t, s.SaveChanges(ctx), "the gloss is still to save")
			require.EqualValues(t, 2, treatise.Version)
			require.EqualValues(t, 2, version(t, treatise.ID))
		})

		t.Run("a treatise loaded before a gloss was written is stale", func(t *testing.T) {
			s, treatise := open(t)

			require.NoError(
				t,
				root.Glosses.Insert(ctx, &Gloss{TreatiseID: treatise.ID, Body: "theirs"}),
			)

			// A gloss of this session's own isn't in the way of theirs, and doesn't
			// make the treatise it holds a new one.
			treatise.Glosses[0].Body = "mine"

			require.NoError(t, s.SaveChanges(ctx))
			require.EqualValues(t, 3, version(t, treatise.ID))
			require.EqualValues(t, 1, treatise.Version)

			treatise.Title = "mine"

			require.ErrorIs(t, s.SaveChanges(ctx), ant.ErrConcurrency)
		})

		t.Run("a treatise deleted with a gloss", func(t *testing.T) {
			s, treatise := open(t)

			require.NoError(t, ant.Remove(ctx, s, &treatise.Glosses[0]))
			require.NoError(t, ant.Remove(ctx, s, treatise))
			require.NoError(t, s.SaveChanges(ctx))
			require.EqualValues(t, 2, version(t, treatise.ID), "the delete is one write")
		})

		t.Run("a ledger with no time, found by its code", func(t *testing.T) {
			require.NoError(t, root.Ledgers.Insert(ctx, &Ledger{
				Code:  "a",
				Title: "old",
				Lines: []LedgerLine{{Body: "one"}},
			}))

			s := ant.Session(root)
			ledger, err := s.Ledgers.Include(&Ledgers.Lines).First(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, ledger.Version)

			ledger.Lines[0].Body = "edited"

			require.NoError(t, s.SaveChanges(ctx))
			require.Equal(t, 2, ledger.Version)

			require.NoError(t, s.Lines.Insert(ctx, &LedgerLine{LedgerCode: "a", Body: "two"}))
			require.Equal(t, 3, ledger.Version)

			ledger.Title = "new"

			require.NoError(t, s.SaveChanges(ctx))

			row, err := root.Ledgers.Find(ctx, ledger.ID)
			require.NoError(t, err)
			require.Equal(t, "new", row.Title)
			require.Equal(t, 4, row.Version)
		})
	})
}
