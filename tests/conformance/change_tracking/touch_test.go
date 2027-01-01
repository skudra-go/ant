package change_tracking

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type (
	// Story tells conflicting edits by the time of its last one.
	Story struct {
		ID        int64
		Title     string
		UpdatedAt time.Time `ant:"token"`
		Notes     []StoryNote
	}

	// StoryNote touches its story.
	StoryNote struct {
		ID      int64
		StoryID int64
		Body    string
		Story   *Story
	}

	// Saga is a Story whose times are no token.
	Saga struct {
		ID        int64
		Title     string
		UpdatedAt time.Time
		Parts     []SagaPart
	}

	// SagaPart touches its saga.
	SagaPart struct {
		ID     int64
		SagaID int64
		Body   string
		Saga   *Saga
	}

	StoryDB struct {
		ant.Context
		Stories ant.Table[Story]
		Notes   ant.Table[StoryNote]
		Sagas   ant.Table[Saga]
		Parts   ant.Table[SagaPart]
	}
)

var (
	Stories    = ant.Fields[Story]()
	StoryNotes = ant.Fields[StoryNote]()
	Sagas      = ant.Fields[Saga]()
	SagaParts  = ant.Fields[SagaPart]()
)

func (StoryNote) Configure(b *ant.ModelBuilder[StoryNote]) {
	b.BelongsTo(&StoryNotes.Story).Touch()
}

func (SagaPart) Configure(b *ant.ModelBuilder[SagaPart]) { b.BelongsTo(&SagaParts.Saga).Touch() }

