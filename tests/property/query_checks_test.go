package property

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

var topicNames = []string{"art", "bio", "cars"}

// fill puts random rows into empty tables, and returns them as Go has them.
func fill(ctx context.Context, r *rand.Rand, db *QueryDB) (*shelf, error) {
	for _, table := range []string{"book_topics", "books", "writers", "topics"} {
		if _, err := db.DB().ExecContext(ctx, "DELETE FROM "+table); err != nil {
			return nil, err
		}
	}

	s := &shelf{}

	for _, name := range topicNames {
		s.topics = append(s.topics, &Topic{Name: name})
	}

	if err := db.Topics.Insert(ctx, s.topics...); err != nil {
		return nil, err
	}

	maybe := func(n int64) *int64 {
		if r.IntN(3) == 0 {
			return nil
		}

		return &n
	}

	for i := range 3 + r.IntN(8) {
		w := &Writer{
			Name:   string(rune('a'+i%5)) + string(rune('a'+i/5)),
			Age:    maybe(r.Int64N(5) - 1),
			Score:  float64(r.IntN(24)-12) / 4,
			Active: r.IntN(2) == 0,
			Born:   born.AddDate(-r.IntN(2)*60, 0, 0),
		}

		if r.IntN(3) > 0 {
			nick := []string{"", "a", "b", "ab"}[r.IntN(4)]
			w.Nick = &nick
		}

		s.writers = append(s.writers, w)
	}

	if err := db.Writers.Insert(ctx, s.writers...); err != nil {
		return nil, err
	}

	for range r.IntN(25) {
		b := &Book{
			WriterID: s.writers[r.IntN(len(s.writers))].ID,
			Title: titleParts[r.IntN(len(titleParts))] +
				titleParts[r.IntN(len(titleParts))],
			Pages: r.Int64N(4),
			Price: maybe([]int64{0, 1, 2, 1<<53 + 1}[r.IntN(4)]),
		}

		if r.IntN(3) > 0 {
			b.EditorID = &s.writers[r.IntN(len(s.writers))].ID
		}

		for _, t := range s.topics {
			if r.IntN(3) == 0 {
				b.Topics = append(b.Topics, *t)
			}
		}

		s.books = append(s.books, b)
	}

	if err := db.Books.Insert(ctx, s.books...); err != nil {
		return nil, err
	}

	for _, b := range s.books {
		if r.IntN(5) > 0 {
			continue
		}

		if _, err := db.Books.Where(ant.Eq(&Books.ID, b.ID)).Delete(ctx); err != nil {
			return nil, err
		}

		b.DeletedAt = ant.DeletedAt{Valid: true}
	}

	for _, b := range s.books {
		if r.IntN(2) == 0 {
			continue
		}

		b.PartOf = &s.books[r.IntN(len(s.books))].ID

		if _, err := db.Books.WithDeleted().
			Where(ant.Eq(&Books.ID, b.ID)).
			Update(ctx, ant.Set(&Books.PartOf, b.PartOf)); err != nil {
			return nil, err
		}
	}

	return s, nil
}

// check is one question about writers or books, asked with a condition that is
// cut down if the answers differ.
type check interface {
	run() error
	cutDown(err error) error
}

type checkOf[T any] struct {
	name string
	p    *pred[T]
	// answers gives what the database says, and what Go does.
	answers func(p *pred[T]) (got, want string, err error)
}

func (c checkOf[T]) run() error {
	got, want, err := c.answers(c.p)

	switch {
	case err != nil:
		return fmt.Errorf("%s where %s: %w", c.name, c.p, err)
	case got != want:
		return fmt.Errorf("%s where %s:\ngot\n%s\nwant\n%s", c.name, c.p, got, want)
	}

	return nil
}

func (c checkOf[T]) cutDown(err error) error {
	for again := true; again; {
		again = false

		for _, p := range c.p.simpler() {
			if e := (checkOf[T]{c.name, p, c.answers}).run(); e != nil {
				c.p, err, again = p, e, true

				break
			}
		}
	}

	return err
}

