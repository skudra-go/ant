package change_tracking

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type (
	// Thesis has rows of each kind that a relation can let go of.
	Thesis struct {
		ID       int64
		Title    string
		Remarks  []Remark
		Cites    []Cite
		Pages    []ThesisPage
		Topics   []ThesisTopic
		Abstract *Abstract
		EditorID *int64
		Editor   *Editor
	}

	// Remark is deleted once it is in no thesis.
	Remark struct {
		ID       int64
		ThesisID int64
		Text     string
		Body     string
		Replies  []RemarkReply
	}

	// RemarkReply is deleted once it is on no remark.
	RemarkReply struct {
		ID       int64
		RemarkID int64
		Text     string
		Body     string
	}

	// Cite can be in no thesis.
	Cite struct {
		ID       int64
		ThesisID *int64
		Text     string
		Body     string
		Version  int64 `ant:"version"`
	}

	// ThesisPage is keyed by its thesis and a number.
	ThesisPage struct {
		ThesisID int64
		Number   int64
		Body     string
	}

	// ThesisTopic is in many theses.
	ThesisTopic struct {
		ID   int64
		Name string
		Body string
	}

	// Abstract is the one abstract of an thesis.
	Abstract struct {
		ID       int64
		ThesisID int64
		Text     string
		Body     string
	}

	// Editor has many theses.
	Editor struct {
		ID   int64
		Name string
		Body string
	}

	ThesisDB struct {
		ant.Context
		Theses    ant.Table[Thesis]
		Remarks   ant.Table[Remark]
		Replies   ant.Table[RemarkReply]
		Cites     ant.Table[Cite]
		Pages     ant.Table[ThesisPage]
		Topics    ant.Table[ThesisTopic]
		Abstracts ant.Table[Abstract]
		Editors   ant.Table[Editor]
	}
)

var (
	Theses       = ant.Fields[Thesis]()
	Remarks      = ant.Fields[Remark]()
	Replies      = ant.Fields[RemarkReply]()
	Cites        = ant.Fields[Cite]()
	ThesisPages  = ant.Fields[ThesisPage]()
	ThesisTopics = ant.Fields[ThesisTopic]()
	Abstracts    = ant.Fields[Abstract]()
	Editors      = ant.Fields[Editor]()
)

func (Thesis) Configure(b *ant.ModelBuilder[Thesis]) {
	b.ManyToMany(&Theses.Topics).Through("thesis_topic_links")
}

func (ThesisPage) Configure(b *ant.ModelBuilder[ThesisPage]) {
	b.CompositeKey(ant.F(&ThesisPages.ThesisID), ant.F(&ThesisPages.Number))
}

type remarksKey struct{}

// BeforeDelete tells the ctx which text goes.
func (r *Remark) BeforeDelete(ctx context.Context) error {
	if seen, ok := ctx.Value(remarksKey{}).(*[]string); ok {
		*seen = append(*seen, r.Text+" "+r.Body)
	}

	return nil
}

func withTheses(t *testing.T, test func(t *testing.T, db *ThesisDB)) {
	t.Helper()

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[ThesisDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(t.Context()))

		test(t, db)
	})
}

// newThesis stores an thesis with two rows in each relation.
func newThesis(t *testing.T, db *ThesisDB) int64 {
	t.Helper()

	e := &Thesis{
		Title: "thesis",
		Remarks: []Remark{
			{
				Text:    "r0",
				Body:    "b0",
				Replies: []RemarkReply{{Text: "a", Body: "b"}, {Text: "c", Body: "d"}},
			},
			{Text: "r1", Body: "b1"},
		},
		Cites:    []Cite{{Text: "c0", Body: "b0"}, {Text: "c1", Body: "b1"}},
		Pages:    []ThesisPage{{Number: 1, Body: "p1"}, {Number: 2, Body: "p2"}},
		Topics:   []ThesisTopic{{Name: "t0", Body: "b0"}, {Name: "t1", Body: "b1"}},
		Abstract: &Abstract{Text: "a", Body: "b"},
		Editor:   &Editor{Name: "ed", Body: "b"},
	}
	require.NoError(t, db.Theses.Insert(t.Context(), e))

	return e.ID
}

