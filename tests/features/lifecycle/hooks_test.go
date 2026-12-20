package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// A model gets hooks by having methods with these names.
type Member struct {
	ID    int64
	Name  string
	Email string
	Log   []string `ant:"-"`
}

var errInvalid = errors.New("name is required")

func (m *Member) Validate(context.Context) error {
	if m.Name == "" {
		return errInvalid
	}

	return nil
}

func (m *Member) BeforeInsert(context.Context) error {
	m.Log = append(m.Log, "before insert")
	m.Email = strings.ToLower(m.Email)

	return nil
}

func (m *Member) AfterInsert(context.Context) error {
	m.Log = append(m.Log, "after insert")

	if m.Name == "fail after insert" {
		return errors.New("rejected")
	}

	return nil
}

func (m *Member) BeforeUpdate(context.Context) error {
	m.Log = append(m.Log, "before update")
	m.Email = strings.ToLower(m.Email)

	return nil
}

func (m *Member) AfterUpdate(context.Context) error {
	m.Log = append(m.Log, "after update")

	return nil
}

func (m *Member) BeforeDelete(context.Context) error {
	m.Log = append(m.Log, "before delete")

	if m.Name == "protected" {
		return errors.New("cannot delete")
	}

	return nil
}

func (m *Member) AfterDelete(context.Context) error {
	m.Log = append(m.Log, "after delete")

	return nil
}

func (m *Member) AfterLoad(context.Context) error {
	m.Log = append(m.Log, "loaded")

	return nil
}

type MembersDB struct {
	ant.Context
	Members ant.Table[Member]
}

var Members = ant.Fields[Member]()

const membersDDL = `CREATE TABLE members (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL, email TEXT NOT NULL)`

func TestHooks(t *testing.T) {
	fixture.RunTrackedWith(t, membersDDL, func(t *testing.T, db *MembersDB) {
		ctx := t.Context()
		count := func() int64 {
			n, err := db.Members.Count(ctx)
			require.NoError(t, err)

			return n
		}

		t.Run("insert runs hooks, in order", func(t *testing.T) {
			m := &Member{Name: "Ann", Email: "ANN@X"}
			require.NoError(t, db.Members.Insert(ctx, m))
			require.Equal(t, []string{"before insert", "after insert"}, m.Log)
			require.Equal(t, "ann@x", m.Email, "a before hook can change what is written")
		})

		t.Run("Validate stops the write", func(t *testing.T) {
			before := count()

			require.ErrorIs(t, db.Members.Insert(ctx, &Member{}), errInvalid)
			require.Equal(t, before, count())
		})

		t.Run("an after hook's error undoes the write", func(t *testing.T) {
			before := count()
			m := &Member{Name: "fail after insert", Email: "x"}
			require.Error(t, db.Members.Insert(ctx, m))
			require.Equal(t, before, count())
			require.Zero(t, m.ID)
		})

		t.Run("update runs hooks, and a before hook's change is saved", func(t *testing.T) {
			session := ant.Session(db)
			m := &Member{Name: "Ben", Email: "ben@x"}
			require.NoError(t, session.Members.Insert(ctx, m))
			m.Log = nil
			m.Email = "BEN@Y"

			require.NoError(t, session.SaveChanges(ctx))
			require.Equal(t, []string{"before update", "after update"}, m.Log)

			got, err := db.Members.NoTracking().Find(ctx, m.ID)
			require.NoError(t, err)
			require.Equal(t, "ben@y", got.Email)
		})

		t.Run("no change runs no hook", func(t *testing.T) {
			session := ant.Session(db)
			m := &Member{Name: "Cal", Email: "c"}
			require.NoError(t, session.Members.Insert(ctx, m))
			m.Log = nil

			require.NoError(t, session.SaveChanges(ctx))
			require.Empty(t, m.Log)
		})

		t.Run("Validate runs on update", func(t *testing.T) {
			session := ant.Session(db)
			m := &Member{Name: "Dee", Email: "d"}
			require.NoError(t, session.Members.Insert(ctx, m))
			m.Name = ""

			require.ErrorIs(t, session.SaveChanges(ctx), errInvalid)
		})

		t.Run("delete runs hooks, and a before hook can refuse", func(t *testing.T) {
			session := ant.Session(db)
			m := &Member{Name: "protected", Email: "p"}
			require.NoError(t, session.Members.Insert(ctx, m))
			require.NoError(t, ant.Remove(ctx, session, m))
			require.ErrorContains(t, session.SaveChanges(ctx), "cannot delete")

			m.Name = "open"

			require.NoError(t, session.SaveChanges(ctx))
			require.Contains(t, m.Log, "after delete")
		})

		t.Run("AfterLoad runs on loaded rows", func(t *testing.T) {
			m, err := ant.Session(db).Members.First(ctx)
			require.NoError(t, err)
			require.Contains(t, m.Log, "loaded")
		})

		t.Run("WithoutHooks skips them", func(t *testing.T) {
			m := &Member{Email: "NOT LOWERED", Name: ""}
			require.NoError(t, db.Members.Insert(ant.WithoutHooks(ctx), m))
			require.Empty(t, m.Log)
		})

		t.Run("bulk writes run none", func(t *testing.T) {
			_, err := db.Members.Unfiltered().Update(ctx, ant.Set(&Members.Name, ""))
			require.NoError(t, err)
		})
	})
}

