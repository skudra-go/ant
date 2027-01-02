package ant

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"slices"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

func reflectZero(r *meta.Relation, entity unsafe.Pointer) {
	reflect.NewAt(r.Type, r.Slot(entity)).Elem().SetZero()
}

// Page is one page of a query, with the totals needed to show paging links. In
// JSON its fields are items, total, number and size.
type Page[T any] struct {
	Items  []*T  `json:"items"`
	Total  int64 `json:"total"`
	Number int   `json:"number"` // from 1
	Size   int   `json:"size"`
}

// Pages returns the number of pages.
func (p *Page[T]) Pages() int {
	if p.Size < 1 {
		return 0
	}

	return int((p.Total + int64(p.Size) - 1) / int64(p.Size))
}

// HasNext reports whether another page follows this one.
func (p *Page[T]) HasNext() bool { return p.Number < p.Pages() }

// within returns q cut down to at most size of its rows, starting skip rows
// in. The query's own Limit and Offset say which rows are its rows, so the
// window lies inside them. It reports false when no row is left there.
func (q *untyped) within(skip, size int) (*untyped, bool) {
	if q.limit != nil {
		size = min(size, *q.limit-skip)
	}

	if size <= 0 {
		return nil, false
	}

	if q.offset != nil {
		skip += *q.offset
	}

	n := q.clone()
	n.limit = n.paging("Limit", size)
	n.offset = n.paging("Offset", skip)

	return n, true
}

// Page returns one page, counted from 1, with the total row count. It counts the
// rows with a query of its own, unless the page is the last one, which tells the
// total by itself. Order the query, or pages may overlap. Use After for large tables, where counting and
// skipping rows gets slow. A Limit or Offset on the query says which rows
// there are to page through. A number or size below 1 returns ErrPaging.
func (q *Query[T]) Page[Ctx context.Context](ctx Ctx, number, size int) (*Page[T], error) {
	return pageOf[T](ctx, &q.core, number, size)
}

// pageOf returns a page of q, a query of T.
func pageOf[T any](ctx context.Context, q *untyped, number, size int) (*Page[T], error) {
	rows, total, err := q.page(ctx, number, size)
	if err != nil {
		return nil, err
	}

	items, _ := typed[T](rows, nil)

	return &Page[T]{
		Items:  items,
		Total:  total,
		Number: number,
		Size:   size,
	}, nil
}

// page returns the rows of a page, and how many rows there are in all.
func (q *untyped) page(ctx context.Context, number, size int) ([]unsafe.Pointer, int64, error) {
	if number < 1 || size < 1 {
		return nil, 0, fmt.Errorf(
			"%w: page %d of size %d; pages and sizes start at 1",
			ErrPaging,
			number,
			size,
		)
	}

	if number-1 > math.MaxInt/size {
		return nil, 0, fmt.Errorf(
			"%w: page %d of size %d has an offset past the largest int",
			ErrPaging,
			number,
			size,
		)
	}

	items, skip := []unsafe.Pointer{}, (number-1)*size

	if page, ok := q.within(skip, size); ok {
		var err error

		if items, err = page.all(ctx); err != nil {
			return nil, 0, err
		}

		if total, counted := q.totalAt(skip, *page.limit, len(items)); counted {
			return items, total, nil
		}
	}

	rows := q.clone()
	rows.order = nil

	total, err := rows.count(ctx)
	if err != nil {
		return nil, 0, err
	}

	return items, total, nil
}

// totalAt returns how many rows the query has, if a page of it says so: asked for
// up to asked rows, starting skip rows in, it got found. A row lock can leave rows
// out, so a page of a locked query does not say.
func (q *untyped) totalAt(skip, asked, found int) (int64, bool) {
	switch {
	case q.lock != nil, found == 0 && skip > 0:
		return 0, false
	case found < asked, q.limit != nil && skip+found == *q.limit:
		return int64(skip + found), true
	}

	return 0, false
}

