package property

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/skudra-go/ant"
)

// The models that random queries read. Writers and books refer to each other
// twice, and a book is soft-deleted.
type (
	Writer struct {
		ID     int64
		Name   string `ant:"unique"`
		Age    *int64
		Score  float64
		Active bool
		Nick   *string
		Born   time.Time
		Books  []Book
	}

	Book struct {
		ID        int64
		WriterID  int64
		EditorID  *int64
		Title     string
		Pages     int64
		Price     *int64
		PartOf    *int64
		Parts     []Book
		Whole     *Book
		DeletedAt ant.DeletedAt
		Editor    *Writer
		Topics    []Topic
	}

	Topic struct {
		ID   int64
		Name string `ant:"unique"`
	}

	QueryDB struct {
		ant.Context
		Writers ant.Table[Writer]
		Books   ant.Table[Book]
		Topics  ant.Table[Topic]
	}
)

func (Writer) Configure(b *ant.ModelBuilder[Writer]) {
	b.HasMany(&Writers.Books).ForeignKey(&Books.WriterID)
}

func (Book) Configure(b *ant.ModelBuilder[Book]) {
	b.BelongsTo(&Books.Editor).ForeignKey(&Books.EditorID)
	b.HasMany(&Books.Parts).ForeignKey(&Books.PartOf).NoForeignKey()
	b.BelongsTo(&Books.Whole).ForeignKey(&Books.PartOf).NoForeignKey()
	b.ManyToMany(&Books.Topics).Through("book_topics")
}

var (
	Writers = ant.Fields[Writer]()
	Books   = ant.Fields[Book]()
	Topics  = ant.Fields[Topic]()
)

// shelf is what the tables hold. A book here has its topics, and nothing else
// has its relations.
type shelf struct {
	writers []*Writer
	books   []*Book
	topics  []*Topic
}

func (s *shelf) clone() *shelf {
	out := &shelf{topics: s.topics}

	for _, w := range s.writers {
		copied := *w
		out.writers = append(out.writers, &copied)
	}

	for _, b := range s.books {
		copied := *b
		out.books = append(out.books, &copied)
	}

	return out
}

func (s *shelf) writer(id *int64) *Writer {
	for _, w := range s.writers {
		if id != nil && w.ID == *id {
			return w
		}
	}

	return nil
}

// booksOf returns the books of a writer that are not deleted.
func (s *shelf) booksOf(w *Writer) []*Book {
	return filter(s.shown(), func(b *Book) bool { return b.WriterID == w.ID })
}

// partsOf returns the books that are part of one, and are not deleted.
func (s *shelf) partsOf(b *Book) []*Book {
	return filter(s.shown(), func(p *Book) bool { return p.PartOf != nil && *p.PartOf == b.ID })
}

// shown returns the books that are not deleted.
func (s *shelf) shown() []*Book {
	return filter(s.books, func(b *Book) bool { return !b.DeletedAt.Valid })
}

func filter[T any](rows []*T, keep func(*T) bool) []*T {
	var out []*T

	for _, row := range rows {
		if keep(row) {
			out = append(out, row)
		}
	}

	return out
}

func show[V any](v *V) string {
	if v == nil {
		return "NULL"
	}

	return fmt.Sprintf("%v", *v)
}

func (w *Writer) row() string {
	return fmt.Sprintf(
		"writer %d %s age=%s score=%v active=%v nick=%q born=%s",
		w.ID,
		w.Name,
		show(w.Age),
		w.Score,
		w.Active,
		show(w.Nick),
		w.Born.UTC().Format(time.RFC3339Nano),
	)
}

func (b *Book) row() string {
	return fmt.Sprintf(
		"book %d of %d editor=%s title=%q pages=%d price=%s part of=%s deleted=%v",
		b.ID,
		b.WriterID,
		show(b.EditorID),
		b.Title,
		b.Pages,
		show(b.Price),
		show(b.PartOf),
		b.DeletedAt.Valid,
	)
}