// An observer hears about a write after it is committed.
func TestObservers(t *testing.T) {
	fixture.RunTrackedWith(t, membersDDL, func(t *testing.T, db *MembersDB) {
		ctx := t.Context()

		var inserted, updated, deleted []string

		require.NoError(t, ant.Observe(db, ant.Observer[Member]{
			Inserted: func(_ context.Context, m *Member) { inserted = append(inserted, m.Name) },
			Updated:  func(_ context.Context, m *Member) { updated = append(updated, m.Name) },
			Deleted:  func(_ context.Context, m *Member) { deleted = append(deleted, m.Name) },
		}))

		t.Run("each kind of write", func(t *testing.T) {
			m := &Member{Name: "a", Email: "a"}
			require.NoError(t, db.Members.Insert(ctx, m))
			require.Equal(t, []string{"a"}, inserted)

			m.Email = "b"

			require.NoError(t, db.SaveChanges(ctx))
			require.Equal(t, []string{"a"}, updated)

			require.NoError(t, ant.Remove(ctx, db, m))
			require.NoError(t, db.SaveChanges(ctx))
			require.Equal(t, []string{"a"}, deleted)
		})

		t.Run("a failed write is not reported", func(t *testing.T) {
			inserted = nil

			require.Error(t, db.Members.Insert(ctx, &Member{Name: "fail after insert", Email: "x"}))
			require.Empty(t, inserted)
		})

		t.Run("it waits for the outer transaction", func(t *testing.T) {
			inserted = nil
			err := db.Tx(ctx, func(tx *MembersDB) error {
				require.NoError(t, tx.Members.Insert(ctx, &Member{Name: "in tx", Email: "x"}))
				require.Empty(t, inserted, "not committed yet")

				return nil
			})
			require.NoError(t, err)
			require.Equal(t, []string{"in tx"}, inserted)
		})

		t.Run("a rollback is never reported", func(t *testing.T) {
			inserted = nil
			stop := errors.New("stop")
			err := db.Tx(ctx, func(tx *MembersDB) error {
				require.NoError(t, tx.Members.Insert(ctx, &Member{Name: "rolled", Email: "x"}))

				return stop
			})
			require.ErrorIs(t, err, stop)
			require.Empty(t, inserted)
		})

		t.Run("a rolled back savepoint is not reported either", func(t *testing.T) {
			inserted = nil
			stop := errors.New("stop")
			err := db.Tx(ctx, func(tx *MembersDB) error {
				require.NoError(t, tx.Members.Insert(ctx, &Member{Name: "before", Email: "x"}))

				require.ErrorIs(
					t,
					tx.Tx(ctx, func(inner *MembersDB) error {
						require.NoError(
							t,
							inner.Members.Insert(ctx, &Member{Name: "inner", Email: "x"}),
						)

						return stop
					}),
					stop,
				)

				return tx.Members.Insert(ctx, &Member{Name: "after", Email: "x"})
			})
			require.NoError(t, err)
			require.Equal(t, []string{"before", "after"}, inserted)
		})

		t.Run("sessions share observers", func(t *testing.T) {
			inserted = nil

			require.NoError(t, ant.Session(db).Members.Insert(ctx, &Member{Name: "s", Email: "x"}))
			require.Equal(t, []string{"s"}, inserted)
		})
	})
}