// Chunk reads matching rows in groups of size, calling f with each until f
// returns an error or the rows run out. Paging uses Offset, so order the query
// and do not change matching rows in f. Use ChunkByKey when f changes them. A
// Limit or Offset on the query says which rows there are to read.
//
// On a context that tracks, a group stays tracked while f runs. Once f returns
// with nothing left to save, as after SaveChanges, Chunk stops tracking what
// the group began tracking, including what f loaded or added, so one group is
// held at a time: edit a group's entities, and save them, inside f. While
// anything on the context is left unsaved, by f or before Chunk, the group
// stays tracked for the save that follows.
func (q *Query[T]) Chunk[Ctx context.Context](ctx Ctx, size int, f func([]*T) error) error {
	return q.core.chunk(ctx, size, func(rows []unsafe.Pointer) error {
		items, _ := typed[T](rows, nil)

		return f(items)
	})
}

func (q *untyped) chunk(
	ctx context.Context,
	size int,
	f func([]unsafe.Pointer) error,
) error {
	if size < 1 {
		return fmt.Errorf("%w: chunk size %d; sizes start at 1", ErrPaging, size)
	}

	reading := ctx

	for offset := 0; ; offset += size {
		page, ok := q.within(offset, size)
		if !ok {
			return nil
		}

		mark := q.state.tracker.Mark()

		items, err := page.all(reading)
		if err != nil {
			return err
		}

		if len(items) > 0 {
			if err := f(items); err != nil {
				return err
			}

			q.state.letGo(ctx, mark)
		}

		if len(items) < size {
			return nil
		}

		reading = q.state.ownRead(ctx)
	}
}

// ChunkByKey reads matching rows in key order, in groups of size, for a single
// or a composite key. It tracks its
// place by key, so f can change or delete the rows it receives. The key is read
// even if Column or Omit left it out. A Limit or Offset on the query counts
// rows in key order: the offset is skipped once, and the limit ends the read.
// Like Chunk, it stops tracking each group once f leaves nothing to save.
func (q *Query[T]) ChunkByKey[Ctx context.Context](ctx Ctx, size int, f func([]*T) error) error {
	return q.core.chunkByKey(ctx, size, func(rows []unsafe.Pointer) error {
		items, _ := typed[T](rows, nil)

		return f(items)
	})
}

func (q *untyped) chunkByKey(
	ctx context.Context,
	size int,
	f func([]unsafe.Pointer) error,
) error {
	if size < 1 {
		return fmt.Errorf("%w: chunk size %d; sizes start at 1", ErrPaging, size)
	}

	model := q.model()
	if len(model.Keys) == 0 {
		return noKey(model)
	}

	// A composite key is one place too: the rows after (a, b) are those with a
	// greater a, or the same a and a greater b.
	keys := make([]sortColumn, len(model.Keys))
	base := q.clone()
	base.order = make([]qb.Order, len(model.Keys))

	for i, key := range model.Keys {
		keys[i] = sortColumn{field: key}
		base.order[i] = qb.Order{Value: q.sources[0].col(key)}

		base.need(key)
	}

	// The place is kept by key from the second group on, so the offset applies
	// to the first only, and the limit is counted down.
	base.limit, base.offset = nil, nil
	left, skip := q.limit, q.offset

	var after []any

	reading := ctx

	for {
		page := base.clone()

		if after != nil {
			page.where = append(page.where, seek(q.sources[0], keys, after))
		} else {
			page.offset = skip
		}

		take := size

		if left != nil {
			take = min(size, *left)
		}

		if take <= 0 {
			return nil
		}

		mark := q.state.tracker.Mark()

		page.limit = &take

		items, err := page.all(reading)
		if err != nil {
			return err
		}

		if len(items) == 0 {
			return nil
		}

		last := items[len(items)-1]
		after = make([]any, len(keys))

		for i, k := range keys {
			after[i] = k.field.Value(last).Interface()
		}

		if left != nil {
			rest := *left - len(items)
			left = &rest
		}

		if err := f(items); err != nil {
			return err
		}

		q.state.letGo(ctx, mark)

		if len(items) < size {
			return nil
		}

		reading = q.state.ownRead(ctx)
	}
}

// letGo stops tracking what a group of Chunk or ChunkByKey began tracking since
// mark, its rows, their includes, and what its callback loaded or added, once a
// save would write nothing, so that a walk over a large table holds one group
// at a time (#151). A group whose callback left changes to save stays tracked,
// for the save that follows, and so does one that an entity tracked before the
// group holds in a loaded relation.
func (s *state) letGo(ctx context.Context, mark uint64) {
	end := s.tracker.Mark()
	if end == mark {
		return
	}

	release, err := s.hold(ctx)
	if err != nil {
		return
	}

	defer release()

	if writes, err := newUnit(s).plan(); err != nil || writes {
		return
	}

	s.tracker.ForgetAlone(mark, end)
}

