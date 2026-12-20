package relations

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Joins chain up to four models. Each step can follow a relation of any model
// already in the query.
type Comment struct {
	ID      int64
	EntryID int64
	Text    string
	Entry   *Entry
	Likes   []Like
}

type Entry struct {
	ID       int64
	WriterID int64
	Title    string
	Writer   *Writer
}

type Writer struct {
	ID   int64
	Name string
}

type Like struct {
	ID        int64
	CommentID int64
	Who       string
}

type ForumDB struct {
	ant.Context
	Comments ant.Table[Comment]
	Entries  ant.Table[Entry]
	Writers  ant.Table[Writer]
	Likes    ant.Table[Like]
}

var (
	Comments = ant.Fields[Comment]()
	Entries  = ant.Fields[Entry]()
	Writers  = ant.Fields[Writer]()
	Likes    = ant.Fields[Like]()
)

func TestMultiJoin(t *testing.T) {
	ddl := `
		CREATE TABLE writers (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL);
		CREATE TABLE entries (id BIGSERIAL PRIMARY KEY, writer_id BIGINT NOT NULL REFERENCES writers, title TEXT NOT NULL);
		CREATE TABLE comments (id BIGSERIAL PRIMARY KEY, entry_id BIGINT NOT NULL REFERENCES entries, text TEXT NOT NULL);
		CREATE TABLE likes (id BIGSERIAL PRIMARY KEY, comment_id BIGINT NOT NULL REFERENCES comments, who TEXT NOT NULL)`
	fixture.RunWith(t, ddl, func(t *testing.T, db *ForumDB) {
		ctx := t.Context()
		writer := &Writer{Name: "Ann"}
		require.NoError(t, db.Writers.Insert(ctx, writer))
		entry := &Entry{WriterID: writer.ID, Title: "Go"}
		require.NoError(t, db.Entries.Insert(ctx, entry))

		liked, quiet := &Comment{
			EntryID: entry.ID,
			Text:    "Nice",
		}, &Comment{
			EntryID: entry.ID,
			Text:    "Hm",
		}
		require.NoError(t, db.Comments.Insert(ctx, liked, quiet))
		require.NoError(t, db.Likes.Insert(ctx, &Like{CommentID: liked.ID, Who: "Bob"}))

		t.Run("three models", func(t *testing.T) {
			got, err := db.Comments.Join(&Comments.Entry).Join(&Entries.Writer).
				Where(ant.Eq(&Writers.Name, "Ann"), ant.Eq(&Comments.Text, "Nice")).
				Select(func(c *Comment, e *Entry, w *Writer) string {
					return w.Name + "/" + e.Title + "/" + c.Text
				}).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Ann/Go/Nice"}, got)
		})

		t.Run("four models, with a left join", func(t *testing.T) {
			got, err := db.Comments.Join(&Comments.Entry).
				Join(&Entries.Writer).
				LeftJoinMany(&Comments.Likes).
				OrderBy(&Comments.Text).
				Select(func(c *Comment, e *Entry, w *Writer, l *Like) string {
					if l == nil {
						return c.Text + ": none"
					}

					return c.Text + ": " + l.Who
				}).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Hm: none", "Nice: Bob"}, got)
		})

		t.Run("a relation of a model outside the query", func(t *testing.T) {
			//antvet:ignore another model's field, on purpose: the test checks the error
			_, err := db.Comments.Join(&Entries.Writer).
				Select(func(c *Comment, w *Writer) string { return "" }).All(ctx)
			require.ErrorIs(t, err, ant.ErrWrongModel)
			require.ErrorContains(t, err, "Entry.Writer in a query of Comment")
		})
	})
}