// partly is a way to load related rows that are not tracked.
type partly[T any] map[string]func(q *ant.Query[T]) *ant.Query[T]

func remarksPartly() partly[Remark] {
	return partly[Remark]{
		"Omit": func(q *ant.Query[Remark]) *ant.Query[Remark] {
			return q.OrderBy(&Remarks.ID).Omit(&Remarks.Body)
		},
		"Column": func(q *ant.Query[Remark]) *ant.Query[Remark] {
			return q.OrderBy(&Remarks.ID).Column(&Remarks.ID).Column(&Remarks.Text)
		},
		"NoTracking": func(q *ant.Query[Remark]) *ant.Query[Remark] {
			return q.OrderBy(&Remarks.ID).NoTracking()
		},
	}
}

// A row taken out of a relation is let go of whatever of it was loaded: the tracked
// parent's slice says so. It was left alone, and SaveChanges returned nil (#837).
func TestConformanceRowCutFromAPartlyLoadedRelation(t *testing.T) {
	withTheses(t, func(t *testing.T, root *ThesisDB) {
		ctx := t.Context()

		for name, shape := range remarksPartly() {
			t.Run(name, func(t *testing.T) {
				id := newThesis(t, root)
				s := ant.Session(root)

				e, err := s.Theses.Include(&Theses.Remarks, shape).Find(ctx, id)
				require.NoError(t, err)

				clean, err := s.HasChanges(ctx)
				require.NoError(t, err)
				require.False(t, clean)

				cut := e.Remarks[1].ID
				e.Remarks = e.Remarks[:1]

				changed, err := s.HasChanges(ctx)
				require.NoError(t, err)
				require.True(t, changed)

				var seen []string

				require.NoError(t, s.SaveChanges(context.WithValue(ctx, remarksKey{}, &seen)))
				require.Equal(t, []string{"r1 b1"}, seen, "the hook is given the whole row")

				left, err := root.Remarks.Where(ant.Eq(&Remarks.ThesisID, id)).All(ctx)
				require.NoError(t, err)
				require.Len(t, left, 1)
				require.NotEqual(t, cut, left[0].ID)
				require.Equal(t, "b0", left[0].Body)

				changed, err = s.HasChanges(ctx)
				require.NoError(t, err)
				require.False(t, changed)
			})
		}

		t.Run("unlinked where the key is nullable", func(t *testing.T) {
			id := newThesis(t, root)
			s := ant.Session(root)

			e, err := s.Theses.Include(&Theses.Cites, func(q *ant.Query[Cite]) *ant.Query[Cite] {
				return q.OrderBy(&Cites.ID).Omit(&Cites.Body)
			}).Find(ctx, id)
			require.NoError(t, err)

			cut := e.Cites[0].ID
			e.Cites = e.Cites[1:]

			require.NoError(t, s.SaveChanges(ctx))

			c, err := root.Cites.Find(ctx, cut)
			require.NoError(t, err)
			require.Nil(t, c.ThesisID)
			require.Equal(t, "b0", c.Body)
			require.Equal(t, int64(2), c.Version)
		})

		t.Run("a key of two columns", func(t *testing.T) {
			id := newThesis(t, root)
			s := ant.Session(root)

			e, err := s.Theses.Include(&Theses.Pages, func(q *ant.Query[ThesisPage]) *ant.Query[ThesisPage] {
				return q.OrderBy(&ThesisPages.Number).Omit(&ThesisPages.Body)
			}).
				Find(ctx, id)
			require.NoError(t, err)

			e.Title = "new"

			require.NoError(t, s.SaveChanges(ctx), "the rows it holds are no new ones")

			e.Pages[0].Body = "lost"
			e.Title = "newer"

			require.ErrorIs(t, s.SaveChanges(ctx), ant.ErrNotTracked)

			e.Pages[0].Body = ""
			e.Pages = e.Pages[:1]

			require.NoError(t, s.SaveChanges(ctx))

			left, err := root.Pages.Where(ant.Eq(&ThesisPages.ThesisID, id)).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []*ThesisPage{{ThesisID: id, Number: 1, Body: "p1"}}, left)
		})

		t.Run("a has-one, a parent and a link", func(t *testing.T) {
			id := newThesis(t, root)
			s := ant.Session(root)

			e, err := s.Theses.
				IncludeOne(&Theses.Abstract, func(q *ant.Query[Abstract]) *ant.Query[Abstract] {
					return q.Omit(&Abstracts.Body)
				}).
				IncludeOne(&Theses.Editor, func(q *ant.Query[Editor]) *ant.Query[Editor] {
					return q.Omit(&Editors.Body)
				}).
				Include(&Theses.Topics, func(q *ant.Query[ThesisTopic]) *ant.Query[ThesisTopic] {
					return q.OrderBy(&ThesisTopics.Name).Omit(&ThesisTopics.Body)
				}).
				Find(ctx, id)
			require.NoError(t, err)
			require.NotNil(t, e.Abstract)

			abstract := e.Abstract.ID
			e.Abstract, e.Editor, e.Topics = nil, nil, e.Topics[:1]

			require.NoError(t, s.SaveChanges(ctx))

			_, err = root.Abstracts.Find(ctx, abstract)
			require.ErrorIs(t, err, ant.ErrNotFound)

			e, err = root.Theses.Include(&Theses.Topics).Find(ctx, id)
			require.NoError(t, err)
			require.Nil(t, e.EditorID)
			require.Len(t, e.Topics, 1)
			require.Equal(t, "t0", e.Topics[0].Name)

			topics, err := root.Topics.Count(ctx)
			require.NoError(t, err)
			require.GreaterOrEqual(t, topics, int64(2), "a target stays")
		})

		t.Run("a has-one replaced", func(t *testing.T) {
			id := newThesis(t, root)
			s := ant.Session(root)

			e, err := s.Theses.
				IncludeOne(&Theses.Abstract, func(q *ant.Query[Abstract]) *ant.Query[Abstract] {
					return q.NoTracking()
				}).
				Find(ctx, id)
			require.NoError(t, err)

			e.Abstract = &Abstract{Text: "second"}

			require.NoError(t, s.SaveChanges(ctx))

			left, err := root.Abstracts.Where(ant.Eq(&Abstracts.ThesisID, id)).All(ctx)
			require.NoError(t, err)
			require.Len(t, left, 1)
			require.Equal(t, "second", left[0].Text)
		})

		t.Run("below a relation loaded whole", func(t *testing.T) {
			id := newThesis(t, root)
			s := ant.Session(root)

			e, err := s.Theses.Include(&Theses.Remarks, func(q *ant.Query[Remark]) *ant.Query[Remark] {
				return q.OrderBy(&Remarks.ID).
					Include(&Remarks.Replies, func(q *ant.Query[RemarkReply]) *ant.Query[RemarkReply] {
						return q.OrderBy(&Replies.ID).Omit(&Replies.Body)
					})
			}).
				Find(ctx, id)
			require.NoError(t, err)

			e.Remarks[0].Replies = e.Remarks[0].Replies[:1]

			require.NoError(t, s.SaveChanges(ctx))

			left, err := root.Replies.Where(ant.Eq(&Replies.RemarkID, e.Remarks[0].ID)).All(ctx)
			require.NoError(t, err)
			require.Len(t, left, 1)
		})
	})
}

