package keys_and_identity

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// A row whose key is its parent's, given to a parent that is stored already, says
// nothing of whether it is new. It was taken for a stored one, and the save wrote
// nothing and returned no error.
func TestConformanceSharedKeyOfAStoredParent(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openOwners(t, target)

		// load returns a new owner, with a badge if code is set, loaded in a session.
		load := func(t *testing.T, code string) (*OwnerDB, *Owner) {
			t.Helper()

			owner := &Owner{Name: t.Name()}

			if code != "" {
				owner.Badge = &Badge{Code: code}
			}

			session := ant.Session(db)
			require.NoError(t, ant.Add(ctx, session, owner))
			require.NoError(t, session.SaveChanges(ctx))

			session = ant.Session(db, ant.WithTracking(true))

			owner, err := session.Owners.
				Where(ant.Eq(&Owners.ID, owner.ID)).
				IncludeOne(&Owners.Badge).
				First(ctx)
			require.NoError(t, err)

			return session, owner
		}

		badge := func(t *testing.T, owner *Owner) string {
			t.Helper()

			badge, err := db.Badges.Where(ant.Eq(&Badges.OwnerID, owner.ID)).First(ctx)
			if errors.Is(err, ant.ErrNotFound) {
				return ""
			}

			require.NoError(t, err)

			return badge.Code
		}

		saved := func(t *testing.T, session *OwnerDB, owner *Owner, code string) {
			t.Helper()

			changed, err := session.HasChanges(ctx)
			require.NoError(t, err)
			require.True(t, changed)
			require.NoError(t, session.SaveChanges(ctx))
			require.Equal(t, code, badge(t, owner))
			require.Equal(t, owner.ID, owner.Badge.OwnerID)

			changed, err = session.HasChanges(ctx)
			require.NoError(t, err)
			require.False(t, changed)

			owner.Badge.Code = code + "2"

			require.NoError(t, session.SaveChanges(ctx))
			require.Equal(t, code+"2", badge(t, owner))
		}

		t.Run("without its key", func(t *testing.T) {
			session, owner := load(t, "")
			owner.Badge = &Badge{Code: "a"}
			saved(t, session, owner, "a")
		})

		t.Run("with its key", func(t *testing.T) {
			session, owner := load(t, "")
			owner.Badge = &Badge{OwnerID: owner.ID, Code: "b"}
			saved(t, session, owner, "b")
		})

		t.Run("with nothing but its key", func(t *testing.T) {
			session, owner := load(t, "")
			owner.Locker = &Locker{OwnerID: owner.ID}

			require.NoError(t, session.SaveChanges(ctx))

			lockers, err := db.Lockers.Where(ant.Eq(&Lockers.OwnerID, owner.ID)).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, lockers)
		})

		t.Run("that leads back to its parent", func(t *testing.T) {
			session, owner := load(t, "")
			owner.Badge = &Badge{OwnerID: owner.ID, Code: "c", Owner: owner}
			saved(t, session, owner, "c")
		})

		t.Run("in a transaction", func(t *testing.T) {
			session, owner := load(t, "")

			require.NoError(t, session.Tx(ctx, func(tx *OwnerDB) error {
				owner.Badge = &Badge{OwnerID: owner.ID, Code: "d"}

				return tx.SaveChanges(ctx)
			}))

			require.Equal(t, "d", badge(t, owner))
		})

		t.Run("in place of the one that was loaded", func(t *testing.T) {
			session, owner := load(t, "old1")
			owner.Badge = &Badge{OwnerID: owner.ID, Code: "e"}
			saved(t, session, owner, "e")

			session, owner = load(t, "old2")
			owner.Badge = &Badge{Code: "f"}
			saved(t, session, owner, "f")
		})

		// Its parent was loaded without it.
		t.Run("that is stored", func(t *testing.T) {
			_, owner := load(t, "g")
			session := ant.Session(db, ant.WithTracking(true))

			owner, err := session.Owners.Where(ant.Eq(&Owners.ID, owner.ID)).First(ctx)
			require.NoError(t, err)

			owner.Badge = &Badge{OwnerID: owner.ID, Code: "g"}

			require.NoError(t, session.SaveChanges(ctx))

			session = ant.Session(db, ant.WithTracking(true))
			owner, err = session.Owners.Where(ant.Eq(&Owners.ID, owner.ID)).First(ctx)
			require.NoError(t, err)

			owner.Badge = &Badge{OwnerID: owner.ID, Code: "other"}

			require.ErrorIs(t, session.SaveChanges(ctx), ant.ErrNotTracked)
			require.Equal(t, "g", badge(t, owner))
		})
	})
}

// A badge that was loaded with its owner still points to it once the owner is removed.
// Each later save then wrote what the owner held and had never been saved, which the
// foreign key refused, so the session could save nothing any more.
func TestConformanceChildOfARemovedParent(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openOwners(t, target)

		load := func(t *testing.T, name string) (*OwnerDB, *Badge) {
			t.Helper()

			session := ant.Session(db)
			require.NoError(t, ant.Add(ctx, session, &Owner{Name: name, Badge: &Badge{Code: name}}))
			require.NoError(t, session.SaveChanges(ctx))

			session = ant.Session(db)

			badge, err := session.Badges.
				Where(ant.Eq(&Badges.Code, name)).
				IncludeOne(&Badges.Owner).
				First(ctx)
			require.NoError(t, err)

			return session, badge
		}

		lockers := func(t *testing.T) int64 {
			t.Helper()

			count, err := db.Lockers.Count(ctx)
			require.NoError(t, err)

			return count
		}

		remove := func(session *OwnerDB, badge *Badge) error {
			badge.Owner.Locker = &Locker{Code: "new"}

			if err := ant.Remove(ctx, session, badge.Owner); err != nil {
				return err
			}

			return session.SaveChanges(ctx)
		}

		t.Run("removed", func(t *testing.T) {
			session, badge := load(t, "ann")
			require.NoError(t, remove(session, badge))

			changed, err := session.HasChanges(ctx)
			require.NoError(t, err)
			require.False(t, changed)

			for range 2 {
				require.NoError(t, session.SaveChanges(ctx))
			}

			require.Zero(t, lockers(t))
		})

		t.Run("removed and added again", func(t *testing.T) {
			session, badge := load(t, "ben")
			require.NoError(t, remove(session, badge))

			owner := badge.Owner
			owner.ID, owner.Locker, owner.Badge = 0, nil, nil

			require.NoError(t, ant.Detach(ctx, session, badge))
			require.NoError(t, ant.Add(ctx, session, &Badge{Code: "ben again", Owner: owner}))
			require.NoError(t, session.SaveChanges(ctx))

			badge, err := db.Badges.Where(ant.Eq(&Badges.OwnerID, owner.ID)).First(ctx)
			require.NoError(t, err)
			require.Equal(t, "ben again", badge.Code)
		})

		// The rollback undoes the save, not the request to remove the owner.
		t.Run("removed in a transaction that rolls back", func(t *testing.T) {
			session, badge := load(t, "cat")
			undo := errors.New("undo")

			err := session.Tx(ctx, func(tx *OwnerDB) error {
				return errors.Join(remove(tx, badge), undo)
			})
			require.ErrorIs(t, err, undo)

			_, err = db.Owners.Find(ctx, badge.OwnerID)
			require.NoError(t, err)

			for range 2 {
				require.NoError(t, session.SaveChanges(ctx))
			}

			_, err = db.Owners.Find(ctx, badge.OwnerID)
			require.ErrorIs(t, err, ant.ErrNotFound)
			require.Zero(t, lockers(t))
		})
	})
}