// source is what the same questions are asked about on each model.
type source[T any] struct {
	table     *ant.Table[T]
	rows      func() []*T
	where     func() *pred[T]
	order     func() sorting[T]
	row       func(*T) string
	sqlServer bool

	// recursive follows the relation of the model to itself, up or down, and reached
	// does the same to rows.
	recursive func(q *ant.Query[T], up bool) *ant.Query[T]
	reached   func(from []*T, up bool) []*T
}

// window takes the rows from offset on, limit of them at most.
func window[T any](list []*T, offset, limit int) []*T {
	list = list[min(offset, len(list)):]

	return list[:min(limit, len(list))]
}

// ask makes one random question that every model can answer.
func ask[T any](ctx context.Context, r *rand.Rand, src source[T]) check {
	o := src.order()

	// match gives the rows that p leaves, in order.
	match := func(p *pred[T]) []*T {
		out := filter(src.rows(), p.matches)
		slices.SortFunc(out, o.compare)

		return out
	}

	query := func(p *pred[T]) *ant.Query[T] {
		return src.table.Where(p.sql()).Order(o.terms...).NoTracking()
	}

	limit, offset, size := r.IntN(6)+1, r.IntN(5), r.IntN(4)+1
	c := checkOf[T]{p: src.where()}

	switch r.IntN(8) {
	case 0:
		c.name = "all ordered by " + o.text

		c.answers = func(p *pred[T]) (string, string, error) {
			got, err := query(p).All(ctx)

			return rows(got, src.row), rows(match(p), src.row), err
		}
	case 1:
		c.name = fmt.Sprintf("limit %d offset %d ordered by %s", limit, offset, o.text)

		c.answers = func(p *pred[T]) (string, string, error) {
			got, err := query(p).Limit(limit).Offset(offset).All(ctx)

			return rows(got, src.row), rows(window(match(p), offset, limit), src.row), err
		}
	case 2:
		c.name = "count, exists and first"

		c.answers = func(p *pred[T]) (string, string, error) {
			want := match(p)

			n, err := src.table.Where(p.sql()).Count(ctx)
			if err != nil {
				return "", "", err
			}

			some, err := src.table.Where(p.sql()).Exists(ctx)
			if err != nil {
				return "", "", err
			}

			var first []*T

			switch one, err := query(p).First(ctx); {
			case err == nil:
				first = append(first, one)
			case !errors.Is(err, ant.ErrNotFound):
				return "", "", err
			}

			return fmt.Sprintln(n, some, rows(first, src.row)),
				fmt.Sprintln(len(want), len(want) > 0, rows(window(want, 0, 1), src.row)),
				nil
		}
	case 3:
		c.name = fmt.Sprintf("page %d of %d ordered by %s", offset+1, size, o.text)

		c.answers = func(p *pred[T]) (string, string, error) {
			page, err := query(p).Page(ctx, offset+1, size)
			if err != nil {
				return "", "", err
			}

			want := match(p)

			return fmt.Sprintln(page.Total, rows(page.Items, src.row)),
				fmt.Sprintln(len(want), rows(window(want, offset*size, size), src.row)),
				nil
		}
	case 4:
		c.name = fmt.Sprintf("every page of %d after another ordered by %s", size, o.text)

		c.answers = func(p *pred[T]) (string, string, error) {
			var (
				got    []*T
				cursor string
			)

			for range len(src.rows()) + 2 {
				page, err := query(p).After(ctx, cursor, size)
				if err != nil {
					return "", "", err
				}

				got = append(got, page.Items...)

				if cursor = page.Next; cursor == "" {
					break
				}
			}

			return rows(got, src.row), rows(match(p), src.row), nil
		}
	case 5:
		q := src.where()

		c.name = fmt.Sprintf("union, intersect and except with %s", q)

		c.answers = func(p *pred[T]) (string, string, error) {
			var got, want []string

			for _, op := range []struct {
				name string
				join func(a, b *ant.Query[T]) *ant.Query[T]
				keep func(a, b bool) bool
			}{
				{"union", (*ant.Query[T]).Union[ant.Query[T]], func(a, b bool) bool {
					return a || b
				}},
				{"intersect", (*ant.Query[T]).Intersect[ant.Query[T]], func(a, b bool) bool {
					return a && b
				}},
				{"except", (*ant.Query[T]).Except[ant.Query[T]], func(a, b bool) bool {
					return a && !b
				}},
			} {
				list, err := op.join(src.table.Where(p.sql()), src.table.Where(q.sql())).
					Order(o.terms...).
					NoTracking().
					All(ctx)
				if err != nil {
					return "", "", fmt.Errorf("%s: %w", op.name, err)
				}

				expected := filter(src.rows(), func(row *T) bool {
					return op.keep(p.matches(row), q.matches(row))
				})
				slices.SortFunc(expected, o.compare)

				got = append(got, op.name, rows(list, src.row))
				want = append(want, op.name, rows(expected, src.row))
			}

			return strings.Join(got, "\n"), strings.Join(want, "\n"), nil
		}
	case 6:
		c.name = fmt.Sprintf("chunks of %d ordered by %s, and each", size, o.text)

		c.answers = func(p *pred[T]) (string, string, error) {
			var got []*T

			err := query(p).Chunk(ctx, size, func(list []*T) error {
				got = append(got, list...)

				return nil
			})
			if err != nil {
				return "", "", err
			}

			for row, err := range query(p).Each(ctx) {
				if err != nil {
					return "", "", err
				}

				got = append(got, &row)
			}

			want := match(p)

			return rows(got, src.row), rows(append(slices.Clone(want), want...), src.row), nil
		}
	default:
		q := src.where()

		c.name = fmt.Sprintf(
			"limit %d of a subquery ordered by %s, and of those %s",
			limit,
			o.text,
			q,
		)

		c.answers = func(p *pred[T]) (string, string, error) {
			got, err := src.table.Where(q.sql()).
				From(src.table.Where(p.sql()).Order(o.terms...).Limit(limit)).
				Order(o.terms...).
				NoTracking().
				All(ctx)

			return rows(
					got,
					src.row,
				), rows(
					filter(window(match(p), 0, limit), q.matches),
					src.row,
				), err
		}
	}

	return c
}

