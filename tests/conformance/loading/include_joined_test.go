package loading

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// IncludeJoined applies the relation's own conditions, as IncludeOne does: the
// polymorphic type column (#310), a Where scope, and a Latest pick, which
// otherwise returned each parent once per child.
func TestConformanceIncludeJoinedRelationConditions(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		fixture.JrTables(t, target)

		db, err := ant.Open[fixture.JrDB](ctx, target.Dialect, target.DSN, ant.WithTracking(false))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(
			t,
			db.JrEssays.Insert(
				ctx,
				&fixture.JrEssay{ID: 1, Title: "e1"},
				&fixture.JrEssay{ID: 2, Title: "e2"},
			),
		)

		require.NoError(t, db.JrVideos.Insert(ctx, &fixture.JrVideo{ID: 1, Title: "v1"}))

		one := int64(1)
		require.NoError(t, db.JrNotes.Insert(
			ctx,
			&fixture.JrNote{
				ID:        1,
				OwnerType: "essay",
				OwnerID:   1,
				Weight:    1,
			},
			&fixture.JrNote{
				ID:         3,
				OwnerType:  "essay",
				OwnerID:    1,
				Weight:     3,
				ParentType: "note",
				ParentID:   &one,
			},
			&fixture.JrNote{
				ID:         4,
				OwnerType:  "essay",
				OwnerID:    2,
				Weight:     7,
				ParentType: "essay",
				ParentID:   &one,
			},
			&fixture.JrNote{
				ID:        5,
				OwnerType: "video",
				OwnerID:   1,
				Weight:    9,
			},
		))

		t.Run("morph belongs-to", func(t *testing.T) {
			notes, err := db.JrNotes.OrderBy(&fixture.JrNotes.ID).
				IncludeJoined(&fixture.JrNotes.Essay).
				IncludeJoined(&fixture.JrNotes.Video).
				All(ctx)
			require.NoError(t, err)

			essays := map[int64]string{}
			videos := map[int64]string{}

			for _, n := range notes {
				if n.Essay != nil {
					essays[n.ID] = n.Essay.Title
				}

				if n.Video != nil {
					videos[n.ID] = n.Video.Title
				}
			}

			require.Equal(
				t,
				map[int64]string{1: "e1", 3: "e1", 4: "e2"},
				essays,
				"note 5 is on a video",
			)

			require.Equal(t, map[int64]string{5: "v1"}, videos, "notes 1, 3 and 4 are on essays")

			want, err := db.JrNotes.OrderBy(&fixture.JrNotes.ID).
				IncludeOne(&fixture.JrNotes.Essay).
				IncludeOne(&fixture.JrNotes.Video).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, want, notes, "as IncludeOne loads them")
		})

		t.Run("morph belongs-to of its own table", func(t *testing.T) {
			notes, err := db.JrNotes.OrderBy(&fixture.JrNotes.ID).
				IncludeJoined(&fixture.JrNotes.Parent).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, notes, 4)

			require.NotNil(
				t,
				notes[1].Parent,
				"note 3's type column is on the note itself, not on its parent",
			)

			require.Equal(t, int64(1), notes[1].Parent.ID)
			require.Nil(t, notes[2].Parent, "note 4's parent is an essay")

			want, err := db.JrNotes.OrderBy(&fixture.JrNotes.ID).
				IncludeOne(&fixture.JrNotes.Parent).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, want, notes)
		})

		t.Run("picked has-one with a morph", func(t *testing.T) {
			essays, err := db.JrEssays.OrderBy(&fixture.JrEssays.ID).
				IncludeJoined(&fixture.JrEssays.LastNote).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, essays, 2, "each essay once, not once per note")
			require.NotNil(t, essays[0].LastNote)

			require.Equal(
				t,
				int64(3),
				essays[0].LastNote.ID,
				"the newest essay note, not video note 5",
			)

			require.NotNil(t, essays[1].LastNote)
			require.Equal(t, int64(4), essays[1].LastNote.ID)

			want, err := db.JrEssays.OrderBy(&fixture.JrEssays.ID).
				IncludeOne(&fixture.JrEssays.LastNote).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, want, essays)
		})

		t.Run("has-one picked by another column", func(t *testing.T) {
			essays, err := db.JrEssays.OrderBy(&fixture.JrEssays.ID).
				IncludeJoined(&fixture.JrEssays.Top).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, essays, 2)
			require.NotNil(t, essays[0].Top)

			require.Equal(
				t,
				int64(3),
				essays[0].Top.ID,
				"the heaviest essay note, not video note 5",
			)

			want, err := db.JrEssays.OrderBy(&fixture.JrEssays.ID).
				IncludeOne(&fixture.JrEssays.Top).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, want, essays)
		})

		t.Run("picked has-one of a composite key", func(t *testing.T) {
			_, err := db.JrEssays.IncludeJoined(&fixture.JrEssays.LastTag).All(ctx)
			require.ErrorIs(t, err, ant.ErrNotImplemented)
			require.ErrorContains(t, err, "JrEssay.LastTag")
			require.ErrorContains(t, err, "use IncludeOne")
		})

		t.Run("scoped has-one", func(t *testing.T) {
			essays, err := db.JrEssays.OrderBy(&fixture.JrEssays.ID).
				IncludeJoined(&fixture.JrEssays.Heavy).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, essays, 2)
			require.Nil(t, essays[0].Heavy, "no essay note of essay 1 weighs over 5")
			require.NotNil(t, essays[1].Heavy)
			require.Equal(t, int64(4), essays[1].Heavy.ID)

			want, err := db.JrEssays.OrderBy(&fixture.JrEssays.ID).
				IncludeOne(&fixture.JrEssays.Heavy).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, want, essays)
		})
	})
}