// CursorPage is one page from After. In JSON its fields are items and next.
type CursorPage[T any] struct {
	Items []*T `json:"items"`
	// Next is the cursor for the following page, empty on the last page.
	Next string `json:"next"`
}

// sortColumn is one column of a keyset ordering.
type sortColumn struct {
	field *meta.Field
	desc  bool
	// nulls says where the NULLs of a column that can hold one go, first or
	// last, and is NullsDefault for a column that cannot.
	nulls qb.NullsOrder
}

// keyset returns the query's ordering as columns, ending in the primary key so
// that every row has one place.
func (q *untyped) keyset() ([]sortColumn, error) {
	model := q.model()

	var out []sortColumn

	for _, o := range q.order {
		if _, ok := o.Value.(qb.JSONValue); ok {
			return nil, fmt.Errorf(
				"%w: After seeks by columns, and a value inside a JSON column is none; "+
					"order by a column, or page with Page or Chunk",
				ErrJSONPath,
			)
		}

		column, ok := o.Value.(qb.Column)
		if !ok || column.Table != model.Table || model.Column(column.Name) == nil {
			return nil, fmt.Errorf("%w: order by columns of the queried table", ErrCursor)
		}

		// No comparison matches NULL, so seek tests for it, and needs to know
		// where the NULL rows are: by default PostgreSQL puts them after every
		// value, and the other databases before.
		f := model.Column(column.Name)
		nulls := qb.NullsDefault

		if canBeNull(f) {
			if o.Nulls == qb.NullsDefault {
				return nil, fmt.Errorf(
					"%w: %s can be NULL, and each database puts NULLs in its own place: "+
						"order it with NullsFirst or NullsLast",
					ErrCursor,
					f.Short,
				)
			}

			nulls = o.Nulls
		}

		out = append(out, sortColumn{f, o.Desc, nulls})
	}

	if len(model.Keys) == 0 {
		return nil, noKey(model)
	}

	for _, key := range model.Keys {
		if !slices.ContainsFunc(out, func(c sortColumn) bool { return c.field == key }) {
			out = append(out, sortColumn{field: key})
		}
	}

	return out, nil
}

// After returns the page following cursor, which is empty for the first page.
// Rows added meanwhile do not shift it. With an index on the ordering and the
// key, a page costs about the same however deep it is. Two orderings still cost
// more with depth: one whose first column has the same value in many rows, and
// one that places its first column's NULLs last.
//
// The key breaks ties in ascending order. For the newest first, end with
// ThenByDesc on the key, so that every database can read one index backwards:
//
//	db.Posts.OrderByDesc(&Posts.CreatedAt).ThenByDesc(&Posts.ID).After(ctx, cursor, 20)
//
// The ordering must use columns of this table. A column that can hold NULL, as a
// pointer or sql.Null field can unless its column is configured NotNull, needs
// NullsFirst or NullsLast, since databases put NULLs in
// different places, and returns ErrCursor without:
//
//	db.Posts.Order(ant.Col(&Posts.PublishedAt).Desc().NullsLast()).After(ctx, cursor, 20)
//
// Pass Next from the previous page to continue, with the same ordering: a cursor
// from another one returns ErrCursor. The cursor is made of the ordering and the
// key, so those columns are read even if Column or Omit left them out. A cursor holds a place and no count of the rows before it, so a
// query with a Limit or Offset is refused.
func (q *Query[T]) After[Ctx context.Context](
	ctx Ctx,
	cursor string,
	size int,
) (*CursorPage[T], error) {
	return pageAfter[T](ctx, &q.core, cursor, size)
}

// pageAfter returns the page of q, a query of T, that follows cursor.
func pageAfter[T any](
	ctx context.Context,
	q *untyped,
	cursor string,
	size int,
) (*CursorPage[T], error) {
	rows, next, err := q.after(ctx, cursor, size)
	if err != nil {
		return nil, err
	}

	items, _ := typed[T](rows, nil)

	return &CursorPage[T]{Items: items, Next: next}, nil
}

