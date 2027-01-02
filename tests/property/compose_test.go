package property

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"

	"github.com/skudra-go/ant"
)

// made is a query built from others, and the rows Go says it has. They are in no
// order: whoever reads the query gives it one.
type made[T any] struct {
	text  string
	query func() *ant.Query[T]
	rows  []*T
	parts []made[T] // what can stand in for it, to cut a failure down
}

// compose builds a query of up to depth layers: set operations, From and FromCTE, with
// conditions and a cut of the rows between them.
func compose[T any](r *rand.Rand, src source[T], depth int) made[T] {
	var out made[T]

	kinds := 7

	if src.recursive != nil {
		kinds = 9
	}

	if src.sqlServer {
		kinds = 6 // it takes WITH before a whole statement alone
	}

	kind := r.IntN(kinds)

	if depth == 0 {
		kind = 0
	}

	switch kind {
	case 0:
		p := src.where()

		return cut(r, src, made[T]{
			text:  fmt.Sprintf("(where %s)", p),
			query: func() *ant.Query[T] { return src.table.Where(p.sql()) },
			rows:  filter(src.rows(), p.matches),
		})
	case 1, 2, 3, 4:
		a, b := compose(r, src, depth-1), compose(r, src, depth-1)

		op := []struct {
			name string
			join func(a, b *ant.Query[T]) *ant.Query[T]
			rows func(a, b []*T) []*T
		}{
			{
				"union",
				(*ant.Query[T]).Union[ant.Query[T]],
				func(a, b []*T) []*T { return once(slices.Concat(a, b)) },
			},
			{
				"union all",
				(*ant.Query[T]).UnionAll[ant.Query[T]],
				func(a, b []*T) []*T { return slices.Concat(a, b) },
			},
			{
				"intersect",
				(*ant.Query[T]).Intersect[ant.Query[T]],
				func(a, b []*T) []*T {
					return once(filter(a, func(row *T) bool { return slices.Contains(b, row) }))
				},
			},
			{
				"except",
				(*ant.Query[T]).Except[ant.Query[T]],
				func(a, b []*T) []*T {
					return once(filter(a, func(row *T) bool { return !slices.Contains(b, row) }))
				},
			},
		}[kind-1]

		out = made[T]{
			text:  fmt.Sprintf("(%s %s %s)", a.text, op.name, b.text),
			query: func() *ant.Query[T] { return op.join(a.query(), b.query()) },
			rows:  op.rows(a.rows, b.rows),
			parts: []made[T]{a, b},
		}
	case 5:
		a := compose(r, src, depth-1)

		out = made[T]{
			text:  "from " + a.text,
			query: func() *ant.Query[T] { return src.table.Query().From(a.query()) },
			rows:  a.rows,
			parts: []made[T]{a},
		}
	case 6:
		a := compose(r, src, depth-1)
		name := fmt.Sprintf("part%d", depth)

		out = made[T]{
			text:  "with " + a.text,
			query: func() *ant.Query[T] { return src.table.Query().FromCTE(name, a.query()) },
			rows:  a.rows,
			parts: []made[T]{a},
		}
	}

	if kind > 6 {
		a, up := compose(r, src, depth-1), kind == 8

		out = made[T]{
			text:  fmt.Sprintf("recursive (up %v) %s", up, a.text),
			query: func() *ant.Query[T] { return src.recursive(a.query(), up) },
			rows:  src.reached(a.rows, up),
			parts: []made[T]{a},
		}
	}

	if r.IntN(2) == 0 {
		p, inner := src.where(), out

		out = made[T]{
			text:  fmt.Sprintf("%s where %s", inner.text, p),
			query: func() *ant.Query[T] { return inner.query().Where(p.sql()) },
			rows:  filter(inner.rows, p.matches),
			parts: []made[T]{inner},
		}
	}

	return cut(r, src, out)
}

// once leaves one of each row.
func once[T any](list []*T) []*T {
	var out []*T

	for _, row := range list {
		if !slices.Contains(out, row) {
			out = append(out, row)
		}
	}

	return out
}

// cut sometimes takes a window of the rows in an order.
func cut[T any](r *rand.Rand, src source[T], m made[T]) made[T] {
	if r.IntN(3) > 0 {
		return m
	}

	o, limit, offset := src.order(), r.IntN(6)+1, r.IntN(3)

	list := slices.Clone(m.rows)
	slices.SortStableFunc(list, o.compare)

	return made[T]{
		text: fmt.Sprintf("%s by %s limit %d offset %d", m.text, o.text, limit, offset),
		query: func() *ant.Query[T] {
			return m.query().Order(o.terms...).Limit(limit).Offset(offset)
		},
		rows:  window(list, offset, limit),
		parts: []made[T]{m},
	}
}

// composed is a check of a composed query. Its answers are what the database says, and
// what Go does.
type composed[T any] struct {
	name    string
	m       made[T]
	answers func(m made[T]) (got, want string, err error)
}

func (c composed[T]) run() error {
	got, want, err := c.answers(c.m)

	switch {
	case err != nil:
		return fmt.Errorf("%s, from %s: %w", c.name, c.m.text, err)
	case got != want:
		return fmt.Errorf("%s, from %s:\ngot\n%s\nwant\n%s", c.name, c.m.text, got, want)
	}

	return nil
}