func rows[T any](list []*T, row func(*T) string) string {
	out := make([]string, len(list))

	for i, e := range list {
		out[i] = row(e)
	}

	return strings.Join(out, "\n")
}

// truth is what SQL makes of a condition, where NULL gives unknown.
type truth int8

const (
	no truth = iota
	unknown
	yes
)

func truthOf(b bool) truth {
	if b {
		return yes
	}

	return no
}

// pred is a condition as ant writes it, and as Go decides it.
type pred[T any] struct {
	op   string // and, or, not, or empty for a leaf
	kids []*pred[T]

	text string
	cond ant.Cond
	test func(*T) truth
	// inside gives the leaf again with simpler conditions on related rows.
	inside func() []*pred[T]
}

func (p *pred[T]) sql() ant.Cond {
	conds := make([]ant.Cond, len(p.kids))

	for i, k := range p.kids {
		conds[i] = k.sql()
	}

	switch p.op {
	case "and":
		return ant.And(conds...)
	case "or":
		return ant.Or(conds...)
	case "not":
		return ant.Not(conds[0])
	}

	return p.cond
}

func (p *pred[T]) eval(row *T) truth {
	switch p.op {
	case "and":
		out := yes

		for _, k := range p.kids {
			out = min(out, k.eval(row))
		}

		return out
	case "or":
		out := no

		for _, k := range p.kids {
			out = max(out, k.eval(row))
		}

		return out
	case "not":
		return yes - p.kids[0].eval(row)
	}

	return p.test(row)
}

func (p *pred[T]) matches(row *T) bool { return p.eval(row) == yes }

func (p *pred[T]) String() string {
	if p.op == "" {
		return p.text
	}

	kids := make([]string, len(p.kids))

	for i, k := range p.kids {
		kids[i] = k.String()
	}

	return p.op + "(" + strings.Join(kids, ", ") + ")"
}

// simpler returns conditions with a part of p left out, or put in its place.
func (p *pred[T]) simpler() []*pred[T] {
	if p.op == "" {
		if p.inside != nil {
			return p.inside()
		}

		return nil
	}

	out := slices.Clone(p.kids)

	for i, k := range p.kids {
		if p.op != "not" {
			out = append(out, &pred[T]{op: p.op, kids: slices.Delete(slices.Clone(p.kids), i, i+1)})
		}

		for _, s := range k.simpler() {
			kids := slices.Clone(p.kids)
			kids[i] = s
			out = append(out, &pred[T]{op: p.op, kids: kids})
		}
	}

	return out
}

// tree makes a condition of leaves up to depth deep.
func tree[T any](r *rand.Rand, depth int, leaf func() *pred[T]) *pred[T] {
	if depth == 0 || r.IntN(4) == 0 {
		return leaf()
	}

	if r.IntN(4) == 0 {
		return &pred[T]{op: "not", kids: []*pred[T]{tree(r, depth-1, leaf)}}
	}

	out := &pred[T]{op: []string{"and", "or"}[r.IntN(2)]}

	for range r.IntN(4) {
		out.kids = append(out.kids, tree(r, depth-1, leaf))
	}

	return out
}

// column makes conditions and orderings of one column.
type column[T any] struct {
	leaf func(r *rand.Rand) *pred[T]
	// sort is nil for a column whose order depends on the database.
	sort func(r *rand.Rand) sorting[T]
}

type sorting[T any] struct {
	text    string
	term    ant.Sort
	terms   []ant.Sort
	compare func(a, b *T) int
}