// A row that is no longer the parent's to let go of stays.
func TestConformanceRowCutFromAPartlyLoadedRelationStays(t *testing.T) {
	withTheses(t, func(t *testing.T, root *ThesisDB) {
		ctx := t.Context()
		omit := remarksPartly()["Omit"]

		for name, c := range map[string]struct {
			before func(t *testing.T, s *ThesisDB, e *Thesis)
			left   int64
		}{
			"detached": {
				func(t *testing.T, s *ThesisDB, e *Thesis) {
					require.NoError(t, ant.Detach(ctx, s, &e.Remarks[1]))
				},
				2,
			},
			"moved by another session": {
				func(t *testing.T, _ *ThesisDB, e *Thesis) {
					other := newThesis(t, root)
					_, err := root.Remarks.Where(ant.Eq(&Remarks.ID, e.Remarks[1].ID)).
						Update(ctx, ant.Set(&Remarks.ThesisID, other))
					require.NoError(t, err)
				},
				1,
			},
			"deleted by another session": {
				func(t *testing.T, _ *ThesisDB, e *Thesis) {
					require.NoError(t, root.Remarks.DeleteByID(ctx, e.Remarks[1].ID))
				},
				1,
			},
			"removed by hand": {
				func(t *testing.T, s *ThesisDB, e *Thesis) {
					require.NoError(t, ant.Remove(ctx, s, &e.Remarks[1]))
					require.NoError(t, s.SaveChanges(ctx))
				},
				1,
			},
		} {
			t.Run(name, func(t *testing.T) {
				id := newThesis(t, root)
				s := ant.Session(root)

				e, err := s.Theses.Include(&Theses.Remarks, omit).Find(ctx, id)
				require.NoError(t, err)

				cut := e.Remarks[1].ID

				c.before(t, s, e)

				e.Remarks = e.Remarks[:1]

				require.NoError(t, s.SaveChanges(ctx))

				left, err := root.Remarks.Where(ant.Eq(&Remarks.ThesisID, id)).Count(ctx)
				require.NoError(t, err)
				require.Equal(t, c.left, left)

				if name == "moved by another session" {
					_, err := root.Remarks.Find(ctx, cut)
					require.NoError(t, err)
				}

				changed, err := s.HasChanges(ctx)
				require.NoError(t, err)
				require.False(t, changed)
			})
		}

		t.Run("moved to another thesis in the same save", func(t *testing.T) {
			from, to := newThesis(t, root), newThesis(t, root)
			s := ant.Session(root)

			theses, err := s.Theses.Include(&Theses.Remarks, omit).
				Where(ant.In(&Theses.ID, from, to)).
				OrderBy(&Theses.ID).
				All(ctx)
			require.NoError(t, err)

			moved := Remark{ID: theses[0].Remarks[1].ID}
			theses[0].Remarks = theses[0].Remarks[:1]
			theses[1].Remarks = append(theses[1].Remarks, moved)

			require.NoError(t, s.SaveChanges(ctx))

			r, err := root.Remarks.Find(ctx, moved.ID)
			require.NoError(t, err)
			require.Equal(t, to, r.ThesisID)
			require.Equal(t, "b1", r.Body)
		})

		t.Run("a rollback takes the delete back", func(t *testing.T) {
			id := newThesis(t, root)
			s := ant.Session(root)

			e, err := s.Theses.Include(&Theses.Remarks, omit).Find(ctx, id)
			require.NoError(t, err)

			e.Remarks = e.Remarks[:1]

			require.ErrorIs(
				t,
				s.Tx(ctx, func(tx *ThesisDB) error {
					if err := tx.SaveChanges(ctx); err != nil {
						return err
					}

					return context.Canceled
				}),
				context.Canceled,
			)

			n, err := root.Remarks.Where(ant.Eq(&Remarks.ThesisID, id)).Count(ctx)
			require.NoError(t, err)
			require.Equal(t, int64(2), n)

			require.NoError(t, s.SaveChanges(ctx))

			n, err = root.Remarks.Where(ant.Eq(&Remarks.ThesisID, id)).Count(ctx)
			require.NoError(t, err)
			require.Equal(t, int64(1), n)
		})

		t.Run("loaded again in part, its columns are no edits", func(t *testing.T) {
			id := newThesis(t, root)
			s := ant.Session(root)

			e, err := s.Theses.Include(&Theses.Remarks).Find(ctx, id)
			require.NoError(t, err)

			again, err := s.Theses.Include(&Theses.Remarks, omit).Find(ctx, id)
			require.NoError(t, err)
			require.Same(t, e, again)

			e.Title = "new"

			require.NoError(t, s.SaveChanges(ctx))

			n, err := root.Remarks.
				Where(ant.Eq(&Remarks.ThesisID, id), ant.Eq(&Remarks.Body, "")).
				Count(ctx)
			require.NoError(t, err)
			require.Zero(t, n)
		})
	})
}