// An observer may register another observer. It applies from the next write.
func TestObserverMayObserve(t *testing.T) {
	fixture.RunWith(t, membersDDL, func(t *testing.T, db *MembersDB) {
		ctx := t.Context()

		var heard []string

		require.NoError(t, ant.Observe(db, ant.Observer[Member]{
			Inserted: func(_ context.Context, m *Member) {
				heard = append(heard, "first "+m.Name)

				if m.Name == "a" {
					require.NoError(t, ant.Observe(db, ant.Observer[Member]{
						Inserted: func(_ context.Context, m *Member) {
							heard = append(heard, "second "+m.Name)
						},
					}))
				}
			},
		}))

		// A deadlock here would hang until go test's timeout, so it is bounded.
		done := make(chan error, 1)

		go func() {
			if err := db.Members.Insert(ctx, &Member{Name: "a", Email: "a"}); err != nil {
				done <- err

				return
			}

			done <- db.Members.Insert(ctx, &Member{Name: "b", Email: "b"})
		}()

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("Observe inside an observer deadlocked")
		}

		require.Equal(t, []string{"first a", "first b", "second b"}, heard)
	})
}

// With tracking off, an inner rollback still leaves earlier work reported.
func TestObserversWithoutTracking(t *testing.T) {
	fixture.RunWith(t, membersDDL, func(t *testing.T, db *MembersDB) {
		ctx := t.Context()

		var inserted []string

		require.NoError(t, ant.Observe(db, ant.Observer[Member]{
			Inserted: func(_ context.Context, m *Member) { inserted = append(inserted, m.Name) },
		}))

		stop := errors.New("stop")
		err := db.Tx(ctx, func(tx *MembersDB) error {
			require.NoError(t, tx.Members.Insert(ctx, &Member{Name: "kept", Email: "x"}))

			require.ErrorIs(
				t,
				tx.Tx(ctx, func(inner *MembersDB) error {
					require.NoError(
						t,
						inner.Members.Insert(ctx, &Member{Name: "undone", Email: "x"}),
					)

					return stop
				}),
				stop,
			)

			return nil
		})
		require.NoError(t, err)
		require.Equal(t, []string{"kept"}, inserted)
	})
}

const uniqueMembersDDL = `CREATE TABLE unique_members (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL, email TEXT NOT NULL UNIQUE)`

// UniqueMember is a Member whose email is unique, which an upsert needs to name.
type UniqueMember struct {
	Member
}

func (UniqueMember) Configure(b *ant.ModelBuilder[UniqueMember]) {
	b.Table("unique_members")
	b.Index(&UniqueMembers.Email).Unique()
}

// UniqueMembers is UniqueMember's probe.
var UniqueMembers = ant.Fields[UniqueMember]()

// UniqueMembersDB holds it.
type UniqueMembersDB struct {
	ant.Context
	Members ant.Table[UniqueMember]
}

// Upsert offers its entity as a new row, so it runs Validate and the insert
// hooks, whichever way the database goes.
func TestUpsertHooks(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		fixture.Lacks(t, target, dialect.OnConflict)

		db := fixture.OpenWith[UniqueMembersDB](t, target, uniqueMembersDDL, ant.WithTracking(true))
		ctx := t.Context()

		byEmail := func() *ant.Conflict {
			return ant.OnConflict(&UniqueMembers.Email).DoUpdate(ant.F(&UniqueMembers.Name))
		}

		count := func() int64 {
			n, err := db.Members.Count(ctx)
			require.NoError(t, err)

			return n
		}

		t.Run("an insert runs the hooks, in order", func(t *testing.T) {
			m := &UniqueMember{Member: Member{Name: "Ann", Email: "ANN@X"}}
			wrote, err := db.Members.Upsert(ctx, m, byEmail())
			require.NoError(t, err)
			require.True(t, wrote)
			require.Equal(t, []string{"before insert", "after insert"}, m.Log)
			require.Equal(t, "ann@x", m.Email, "a before hook can change what is written")
		})

		t.Run("an update runs them too", func(t *testing.T) {
			m := &UniqueMember{Member: Member{Name: "Anna", Email: "Ann@X"}}
			_, err := db.Members.Upsert(ctx, m, byEmail())
			require.NoError(t, err)
			require.Equal(t, []string{"before insert", "after insert"}, m.Log)

			got, err := db.Members.NoTracking().Find(ctx, m.ID)
			require.NoError(t, err)
			require.Equal(t, "Anna", got.Name, "the lowered email found the row")
		})

		t.Run("Validate stops the write", func(t *testing.T) {
			before := count()
			m := &UniqueMember{Member: Member{Email: "nameless@x"}}

			_, err := db.Members.Upsert(ctx, m, byEmail())
			require.ErrorIs(t, err, errInvalid)
			require.Equal(t, before, count())
			require.Zero(t, m.ID)
		})

		t.Run("an after hook's error undoes the write", func(t *testing.T) {
			before := count()
			m := &UniqueMember{Member: Member{Name: "fail after insert", Email: "fail@x"}}

			_, err := db.Members.Upsert(ctx, m, byEmail())
			require.ErrorContains(t, err, "rejected")
			require.Equal(t, before, count())
			require.Zero(t, m.ID)

			require.Equal(
				t,
				ant.Detached,
				fixture.Entry(t, db, m).State(),
				"a failed upsert is not tracked",
			)
		})

		t.Run("WithoutHooks skips them", func(t *testing.T) {
			m := &UniqueMember{Member: Member{Email: "NOT LOWERED"}}
			_, err := db.Members.Upsert(ant.WithoutHooks(ctx), m, byEmail())
			require.NoError(t, err)
			require.Empty(t, m.Log)
		})
	})
}