// columnOf describes a field of type V that holds a P or, if V is a pointer,
// NULL.
func columnOf[T any, V, P comparable](
	name string,
	field *V,
	get func(*T) *P,
	wrap func(P) V,
	compare func(a, b P) int,
	values []P,
) column[T] {
	var null V

	_, nullable := any(field).(**P)

	pick := func(r *rand.Rand) P { return values[r.IntN(len(values))] }

	leaf := func(r *rand.Rand) *pred[T] {
		v := pick(r)

		// ordered is a comparison, which NULL makes unknown.
		ordered := func(op string, cond ant.Cond, test func(c int) bool) *pred[T] {
			return &pred[T]{
				text: fmt.Sprintf("%s %s %#v", name, op, v),
				cond: cond,
				test: func(row *T) truth {
					p := get(row)
					if p == nil {
						return unknown
					}

					return truthOf(test(compare(*p, v)))
				},
			}
		}

		// known is a condition that NULL makes true or false, as Go would.
		known := func(text string, cond ant.Cond, test func(p *P) bool) *pred[T] {
			return &pred[T]{
				text: name + " " + text,
				cond: cond,
				test: func(row *T) truth { return truthOf(test(get(row))) },
			}
		}

		equal := func(p *P) bool { return p != nil && compare(*p, v) == 0 }

		switch n := r.IntN(12); {
		case n == 0:
			return known(
				fmt.Sprintf("= %#v", v),
				ant.Eq(field, wrap(v)),
				equal,
			)
		case n == 1:
			return known(
				fmt.Sprintf("<> %#v", v),
				ant.Ne(field, wrap(v)),
				func(p *P) bool { return !equal(p) },
			)
		case n == 2 && nullable:
			return known("= nil", ant.Eq(field, null), func(p *P) bool { return p == nil })
		case n == 3 && nullable:
			return known("<> nil", ant.Ne(field, null), func(p *P) bool { return p != nil })
		case n == 4 && nullable:
			return known("is null", ant.IsNull(field), func(p *P) bool { return p == nil })
		case n == 5 && nullable:
			return known("is not null", ant.IsNotNull(field), func(p *P) bool { return p != nil })
		case n <= 7:
			var (
				list    []V
				text    []string
				among   []P
				hasNull bool
			)

			for range r.IntN(4) {
				if nullable && r.IntN(4) == 0 {
					hasNull = true

					list, text = append(list, null), append(text, "nil")

					continue
				}

				p := pick(r)
				among = append(among, p)
				list, text = append(list, wrap(p)), append(text, fmt.Sprintf("%#v", p))
			}

			in := func(p *P) bool {
				if p == nil {
					return hasNull
				}

				return slices.ContainsFunc(among, func(a P) bool { return compare(a, *p) == 0 })
			}

			if n == 6 {
				return known(fmt.Sprintf("in %v", text), ant.In(field, list...), in)
			}

			return known(
				fmt.Sprintf("not in %v", text),
				ant.NotIn(field, list...),
				func(p *P) bool { return !in(p) },
			)
		}

		if _, ok := any(v).(bool); ok {
			return known(fmt.Sprintf("= %#v", v), ant.Eq(field, wrap(v)), equal)
		}

		switch r.IntN(5) {
		case 0:
			return ordered(">", ant.Gt(field, wrap(v)), func(c int) bool { return c > 0 })
		case 1:
			return ordered(">=", ant.Gte(field, wrap(v)), func(c int) bool { return c >= 0 })
		case 2:
			return ordered("<", ant.Lt(field, wrap(v)), func(c int) bool { return c < 0 })
		case 3:
			return ordered("<=", ant.Lte(field, wrap(v)), func(c int) bool { return c <= 0 })
		}

		high := pick(r)

		return &pred[T]{
			text: fmt.Sprintf("%s between %#v and %#v", name, v, high),
			cond: ant.Between(field, wrap(v), wrap(high)),
			test: func(row *T) truth {
				p := get(row)
				if p == nil {
					// NULL BETWEEN is unknown, also with the bounds swapped.
					return unknown
				}

				return truthOf(compare(*p, v) >= 0 && compare(*p, high) <= 0)
			},
		}
	}

	sort := func(r *rand.Rand) sorting[T] {
		out := sorting[T]{
			text: name,
			term: ant.Col(field).Asc(),
			compare: func(a, b *T) int {
				x, y := get(a), get(b)
				if x == nil || y == nil {
					return 0
				}

				return compare(*x, *y)
			},
		}

		if r.IntN(2) == 0 {
			up := out.compare
			out.text += " desc"
			out.term = ant.Col(field).Desc()
			out.compare = func(a, b *T) int { return up(b, a) }
		}

		if !nullable {
			return out
		}

		// Each database has a place of its own for NULLs, so the query says it.
		first := r.IntN(2) == 0
		values := out.compare

		if first {
			out.text += " nulls first"
			out.term = out.term.NullsFirst()
		} else {
			out.text += " nulls last"
			out.term = out.term.NullsLast()
		}

		out.compare = func(a, b *T) int {
			x, y := get(a) == nil, get(b) == nil

			switch {
			case x == y:
				return values(a, b)
			case x == first:
				return -1
			}

			return 1
		}

		return out
	}

	return column[T]{leaf, sort}
}