// total is what a group of books adds up to.
type total struct {
	Pages  int64
	Books  int64
	Priced int64
}

var totals = ant.Fields[total]()

// askBooks makes a question about books and their relations.
func (a *asker) askBooks(ctx context.Context) check {
	key := a.bookKey()
	o := order(a.r, a.bookColumns(), key)
	c := checkOf[Book]{p: a.book(2, 2)}

	match := func(p *pred[Book]) []*Book {
		out := filter(a.s.shown(), p.matches)
		slices.SortFunc(out, o.compare)

		return out
	}

	switch a.r.IntN(5) {
	case 0:
		c.name = "books with their editor and topics, ordered by " + o.text

		c.answers = func(p *pred[Book]) (string, string, error) {
			full := func(b *Book, editor *Writer) string {
				out := b.row() + " ["

				for _, t := range b.Topics {
					out += t.Name + " "
				}

				if editor != nil {
					out += "] " + editor.row()
				}

				return out
			}

			got, err := a.db.Books.
				Include(&Books.Topics, func(q *ant.Query[Topic]) *ant.Query[Topic] {
					return q.OrderBy(&Topics.Name)
				}).
				IncludeOne(&Books.Editor).
				Where(p.sql()).
				Order(o.terms...).
				NoTracking().
				All(ctx)

			return rows(got, func(b *Book) string { return full(b, b.Editor) }),
				rows(match(p), func(b *Book) string { return full(b, a.s.writer(b.EditorID)) }),
				err
		}
	case 1:
		c.name = "sums"

		c.answers = func(p *pred[Book]) (string, string, error) {
			q := func() *ant.Query[Book] { return a.db.Books.Where(p.sql()) }

			var (
				pages, priced int64
				sum, low      *int64
				high          int64
			)

			want := match(p)

			for _, b := range want {
				pages += b.Pages
				high = max(high, b.Pages)

				if b.Price == nil {
					continue
				}

				priced++

				if sum == nil {
					sum, low = new(int64), new(*b.Price)
				}

				*sum += *b.Price
				*low = min(*low, *b.Price)
			}

			gotPages, err1 := ant.SumOf(ctx, q(), &Books.Pages)
			gotPriced, err2 := ant.CountOf(ctx, q(), &Books.Price)
			gotSum, err3 := ant.SumOf(ctx, q(), &Books.Price)
			gotLow, err4 := ant.MinOf(ctx, q(), &Books.Price)
			gotHigh, err5 := ant.MaxOf(ctx, q(), &Books.Pages)
			average, err6 := ant.AvgOf(ctx, q(), &Books.Pages)

			exact := 0.0

			if len(want) > 0 {
				exact = float64(pages) / float64(len(want))
			}

			// MySQL gives an average four digits.
			if math.Abs(average-exact) < 0.001 {
				average = exact
			}

			return fmt.Sprintln(gotPages, gotPriced, show(gotSum), show(gotLow), gotHigh, average),
				fmt.Sprintln(pages, priced, show(sum), show(low), high, exact),
				errors.Join(err1, err2, err3, err4, err5, err6)
		}
	case 2:
		least := a.r.Int64N(3)

		c.name = fmt.Sprintf("groups of more than %d by pages", least)

		c.answers = func(p *pred[Book]) (string, string, error) {
			got, err := ant.Project[total](
				a.db.Books.Where(p.sql()).
					GroupBy(&Books.Pages).
					Having(ant.Count().Gt(least)).
					Order(ant.Col(&Books.Pages).Desc()),
				ant.Into(&totals.Pages, &Books.Pages),
				ant.IntoExpr(&totals.Books, ant.Count()),
				ant.IntoExpr(&totals.Priced, ant.CountNonNull(&Books.Price)),
			).All(ctx)

			groups := map[int64]*total{}

			for _, b := range match(p) {
				g := groups[b.Pages]
				if g == nil {
					g = &total{Pages: b.Pages}
					groups[b.Pages] = g
				}

				g.Books++

				if b.Price != nil {
					g.Priced++
				}
			}

			var want []total

			for _, g := range groups {
				if g.Books > least {
					want = append(want, *g)
				}
			}

			slices.SortFunc(want, func(x, y total) int { return cmp.Compare(y.Pages, x.Pages) })

			return fmt.Sprintf("%+v", got), fmt.Sprintf("%+v", want), err
		}
	case 3:
		on := a.writer(1, 1)
		left := a.r.IntN(2) == 0

		c.name = fmt.Sprintf("join with the editors where %s, ordered by %s", on, o.text)

		if left {
			c.name = "left " + c.name
		}

		c.answers = func(p *pred[Book]) (string, string, error) {
			pair := func(b *Book, w *Writer) string {
				if w == nil {
					return b.row() + " -"
				}

				return b.row() + " " + w.row()
			}

			j := a.db.Books.Where(p.sql()).Join(&Books.Editor)

			if left {
				j = a.db.Books.Where(p.sql()).LeftJoin(&Books.Editor)
			}

			var want []string

			for _, b := range match(p) {
				w := a.s.writer(b.EditorID)

				switch {
				case left && w == nil:
					// The condition is about no row, which only IS NULL accepts, so a
					// left join is asked without one.
					want = append(want, pair(b, nil))
				case w != nil && (left || on.matches(w)):
					want = append(want, pair(b, w))
				}
			}

			if !left {
				j = j.Where(on.sql())
			}

			got, err := j.Order(o.terms...).
				Select(func(b *Book, w *Writer) string { return pair(b, w) }).
				All(ctx)

			return strings.Join(got, "\n"), strings.Join(want, "\n"), err
		}
	default:
		c.name = "books per topic"

		c.answers = func(p *pred[Book]) (string, string, error) {
			got, err := a.db.Books.Where(p.sql()).
				LeftJoinMany(&Books.Topics).
				Order(ant.Col(&Books.ID).Asc(), ant.Col(&Topics.Name).Asc()).
				Select(func(b *Book, t *Topic) string {
					if t == nil {
						return fmt.Sprint(b.ID, "")
					}

					return fmt.Sprint(b.ID, t.Name)
				}).
				All(ctx)

			list := filter(a.s.shown(), p.matches)
			slices.SortFunc(list, func(x, y *Book) int { return cmp.Compare(x.ID, y.ID) })

			var want []string

			for _, b := range list {
				if len(b.Topics) == 0 {
					want = append(want, fmt.Sprint(b.ID, ""))
				}

				for _, t := range b.Topics {
					want = append(want, fmt.Sprint(b.ID, t.Name))
				}
			}

			return strings.Join(got, "\n"), strings.Join(want, "\n"), err
		}
	}

	return c
}