// An After hook runs once the row is written, so what it sets on its entity is
// a change still to save, such as a slug made from the new key (#108).
type Story struct {
	ID    int64
	Name  string
	Slug  string
	Edits int
}

func (s *Story) AfterInsert(context.Context) error {
	s.Slug = fmt.Sprintf("%s-%d", s.Name, s.ID)

	return nil
}

func (s *Story) AfterUpdate(context.Context) error {
	s.Edits++

	return nil
}

type StoriesDB struct {
	ant.Context
	Stories ant.Table[Story]
}

func TestAfterHookChangesAreSaved(t *testing.T) {
	ddl := `CREATE TABLE stories (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL,
		slug TEXT NOT NULL, edits INT NOT NULL)`

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		db := fixture.OpenWith[StoriesDB](t, target, ddl, ant.WithTracking(true))
		ctx := t.Context()
		stored := func(id int64) *Story {
			t.Helper()

			got, err := db.Stories.NoTracking().Find(ctx, id)
			require.NoError(t, err)

			return got
		}

		for _, c := range []struct {
			name   string
			insert func(*StoriesDB, *Story) error
		}{
			{"Insert", func(db *StoriesDB, s *Story) error { return db.Stories.Insert(ctx, s) }},
			{"SaveChanges", func(db *StoriesDB, s *Story) error {
				if err := ant.Add(ctx, db, s); err != nil {
					return err
				}

				return db.SaveChanges(ctx)
			}},
			{"Upsert", func(db *StoriesDB, s *Story) error {
				_, err := db.Stories.Upsert(ctx, s, ant.OnConflict(&Stories.ID))

				return err
			}},
		} {
			t.Run(c.name, func(t *testing.T) {
				if c.name == "Upsert" {
					fixture.Lacks(t, target, dialect.OnConflict)
				}

				session := ant.Session(db)
				s := &Story{Name: "x"}
				require.NoError(t, c.insert(session, s))
				require.Equal(t, fmt.Sprintf("x-%d", s.ID), s.Slug)
				require.Empty(t, stored(s.ID).Slug, "the row was written before the hook ran")

				changed, err := session.HasChanges(ctx)
				require.NoError(t, err)
				require.True(t, changed, "the hook's edit is still to save")

				require.NoError(t, session.SaveChanges(ctx))
				require.Equal(t, s.Slug, stored(s.ID).Slug)
				require.Equal(t, 1, s.Edits, "AfterUpdate ran for that save")

				// Each save's AfterUpdate leaves one more edit to save, so a
				// hook that always changes its entity always has more.
				require.Equal(t, 0, stored(s.ID).Edits)
				require.NoError(t, session.SaveChanges(ctx))
				require.Equal(t, 1, stored(s.ID).Edits)
			})
		}

		t.Run("with no hooks there is nothing left", func(t *testing.T) {
			session := ant.Session(db)
			s := &Story{Name: "y"}
			require.NoError(t, session.Stories.Insert(ant.WithoutHooks(ctx), s))

			changed, err := session.HasChanges(ctx)
			require.NoError(t, err)
			require.False(t, changed)
		})
	})
}

var Stories = ant.Fields[Story]()