// Every step of a chain of three or four models has the kinds of join, and the
// ordering, paging and grouping, that a join of two has.
func TestMultiJoinSteps(t *testing.T) {
	ddl := `
		CREATE TABLE writers (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL);
		CREATE TABLE entries (id BIGSERIAL PRIMARY KEY, writer_id BIGINT NOT NULL REFERENCES writers, title TEXT NOT NULL);
		CREATE TABLE comments (id BIGSERIAL PRIMARY KEY, entry_id BIGINT NOT NULL REFERENCES entries, text TEXT NOT NULL);
		CREATE TABLE likes (id BIGSERIAL PRIMARY KEY, comment_id BIGINT NOT NULL REFERENCES comments, who TEXT NOT NULL)`
	fixture.RunWith(t, ddl, func(t *testing.T, db *ForumDB) {
		ctx := t.Context()
		ann, bob := &Writer{Name: "Ann"}, &Writer{Name: "Bob"}
		require.NoError(t, db.Writers.Insert(ctx, ann, bob))

		first, second := &Entry{
			WriterID: ann.ID,
			Title:    "Go",
		}, &Entry{
			WriterID: bob.ID,
			Title:    "SQL",
		}
		require.NoError(t, db.Entries.Insert(ctx, first, second))

		a := &Comment{EntryID: first.ID, Text: "a"}
		b := &Comment{EntryID: first.ID, Text: "b"}
		c := &Comment{EntryID: second.ID, Text: "c"}
		require.NoError(t, db.Comments.Insert(ctx, a, b, c))

		require.NoError(t, db.Likes.Insert(
			ctx,
			&Like{CommentID: a.ID, Who: "x"},
			&Like{CommentID: a.ID, Who: "y"},
			&Like{CommentID: c.ID, Who: "x"},
		))

		// The rows of three and of four models, with - for a side that has none.
		three := func(c *Comment, e *Entry, w *Writer) string {
			if w == nil {
				return c.Text + e.Title + "-"
			}

			return c.Text + e.Title + w.Name
		}

		four := func(c *Comment, e *Entry, w *Writer, l *Like) string {
			if l == nil {
				return three(c, e, w) + "-"
			}

			return three(c, e, w) + l.Who
		}

		entries := db.Comments.Join(&Comments.Entry)
		writers := entries.Join(&Entries.Writer).OrderBy(&Comments.Text)
		likes := writers.LeftJoinMany(&Comments.Likes)

		isWriter := ant.EqCol(&Writers.ID, &Entries.WriterID)
		isLike := ant.EqCol(&Likes.CommentID, &Comments.ID)
		isAnn := ant.Eq(&Writers.Name, "Ann")

		for _, tt := range []struct {
			name string
			q    interface {
				All(ctx context.Context) ([]string, error)
			}
			want []string
		}{
			{
				"a left join to a third model",
				entries.LeftJoin(&Entries.Writer).OrderBy(&Comments.Text).Select(three),
				[]string{"aGoAnn", "bGoAnn", "cSQLBob"},
			},
			{
				"a join to many as the third",
				entries.JoinMany(&Comments.Likes).
					Order(ant.Col(&Likes.Who).Asc(), ant.Col(&Comments.Text).Asc()).
					Select(func(c *Comment, e *Entry, l *Like) string { return c.Text + l.Who }),
				[]string{"ax", "cx", "ay"},
			},
			{
				"a left join to many as the third",
				entries.LeftJoinMany(&Comments.Likes).
					Where(ant.Eq(&Comments.Text, "b")).
					Select(func(c *Comment, e *Entry, l *Like) string {
						if l == nil {
							return c.Text + "-"
						}

						return c.Text + l.Who
					}),
				[]string{"b-"},
			},
			{
				"a third model on a condition",
				entries.JoinOn[Writer](isWriter, isAnn).OrderBy(&Comments.Text).Select(three),
				[]string{"aGoAnn", "bGoAnn"},
			},
			{
				"a third model on a condition, or none",
				entries.LeftJoinOn[Writer](isWriter, isAnn).OrderBy(&Comments.Text).Select(three),
				[]string{"aGoAnn", "bGoAnn", "cSQL-"},
			},
			{
				"descending, skipping one",
				entries.Join(&Entries.Writer).OrderByDesc(&Comments.Text).Limit(5).Offset(1).Select(three),
				[]string{"bGoAnn", "aGoAnn"},
			},
			{
				"Order replaces the order there was",
				writers.Order(ant.Col(&Entries.Title).Desc(), ant.Col(&Comments.Text).Desc()).Select(three),
				[]string{"cSQLBob", "bGoAnn", "aGoAnn"},
			},
			{
				"a left join to a fourth model",
				entries.JoinMany(&Comments.Likes).
					LeftJoin(&Entries.Writer).
					Order(ant.Col(&Comments.Text).Asc(), ant.Col(&Likes.Who).Desc()).
					Select(func(c *Comment, e *Entry, l *Like, w *Writer) string {
						return c.Text + l.Who + w.Name
					}),
				[]string{"ayAnn", "axAnn", "cxBob"},
			},
			{
				"a fourth model on a condition",
				writers.JoinOn[Like](isLike, ant.Eq(&Likes.Who, "x")).Select(four),
				[]string{"aGoAnnx", "cSQLBobx"},
			},
			{
				"a fourth model on a condition, or none",
				writers.LeftJoinOn[Like](isLike, ant.Eq(&Likes.Who, "y")).Select(four),
				[]string{"aGoAnny", "bGoAnn-", "cSQLBob-"},
			},
			{
				"a page of four models",
				likes.Where(ant.IsNotNull(&Likes.ID)).
					Order(ant.Col(&Comments.Text).Asc(), ant.Col(&Likes.Who).Asc()).
					Limit(1).
					Offset(1).
					Select(four),
				[]string{"aGoAnny"},
			},
			{
				"four models ordered by one column, each way",
				likes.Where(ant.Eq(&Comments.Text, "a")).OrderByDesc(&Likes.Who).Limit(1).Select(four),
				[]string{"aGoAnny"},
			},
		} {
			t.Run(tt.name, func(t *testing.T) {
				got, err := tt.q.All(ctx)
				require.NoError(t, err)
				require.Equal(t, tt.want, got)
			})
		}

		t.Run("grouped and distinct", func(t *testing.T) {
			type Tally struct {
				Name string
				N    int64
			}

			T := ant.Fields[Tally]()

			tally := func(g *ant.Grouped) []Tally {
				rows, err := ant.Project[Tally](
					g,
					ant.Into(&T.Name, &Writers.Name),
					ant.IntoExpr(&T.N, ant.Count()),
				).All(ctx)
				require.NoError(t, err)

				return rows
			}

			plain := entries.Join(&Entries.Writer)
			wide := plain.JoinMany(&Comments.Likes)

			require.ElementsMatch(
				t,
				[]Tally{{"Ann", 2}, {"Bob", 1}},
				tally(plain.GroupBy(&Writers.Name)),
			)

			require.ElementsMatch(
				t,
				[]Tally{{"Ann", 2}, {"Bob", 1}},
				tally(plain.GroupByExpr(ant.Col(&Writers.Name))),
			)

			require.ElementsMatch(
				t,
				[]Tally{{"Ann", 2}, {"Bob", 1}},
				tally(wide.GroupBy(&Writers.Name)),
			)

			require.ElementsMatch(
				t,
				[]Tally{{"Ann", 2}, {"Bob", 1}},
				tally(wide.GroupByExpr(ant.Col(&Writers.Name))),
			)

			name := ant.Into(&T.Name, &Writers.Name)

			once, err := ant.Project[Tally](plain.Distinct(), name).All(ctx)
			require.NoError(t, err)
			require.Len(t, once, 2)

			once, err = ant.Project[Tally](wide.Distinct(), name).All(ctx)
			require.NoError(t, err)
			require.Len(t, once, 2)
		})
	})
}