// askWriters makes a question about writers and the books they have.
func (a *asker) askWriters(ctx context.Context) check {
	o := order(a.r, a.bookColumns(), a.bookKey())
	inner := a.book(2, 1)
	limit := a.r.IntN(4)

	c := checkOf[Writer]{p: a.writer(1, 1)}

	c.name = fmt.Sprintf("writers with books where %s ordered by %s", inner, o.text)

	if limit > 0 {
		c.name += fmt.Sprintf("limit %d", limit)
	}

	c.answers = func(p *pred[Writer]) (string, string, error) {
		got, err := a.db.Writers.
			Include(&Writers.Books, func(q *ant.Query[Book]) *ant.Query[Book] {
				q = q.Where(inner.sql()).Order(o.terms...)

				if limit > 0 {
					q = q.Limit(limit)
				}

				return q
			}).
			Where(p.sql()).
			OrderBy(&Writers.ID).
			NoTracking().
			All(ctx)

		var out, want []string

		for _, w := range got {
			out = append(out, w.row())

			for _, b := range w.Books {
				out = append(out, "  "+b.row())
			}
		}

		for _, w := range filter(a.s.writers, p.matches) {
			want = append(want, w.row())

			books := filter(a.s.booksOf(w), inner.matches)
			slices.SortFunc(books, o.compare)

			if limit > 0 {
				books = window(books, 0, limit)
			}

			for _, b := range books {
				want = append(want, "  "+b.row())
			}
		}

		return strings.Join(out, "\n"), strings.Join(want, "\n"), err
	}

	return c
}