func plain[T any, P comparable](
	name string,
	field *P,
	get func(*T) *P,
	compare func(a, b P) int,
	values ...P,
) column[T] {
	return columnOf(name, field, get, func(p P) P { return p }, compare, values)
}

func nullable[T any, P comparable](
	name string,
	field **P,
	get func(*T) *P,
	compare func(a, b P) int,
	values ...P,
) column[T] {
	return columnOf(name, field, get, func(p P) *P { return &p }, compare, values)
}

// textLeaf looks for text in a column, as it is written.
func textLeaf[T, V any](
	r *rand.Rand,
	name string,
	field *V,
	get func(*T) *string,
	parts []string,
) *pred[T] {
	part := parts[r.IntN(len(parts))]

	leaf := func(op string, cond ant.Cond, test func(s, part string) bool) *pred[T] {
		return &pred[T]{
			text: fmt.Sprintf("%s %s %q", name, op, part),
			cond: cond,
			test: func(row *T) truth {
				s := get(row)
				if s == nil {
					return unknown
				}

				return truthOf(test(*s, part))
			},
		}
	}

	switch r.IntN(6) {
	case 0:
		return leaf("contains", ant.Contains(field, part), strings.Contains)
	case 1:
		return leaf("starts with", ant.StartsWith(field, part), strings.HasPrefix)
	case 2:
		return leaf("ends with", ant.EndsWith(field, part), strings.HasSuffix)
	case 3:
		return leaf("icontains", ant.IContains(field, part), strings.Contains)
	case 4:
		return leaf("istarts with", ant.IStartsWith(field, part), strings.HasPrefix)
	}

	return leaf("iends with", ant.IEndsWith(field, part), strings.HasSuffix)
}

// titleParts are pieces that LIKE, a quote or an escape could read as something
// else. They have no spaces at an end, which some databases do not compare.
var titleParts = []string{
	"a",
	"b",
	"ab",
	"%",
	"_",
	"[",
	"]",
	"[a]",
	"[^a]",
	`\`,
	`\\`,
	"'",
	`"`,
	"^",
	"-",
	"a%b",
	"a_b",
	`\%`,
	"!",
	"?",
	"$1",
	":x",
	"@p1",
	"",
	"ē",
	"漢",
}

// asker makes random conditions and queries over a shelf.
type asker struct {
	r  *rand.Rand
	db *QueryDB
	s  *shelf

	sqlServer bool
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}

	return -1
}

var born = time.Date(2024, 2, 29, 23, 30, 0, 0, time.UTC)

func (a *asker) writerColumns() []column[Writer] {
	// The same moment, written in another zone.
	zone := time.FixedZone("east", 5*3600+1800)

	return []column[Writer]{
		plain(
			"id",
			&Writers.ID,
			func(w *Writer) *int64 {
				return &w.ID
			},
			cmp.Compare[int64],
			a.ids()...,
		),
		plain(
			"name",
			&Writers.Name,
			func(w *Writer) *string { return &w.Name },
			strings.Compare,
			"aa",
			"ba",
			"ca",
			"zz",
		),
		nullable(
			"age",
			&Writers.Age,
			func(w *Writer) *int64 {
				return w.Age
			},
			cmp.Compare[int64],
			0,
			1,
			2,
			3,
			-1,
		),
		plain(
			"score",
			&Writers.Score,
			func(w *Writer) *float64 { return &w.Score },
			cmp.Compare[float64],
			0,
			0.5,
			1.25,
			-2.75,
		),
		plain(
			"active",
			&Writers.Active,
			func(w *Writer) *bool {
				return &w.Active
			},
			compareBool,
			true,
			false,
		),
		nullable(
			"nick",
			&Writers.Nick,
			func(w *Writer) *string {
				return w.Nick
			},
			strings.Compare,
			"",
			"a",
			"b",
			"ab",
		),
		plain(
			"born",
			&Writers.Born,
			func(w *Writer) *time.Time { return &w.Born },
			time.Time.Compare,
			born,
			born.Add(time.Hour).In(zone),
			born.Add(time.Microsecond),
			born.AddDate(-60, 0, 0),
		),
	}
}