func (c composed[T]) cutDown(err error) error {
	for _, part := range c.m.parts {
		if e := (composed[T]{c.name, part, c.answers}); e.run() != nil {
			return e.cutDown(e.run())
		}
	}

	return err
}

// askComposed reads a composed query in one of the ways there are.
func askComposed[T any](ctx context.Context, r *rand.Rand, src source[T]) check {
	o, limit, offset, size := src.order(), r.IntN(6)+1, r.IntN(5), r.IntN(4)+1

	type reader struct {
		name string
		read func(m made[T], sorted *ant.Query[T], want []*T) (string, string, error)
	}

	readers := []reader{
		{
			fmt.Sprintf("limit %d offset %d", limit, offset),
			func(_ made[T], sorted *ant.Query[T], want []*T) (string, string, error) {
				got, err := sorted.Limit(limit).Offset(offset).All(ctx)

				return rows(got, src.row), rows(window(want, offset, limit), src.row), err
			},
		},
		{
			"count and exists",
			func(m made[T], _ *ant.Query[T], want []*T) (string, string, error) {
				n, err := m.query().Count(ctx)
				if err != nil {
					return "", "", err
				}

				some, err := m.query().Exists(ctx)

				return fmt.Sprintln(n, some), fmt.Sprintln(len(want), len(want) > 0), err
			},
		},
		{
			fmt.Sprintf("page %d of %d", offset+1, size),
			func(_ made[T], sorted *ant.Query[T], want []*T) (string, string, error) {
				page, err := sorted.Page(ctx, offset+1, size)
				if err != nil {
					return "", "", err
				}

				return fmt.Sprintln(page.Total, rows(page.Items, src.row)),
					fmt.Sprintln(len(want), rows(window(want, offset*size, size), src.row)),
					nil
			},
		},
		{
			fmt.Sprintf("every page of %d", size),
			func(_ made[T], sorted *ant.Query[T], want []*T) (string, string, error) {
				// A cursor can't tell equal rows apart. SQL Server lacks some orders for a
				// Distinct.
				if one := once(want); !src.sqlServer {
					want, sorted = one, sorted.Distinct()
				} else if len(one) < len(want) {
					return "", "", nil
				}

				var (
					got    []*T
					cursor string
				)

				for range len(want) + 2 {
					page, err := sorted.After(ctx, cursor, size)
					if err != nil {
						return "", "", err
					}

					got = append(got, page.Items...)

					if cursor = page.Next; cursor == "" {
						break
					}
				}

				return rows(got, src.row), rows(want, src.row), nil
			},
		},
		{
			"first",
			func(_ made[T], sorted *ant.Query[T], want []*T) (string, string, error) {
				var got []*T

				one, err := sorted.First(ctx)

				switch {
				case err == nil:
					got = append(got, one)
				case !errors.Is(err, ant.ErrNotFound):
					return "", "", err
				}

				return rows(got, src.row), rows(window(want, 0, 1), src.row), nil
			},
		},
	}

	how := readers[r.IntN(len(readers))]

	return composed[T]{
		name: how.name + " by " + o.text,
		m:    compose(r, src, 3),
		answers: func(m made[T]) (string, string, error) {
			want := slices.Clone(m.rows)
			slices.SortStableFunc(want, o.compare)

			// What the query was cut to stays cut, so the reader takes it as a source.
			sorted := src.table.Query().From(m.query()).Order(o.terms...)

			return how.read(m, sorted, want)
		},
	}
}

// changeComposed writes to the rows of a composed query, in a transaction that is undone.
// A row that the query has twice is written once.
func (a *asker) changeComposed(ctx context.Context, src source[Book]) check {
	kind, by := a.r.IntN(3), a.r.Int64N(3)+1

	return composed[Book]{
		name: []string{"update", "delete", "delete for good"}[kind],
		m:    compose(a.r, src, 2),
		answers: func(m made[Book]) (string, string, error) {
			hit := once(m.rows)
			after := a.s.clone()

			for _, b := range after.books {
				if !slices.ContainsFunc(hit, func(h *Book) bool { return h.ID == b.ID }) {
					continue
				}

				switch kind {
				case 0:
					b.Pages += by
				case 1:
					b.DeletedAt.Valid = true
				case 2:
					b.ID = 0
				}
			}

			after.books = filter(after.books, func(b *Book) bool { return b.ID != 0 })

			var got string

			err := a.db.Tx(ctx, func(tx *QueryDB) error {
				ctx := ant.InTx(ctx, tx)
				q := m.query().AllRows()

				var (
					n   int64
					err error
				)

				switch kind {
				case 0:
					n, err = q.Update(ctx, ant.Inc(&Books.Pages, by))
				case 1:
					n, err = q.Delete(ctx)
				case 2:
					n, err = q.ForceDelete(ctx)
				}

				if err != nil {
					return err
				}

				list, err := tx.Books.WithDeleted().OrderBy(&Books.ID).NoTracking().All(ctx)
				if err != nil {
					return err
				}

				got = fmt.Sprintln(n, rows(list, (*Book).row))

				return errUndo
			})
			if errors.Is(err, errUndo) {
				err = nil
			}

			slices.SortFunc(after.books, func(x, y *Book) int { return cmp.Compare(x.ID, y.ID) })

			return got, fmt.Sprintln(len(hit), rows(after.books, (*Book).row)), err
		},
	}
}