var errUndo = errors.New("undo")

// change makes a write of many rows, which is undone once the tables were read.
func (a *asker) change(ctx context.Context) check {
	c := checkOf[Book]{p: a.book(2, 2)}
	n := a.r.Int64N(3) + 1
	price := a.r.Int64N(3)
	kind := a.r.IntN(7)

	c.name = []string{
		"set a price and count pages up",
		"delete",
		"delete for good",
		"clear the editor",
		"set the price to the pages",
		"set the pages to the writer, and the price to the pages there were",
		"set the pages to the number of parts with pages",
	}[kind]

	c.answers = func(p *pred[Book]) (got, want string, err error) {
		after := a.s.clone()
		changed := int64(0)

		for _, b := range after.books {
			if b.DeletedAt.Valid || !p.matches(b) {
				continue
			}

			changed++

			switch kind {
			case 0:
				b.Price = &price
				b.Pages += n
			case 1:
				b.DeletedAt.Valid = true
			case 2:
				b.ID = 0
			case 3:
				b.EditorID = nil
			case 4:
				b.Price = new(b.Pages)
			case 5:
				b.Price, b.Pages = new(b.Pages), b.WriterID
			case 6:
				b.Pages = 0

				for _, part := range a.s.partsOf(b) {
					if part.Pages > 0 {
						b.Pages++
					}
				}
			}
		}

		after.books = filter(after.books, func(b *Book) bool { return b.ID != 0 })

		err = a.db.Tx(ctx, func(tx *QueryDB) error {
			q := tx.Books.Where(p.sql()).AllRows()

			var (
				count int64
				err   error
			)

			switch kind {
			case 0:
				count, err = q.Update(ctx, ant.Set(&Books.Price, &price), ant.Inc(&Books.Pages, n))
			case 1:
				count, err = q.Delete(ctx)
			case 2:
				count, err = q.ForceDelete(ctx)
			case 3:
				count, err = q.Update(ctx, ant.Set(&Books.EditorID, nil))
			case 4:
				count, err = q.Update(ctx, ant.SetExpr(&Books.Price, ant.SQL[*int64]("pages")))
			case 5:
				count, err = q.Update(
					ctx,
					ant.SetExpr(&Books.Pages, ant.Col(&Books.WriterID)),
					ant.SetExpr(&Books.Price, ant.SQL[*int64]("pages")),
				)
			case 6:
				count, err = q.Update(
					ctx,
					ant.SetExpr(
						&Books.Pages,
						ant.CountRelated(&Books.Parts, ant.Gt(&Books.Pages, 0)),
					),
				)
			}

			if err != nil {
				return err
			}

			// MySQL and MariaDB count only the rows that a write changed.
			if kind >= 3 {
				count = changed
			}

			list, err := tx.Books.WithDeleted().OrderBy(&Books.ID).NoTracking().All(ctx)
			if err != nil {
				return err
			}

			slices.SortFunc(after.books, func(x, y *Book) int { return cmp.Compare(x.ID, y.ID) })

			got = fmt.Sprintln(count, rows(list, (*Book).row))
			want = fmt.Sprintln(changed, rows(after.books, (*Book).row))

			return errUndo
		})
		if errors.Is(err, errUndo) {
			err = nil
		}

		return got, want, err
	}

	return c
}