// A row that the context tracks, and that an include loads with some of its columns as
// well, keeps the others: the struct with the missing ones doesn't stand for the row.
func TestConformanceTrackedRowNextToAPartlyLoadedOne(t *testing.T) {
	withTheses(t, func(t *testing.T, root *ThesisDB) {
		omit := func(q *ant.Query[Abstract]) *ant.Query[Abstract] { return q.Omit(&Abstracts.Body) }

		partly := func(t *testing.T, s *ThesisDB, id int64) *Thesis {
			t.Helper()

			e, err := s.Theses.IncludeOne(&Theses.Abstract, omit).Find(t.Context(), id)
			require.NoError(t, err)

			return e
		}

		stored := func(t *testing.T, id int64) *Abstract {
			t.Helper()

			a, err := root.Abstracts.Where(ant.Eq(&Abstracts.ThesisID, id)).Single(t.Context())
			require.NoError(t, err)

			return a
		}

		for name, load := range map[string]func(*testing.T, *ThesisDB, int64, int64) (*Thesis, *Abstract){
			"found before": func(t *testing.T, s *ThesisDB, id, abstract int64) (*Thesis, *Abstract) {
				a, err := s.Abstracts.Find(t.Context(), abstract)
				require.NoError(t, err)

				return partly(t, s, id), a
			},
			"found after": func(t *testing.T, s *ThesisDB, id, abstract int64) (*Thesis, *Abstract) {
				e := partly(t, s, id)

				a, err := s.Abstracts.Find(t.Context(), abstract)
				require.NoError(t, err)

				return e, a
			},
			"included whole before": func(t *testing.T, s *ThesisDB, id, _ int64) (*Thesis, *Abstract) {
				e, err := s.Theses.IncludeOne(&Theses.Abstract).Find(t.Context(), id)
				require.NoError(t, err)

				a := e.Abstract

				return partly(t, s, id), a
			},
		} {
			t.Run(name, func(t *testing.T) {
				ctx := t.Context()
				id := newThesis(t, root)
				s := ant.Session(root)
				e, a := load(t, s, id, stored(t, id).ID)

				e.Title = "x"

				require.NoError(t, s.SaveChanges(ctx))
				require.Equal(t, "b", stored(t, id).Body)

				// An edit of the tracked instance leaves the other struct with a value that
				// the row has no longer. That is refused, and saved once the struct is out
				// of the way or has the value too.
				a.Text = "edited"

				require.ErrorIs(t, s.SaveChanges(ctx), ant.ErrNotTracked)

				e.Abstract.Text = a.Text

				require.NoError(t, s.SaveChanges(ctx))

				got := stored(t, id)
				require.Equal(t, "edited", got.Text)
				require.Equal(t, "b", got.Body)

				// Moved to another parent, the row keeps its columns too.
				other := &Thesis{Title: "other"}
				require.NoError(t, s.Theses.Insert(ctx, other))

				other.Abstract, e.Abstract = e.Abstract, nil

				require.NoError(t, s.SaveChanges(ctx))

				got = stored(t, other.ID)
				require.Equal(t, "edited", got.Text)
				require.Equal(t, "b", got.Body)

				// Taken out, it goes.
				other.Abstract = nil

				require.NoError(t, s.SaveChanges(ctx))

				n, err := root.Abstracts.Where(ant.Eq(&Abstracts.ID, got.ID)).Count(ctx)
				require.NoError(t, err)
				require.Zero(t, n)
			})
		}
	})
}