// after returns the rows of the page after cursor, and the cursor of the next one.
func (q *untyped) after(
	ctx context.Context,
	cursor string,
	size int,
) ([]unsafe.Pointer, string, error) {
	if size < 1 {
		return nil, "", fmt.Errorf("%w: page size %d; sizes start at 1", ErrPaging, size)
	}

	if q.limit != nil || q.offset != nil {
		return nil, "", fmt.Errorf(
			"%w: After pages the whole query, without Limit or Offset",
			ErrCursor,
		)
	}

	columns, err := q.keyset()
	if err != nil {
		return nil, "", err
	}

	n := q.clone()

	n.order = make([]qb.Order, len(columns))

	for i, c := range columns {
		n.order[i] = qb.Order{Value: q.sources[0].col(c.field), Desc: c.desc, Nulls: c.nulls}

		n.need(c.field)
	}

	if cursor != "" {
		values, err := decodeCursor(cursor, columns)
		if err != nil {
			return nil, "", err
		}

		n.where = append(n.where, seek(q.sources[0], columns, values))
	}

	n.limit = n.paging("Limit", size+1)

	items, err := n.all(ctx)
	if err != nil || len(items) <= size {
		return items, "", err
	}

	items = items[:size]

	next, err := encodeCursor(columns, items[size-1])
	if err != nil {
		return nil, "", err
	}

	return items, next, nil
}

// seek returns the condition for rows after values:
//
//	a >= x AND ((a > x) OR (a = x AND b > y))
//
// The part after AND says it all, but PostgreSQL, SQLite and SQL Server seek to
// no place in an index for an OR, and read every row before the page. The bound
// in front gives them the place (decision 275). A NULL in a column that can hold
// one is matched by IS NULL, and placed where the column's NullsFirst or
// NullsLast says.
func seek(s source, columns []sortColumn, values []any) qb.Cond {
	var (
		branches []qb.Cond
		equal    []qb.Cond // the columns so far hold the cursor's values
	)

	for i, c := range columns {
		column := s.col(c.field)
		null := c.nulls != qb.NullsDefault && isNull(values[i])

		if past := c.past(column, values[i], null); past != nil {
			branches = append(branches, qb.And{Children: append(slices.Clip(equal), past)})
		}

		if null {
			equal = append(equal, qb.IsNull{Left: column})
		} else {
			equal = append(
				equal,
				qb.Compare{Left: column, Op: qb.OpEq, Right: fieldParam(c.field, values[i])},
			)
		}
	}

	after := qb.Or{Children: branches}

	if len(branches) == 1 {
		return after
	}

	first := columns[0]
	null := first.nulls != qb.NullsDefault && isNull(values[0])

	if from := first.from(s.col(first.field), values[0], null); from != nil {
		return qb.And{Children: []qb.Cond{from, after}}
	}

	return after
}

// from returns the condition for a value of the column at v or after it in the
// ordering, or nil if that is no single range of an index: the NULLs that go
// last come after every value, and every value after the NULLs that go first.
func (c sortColumn) from(column qb.Expr, v any, null bool) qb.Cond {
	switch {
	case null && c.nulls == qb.NullsLast:
		return qb.IsNull{Left: column}
	case null, c.nulls == qb.NullsLast:
		return nil
	}

	op := qb.OpGte

	if c.desc {
		op = qb.OpLte
	}

	return qb.Compare{Left: column, Op: op, Right: fieldParam(c.field, v)}
}

// past returns the condition for a value of the column that comes after v in
// the ordering, or nil if none does, as after a NULL that goes last.
func (c sortColumn) past(column qb.Expr, v any, null bool) qb.Cond {
	switch {
	case null && c.nulls == qb.NullsFirst:
		return qb.IsNull{Left: column, Negate: true}
	case null:
		return nil
	}

	op := qb.OpGt

	if c.desc {
		op = qb.OpLt
	}

	beyond := qb.Compare{Left: column, Op: op, Right: fieldParam(c.field, v)}

	if c.nulls == qb.NullsLast {
		return qb.Or{Children: []qb.Cond{beyond, qb.IsNull{Left: column}}}
	}

	return beyond
}