func (a *asker) ids() []int64 {
	out := []int64{0}

	for _, w := range a.s.writers {
		out = append(out, w.ID)
	}

	return out
}

func (a *asker) bookColumns() []column[Book] {
	title := func(b *Book) *string { return &b.Title }

	return []column[Book]{
		{
			leaf: func(r *rand.Rand) *pred[Book] {
				return textLeaf(r, "title", &Books.Title, title, titleParts)
			},
		},
		{leaf: plain("title", &Books.Title, title, strings.Compare, titleParts...).equality},
		plain(
			"writer",
			&Books.WriterID,
			func(b *Book) *int64 {
				return &b.WriterID
			},
			cmp.Compare[int64],
			a.ids()...,
		),
		nullable(
			"editor",
			&Books.EditorID,
			func(b *Book) *int64 {
				return b.EditorID
			},
			cmp.Compare[int64],
			a.ids()...,
		),
		plain(
			"pages",
			&Books.Pages,
			func(b *Book) *int64 {
				return &b.Pages
			},
			cmp.Compare[int64],
			0,
			1,
			2,
			3,
		),
		nullable(
			"price",
			&Books.Price,
			func(b *Book) *int64 {
				return b.Price
			},
			cmp.Compare[int64],
			0,
			1,
			2,
			1<<53+1,
		),
	}
}

// equality is leaf without the comparisons whose answer depends on how the
// database sorts text.
func (c column[T]) equality(r *rand.Rand) *pred[T] {
	for {
		p := c.leaf(r)
		if !strings.Contains(p.text, " > ") && !strings.Contains(p.text, " >= ") &&
			!strings.Contains(p.text, " < ") && !strings.Contains(p.text, " <= ") &&
			!strings.Contains(p.text, " between ") {
			return p
		}
	}
}

// related makes a leaf about related rows from a condition on them.
func related[T, R any](
	text string,
	inner *pred[R],
	cond func(ant.Cond) ant.Cond,
	test func(row *T, matches func(*R) bool) bool,
) *pred[T] {
	return &pred[T]{
		text: text + "(" + inner.String() + ")",
		cond: cond(inner.sql()),
		test: func(row *T) truth { return truthOf(test(row, inner.matches)) },
		inside: func() []*pred[T] {
			var out []*pred[T]

			for _, s := range inner.simpler() {
				out = append(out, related(text, s, cond, test))
			}

			return out
		},
	}
}