func (a *asker) bookKey() column[Book] {
	return plain("id", &Books.ID, func(b *Book) *int64 { return &b.ID }, cmp.Compare[int64], 0)
}

// ask makes a random question.
func (a *asker) ask(ctx context.Context) check {
	writers := source[Writer]{
		table: &a.db.Writers,
		rows:  func() []*Writer { return a.s.writers },
		where: func() *pred[Writer] { return a.writer(3, 2) },
		order: func() sorting[Writer] {
			columns := a.writerColumns()

			return order(a.r, columns[1:], columns[0])
		},
		row:       (*Writer).row,
		sqlServer: a.sqlServer,
	}

	books := source[Book]{
		table:     &a.db.Books,
		rows:      a.s.shown,
		where:     func() *pred[Book] { return a.book(3, 2) },
		order:     func() sorting[Book] { return order(a.r, a.bookColumns(), a.bookKey()) },
		row:       (*Book).row,
		sqlServer: a.sqlServer,
		recursive: func(q *ant.Query[Book], up bool) *ant.Query[Book] {
			if up {
				return q.RecursiveOne(&Books.Whole)
			}

			return q.Recursive(&Books.Parts)
		},
		reached: func(from []*Book, up bool) []*Book {
			out := once(from)

			for i := 0; i < len(out); i++ {
				for _, b := range a.s.shown() {
					next := b.PartOf != nil && *b.PartOf == out[i].ID

					if up {
						next = out[i].PartOf != nil && *out[i].PartOf == b.ID
					}

					if next && !slices.Contains(out, b) {
						out = append(out, b)
					}
				}
			}

			return out
		},
	}

	switch a.r.IntN(11) {
	case 10:
		return a.changeComposed(ctx, books)
	case 0, 1:
		return ask(ctx, a.r, writers)
	case 2, 3:
		return ask(ctx, a.r, books)
	case 8:
		return askComposed(ctx, a.r, writers)
	case 9:
		return askComposed(ctx, a.r, books)
	case 4, 5:
		return a.askBooks(ctx)
	case 6:
		return a.askWriters(ctx)
	}

	return a.change(ctx)
}

// A query must give the rows that Go picks, sorts and cuts from the same data.
func TestQueriesMatchAModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[QueryDB](ctx, target.Dialect, target.DSN)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { db.Close() })

		if err := db.EnsureCreated(ctx); err != nil {
			t.Fatal(err)
		}

		for _, seed := range seeds(t, 15) {
			r := rand.New(rand.NewPCG(seed, 3))

			s, err := fill(ctx, r, db)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}

			a := &asker{r, db, s, target.Name == "sqlserver"}

			for range 40 {
				c := a.ask(ctx)

				if err := c.run(); err != nil {
					t.Fatalf(
						"seed %d: %v\n\nthe tables hold\n%s\n%s",
						seed,
						c.cutDown(err),
						rows(s.writers, (*Writer).row),
						rows(s.books, (*Book).row),
					)
				}
			}
		}
	})
}