// A child's write touches its parent, which the session then knows the time of. It kept
// the one from before, and the next save of a parent whose token it is failed (#840).
func TestConformanceTouchedParentIsSavedNext(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		root, err := ant.Open[StoryDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)

		defer root.Close()

		require.NoError(t, root.EnsureCreated(ctx))

		// open stores a story of two notes, and loads it into a session.
		open := func(t *testing.T) (*StoryDB, *Story) {
			t.Helper()

			stored := &Story{Title: "old", Notes: []StoryNote{{Body: "one"}, {Body: "two"}}}
			require.NoError(t, root.Stories.Insert(ctx, stored))

			s := ant.Session(root)
			story, err := s.Stories.
				Include(&Stories.Notes, func(q *ant.Query[StoryNote]) *ant.Query[StoryNote] {
					return q.OrderBy(&StoryNotes.ID)
				}).
				Find(ctx, stored.ID)
			require.NoError(t, err)

			return s, story
		}

		// edits saves an edit of the story, which holds the time of its row.
		edits := func(t *testing.T, s *StoryDB, story *Story) {
			t.Helper()

			changed, err := s.HasChanges(ctx)
			require.NoError(t, err)
			require.False(t, changed)

			row, err := root.Stories.Find(ctx, story.ID)
			require.NoError(t, err)

			require.True(
				t,
				row.UpdatedAt.Equal(story.UpdatedAt),
				"%v %v",
				row.UpdatedAt,
				story.UpdatedAt,
			)

			story.Title = "new"

			require.NoError(t, s.SaveChanges(ctx))

			row, err = root.Stories.Find(ctx, story.ID)
			require.NoError(t, err)
			require.Equal(t, "new", row.Title)
		}

		for name, write := range map[string]func(s *StoryDB, story *Story) error{
			"a note edited": func(s *StoryDB, story *Story) error {
				story.Notes[0].Body = "edited"

				return s.SaveChanges(ctx)
			},
			"both edited": func(s *StoryDB, story *Story) error {
				story.Title, story.Notes[0].Body = "both", "edited"

				return s.SaveChanges(ctx)
			},
			"a note added": func(s *StoryDB, story *Story) error {
				story.Notes = append(story.Notes, StoryNote{Body: "three"})

				return s.SaveChanges(ctx)
			},
			"a note removed": func(s *StoryDB, story *Story) error {
				story.Notes = story.Notes[:1]

				return s.SaveChanges(ctx)
			},
			"a note inserted by itself": func(s *StoryDB, story *Story) error {
				return s.Notes.Insert(ctx, &StoryNote{StoryID: story.ID, Body: "three"})
			},
			"a note updated by itself": func(s *StoryDB, story *Story) error {
				story.Notes[0].Body = "whole"

				return s.Notes.Update(ctx, &story.Notes[0])
			},
			"in a transaction": func(s *StoryDB, story *Story) error {
				story.Notes[0].Body = "edited"

				return s.Tx(ctx, func(tx *StoryDB) error { return tx.SaveChanges(ctx) })
			},
		} {
			t.Run(name, func(t *testing.T) {
				s, story := open(t)
				require.NoError(t, write(s, story))
				edits(t, s, story)
			})
		}

		t.Run("a story and its notes inserted together", func(t *testing.T) {
			s := ant.Session(root)
			story := &Story{Title: "old", Notes: []StoryNote{{Body: "one"}}}
			require.NoError(t, ant.Add(ctx, s, story))
			require.NoError(t, s.SaveChanges(ctx))
			edits(t, s, story)
		})

		t.Run("inserted with no session", func(t *testing.T) {
			story := &Story{Title: "old", Notes: []StoryNote{{Body: "one"}}}
			require.NoError(t, root.Stories.Insert(ctx, story))
			require.True(t, reread(t, root, story.ID).UpdatedAt.Equal(story.UpdatedAt))
			require.NoError(t, root.Stories.Update(ctx, story))
		})

		t.Run("a rollback takes the time back", func(t *testing.T) {
			s, story := open(t)
			before := story.UpdatedAt
			undo := errors.New("undo")

			story.Notes[0].Body = "edited"

			require.ErrorIs(
				t,
				s.Tx(ctx, func(tx *StoryDB) error {
					if err := tx.SaveChanges(ctx); err != nil {
						return err
					}

					require.False(t, story.UpdatedAt.Equal(before))

					return undo
				}),
				undo,
			)

			require.True(t, story.UpdatedAt.Equal(before))

			require.NoError(t, s.SaveChanges(ctx), "the note is still to save")
			edits(t, s, story)
		})

		t.Run("another session's write is still a conflict", func(t *testing.T) {
			s, story := open(t)

			_, err := root.Stories.Where(ant.Eq(&Stories.ID, story.ID)).
				Update(ctx, ant.Set(&Stories.Title, "theirs"))
			require.NoError(t, err)

			theirs := reread(t, root, story.ID).UpdatedAt

			story.Notes[0].Body = "edited"

			require.NoError(t, s.SaveChanges(ctx))
			require.True(t, reread(t, root, story.ID).UpdatedAt.After(theirs), "it is touched")

			story.Title = "mine"

			require.ErrorIs(t, s.SaveChanges(ctx), ant.ErrConcurrency)
		})

		t.Run("with no token the time is kept up", func(t *testing.T) {
			stored := &Saga{Title: "old", Parts: []SagaPart{{Body: "one"}}}
			require.NoError(t, root.Sagas.Insert(ctx, stored))

			s := ant.Session(root)
			saga, err := s.Sagas.Include(&Sagas.Parts).Find(ctx, stored.ID)
			require.NoError(t, err)

			saga.Parts[0].Body = "edited"

			require.NoError(t, s.SaveChanges(ctx))

			row, err := root.Sagas.Find(ctx, saga.ID)
			require.NoError(t, err)
			require.True(t, row.UpdatedAt.Equal(saga.UpdatedAt))

			changed, err := s.HasChanges(ctx)
			require.NoError(t, err)
			require.False(t, changed)
		})
	})
}

func reread(t *testing.T, root *StoryDB, id int64) *Story {
	t.Helper()

	story, err := root.Stories.Find(context.Background(), id)
	require.NoError(t, err)

	return story
}