// writer makes a condition on writers. Conditions on related rows nest nested
// deep.
func (a *asker) writer(depth, nested int) *pred[Writer] {
	columns := a.writerColumns()

	return tree(a.r, depth, func() *pred[Writer] {
		if nested == 0 || a.r.IntN(3) > 0 {
			return columns[a.r.IntN(len(columns))].leaf(a.r)
		}

		inner := a.book(1, nested-1)

		count := func(w *Writer, matches func(*Book) bool) int64 {
			return int64(len(filter(a.s.booksOf(w), matches)))
		}

		switch a.r.IntN(4) {
		case 0:
			return related(
				"has books",
				inner,
				func(c ant.Cond) ant.Cond { return ant.Has(&Writers.Books, c) },
				func(w *Writer, m func(*Book) bool) bool { return count(w, m) > 0 },
			)
		case 1:
			return related(
				"has no books",
				inner,
				func(c ant.Cond) ant.Cond { return ant.HasNone(&Writers.Books, c) },
				func(w *Writer, m func(*Book) bool) bool { return count(w, m) == 0 },
			)
		case 2:
			n := a.r.Int64N(3)

			return related(
				fmt.Sprintf("more than %d books", n),
				inner,
				func(c ant.Cond) ant.Cond { return ant.CountRelated(&Writers.Books, c).Gt(n) },
				func(w *Writer, m func(*Book) bool) bool { return count(w, m) > n },
			)
		}

		return related(
			"id not among the writers of books",
			inner,
			func(c ant.Cond) ant.Cond {
				return ant.NotInSub(&Writers.ID, ant.SubOf(a.db.Books.Where(c), &Books.WriterID))
			},
			func(w *Writer, m func(*Book) bool) bool { return count(w, m) == 0 },
		)
	})
}

func (a *asker) book(depth, nested int) *pred[Book] {
	columns := a.bookColumns()

	return tree(a.r, depth, func() *pred[Book] {
		if nested == 0 || a.r.IntN(3) > 0 {
			return columns[a.r.IntN(len(columns))].leaf(a.r)
		}

		if a.r.IntN(3) == 0 {
			part := a.book(1, nested-1)

			return related(
				"has parts",
				part,
				func(c ant.Cond) ant.Cond { return ant.Has(&Books.Parts, c) },
				func(b *Book, m func(*Book) bool) bool {
					return len(filter(a.s.partsOf(b), m)) > 0
				},
			)
		}

		if a.r.IntN(2) == 0 {
			name := topicNames[a.r.IntN(len(topicNames))]
			none := a.r.IntN(2) == 0

			has := func(b *Book) bool {
				return slices.ContainsFunc(b.Topics, func(t Topic) bool { return t.Name == name })
			}

			if none {
				return &pred[Book]{
					text: "has no topic " + name,
					cond: ant.HasNone(&Books.Topics, ant.Eq(&Topics.Name, name)),
					test: func(b *Book) truth { return truthOf(!has(b)) },
				}
			}

			return &pred[Book]{
				text: "has topic " + name,
				cond: ant.Has(&Books.Topics, ant.Eq(&Topics.Name, name)),
				test: func(b *Book) truth { return truthOf(has(b)) },
			}
		}

		inner := a.writer(1, nested-1)

		if a.r.IntN(2) == 0 {
			return related(
				"has editor",
				inner,
				func(c ant.Cond) ant.Cond { return ant.HasOne(&Books.Editor, c) },
				func(b *Book, m func(*Writer) bool) bool {
					w := a.s.writer(b.EditorID)

					return w != nil && m(w)
				},
			)
		}

		return related(
			"writer among",
			inner,
			func(c ant.Cond) ant.Cond {
				return ant.InSub(&Books.WriterID, ant.SubOf(a.db.Writers.Where(c), &Writers.ID))
			},
			func(b *Book, m func(*Writer) bool) bool { return m(a.s.writer(&b.WriterID)) },
		)
	})
}

// order makes an ordering that gives every row one place, as the key ends it.
func order[T any](r *rand.Rand, columns []column[T], key column[T]) sorting[T] {
	var terms []sorting[T]

	for range r.IntN(3) {
		if c := columns[r.IntN(len(columns))]; c.sort != nil {
			terms = append(terms, c.sort(r))
		}
	}

	terms = append(terms, key.sort(r))
	out := sorting[T]{
		compare: func(a, b *T) int {
			for _, t := range terms {
				if c := t.compare(a, b); c != 0 {
					return c
				}
			}

			return 0
		},
	}

	seen := map[string]bool{}

	for _, t := range terms {
		// A column that is ordered by twice is refused by SQL Server.
		name, _, _ := strings.Cut(t.text, " ")
		if seen[name] {
			return order(r, columns, key)
		}

		seen[name] = true
		out.text += t.text + ", "
		out.terms = append(out.terms, t.term)
	}

	return out
}
