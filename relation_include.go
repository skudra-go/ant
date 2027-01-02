package ant

import (
	"context"
	"fmt"
	"iter"
	"math"
	"slices"
	"strings"
	"unicode"
	"unsafe"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/track"
	"github.com/skudra-go/ant/qb"
)

// loadBatch caps the keys in one statement, well under PostgreSQL's limit of
// 65535 parameters.
const loadBatch = 10000

// keyedRead is a SELECT of the rows of some keys, rendered.
type keyedRead struct {
	stmt *qb.Select
	text string
	args []any
	keys []any
}

func (s *state) keyBatchSize() int {
	syntax := dialect.SyntaxOf(s.dialect)
	if syntax.NoArrayParams {
		return min(loadBatch, syntax.ParameterLimit())
	}

	return loadBatch
}

func (s *state) renderKeyed(ctx context.Context, keys []any, stmt *qb.Select) (keyedRead, error) {
	stmt = s.heldLock(ctx, stmt).(*qb.Select)

	text, args, err := s.render(ctx, stmt)
	if err != nil {
		return keyedRead{}, err
	}

	return keyedRead{
		stmt: stmt,
		text: text,
		args: args,
		keys: keys,
	}, nil
}

// keyedReads renders the SELECTs that build makes of keys, each of as many as fit
// in one statement with the values it binds besides them (#811).
func (s *state) keyedReads(
	ctx context.Context,
	keys []any,
	build func(batch []any) *qb.Select,
) iter.Seq2[keyedRead, error] {
	return func(yield func(keyedRead, error) bool) {
		size := s.keyBatchSize()

		for len(keys) > 0 {
			read, err := s.renderKeys(ctx, keys[:min(size, len(keys))], build)
			if !yield(read, err) || err != nil {
				return
			}

			size = len(read.keys)
			keys = keys[size:]
		}
	}
}

// renderKeys renders the SELECT that build makes of keys, or of the first of them
// if all would pass the database's parameter limit. A SELECT whose other values
// pass it alone, or that no longer shrinks since its keys are bound as one array,
// is left for the database to refuse.
func (s *state) renderKeys(
	ctx context.Context,
	keys []any,
	build func(batch []any) *qb.Select,
) (keyedRead, error) {
	limit := dialect.SyntaxOf(s.dialect).ParameterLimit()

	for bound := math.MaxInt; ; {
		read, err := s.renderKeyed(ctx, keys, build(keys))
		if err != nil {
			return keyedRead{}, err
		}

		over := len(read.args) - limit
		if over <= 0 || len(keys) == 1 || len(read.args) >= bound {
			return read, nil
		}

		bound = len(read.args)
		keys = keys[:max(1, len(keys)-over)]
	}
}

// queryKeyed runs read where the context's queries run.
func (s *state) queryKeyed(ctx context.Context, read keyedRead) (exec.Rows, error) {
	return s.reader(ctx, read.stmt).
		QueryContext(s.withTable(ctx, tableOf(read.stmt)), read.text, read.args...)
}

// partitionColumn numbers rows per parent for a limited include.
const partitionColumn = "ant_row"

// include loads one relation for a set of parent entities.
// The tracked argument is false when the parents are not tracked, so that their
// related rows are not either, whatever order the builder calls came in.
type include struct {
	load     func(ctx context.Context, parents []unsafe.Pointer, tracked bool) error
	relation *meta.Relation
	// reads are the parent's fields the load works from, which the parent query
	// reads whatever Column and Omit say.
	reads []*meta.Field
}

// newInclude returns the include of r, which matches rows through link.
func newInclude(
	r *meta.Relation,
	link meta.Link,
	load func(ctx context.Context, parents []unsafe.Pointer, tracked bool) error,
) include {
	reads := []*meta.Field{link.Local}

	if f := r.MorphField; f != nil && r.Owner.Has(f) {
		reads = append(reads, f)
	}

	return include{load: load, relation: r, reads: reads}
}

// Include loads a one-to-many relation in one extra query per relation, however
// many parents there are. Parents with no related rows get an empty slice, so a
// nil slice always means the relation was not loaded.
//
// The optional function shapes the related query. It can filter, order, and
// limit, per parent, and call Include again for nested relations:
//
//	db.Users.Include(&Users.Posts, func(q *ant.Query[Post]) *ant.Query[Post] {
//		return q.Where(ant.Eq(&Posts.Published, true)).OrderByDesc(&Posts.ID).Limit(3)
//	})
func (q *Query[T]) Include[R any](rel *[]R, shape ...func(*Query[R]) *Query[R]) *Query[T] {
	n := q.next()

	inc, err := manyInclude(n.core.state, rel, shape, n.core.noTracking)
	if err != nil {
		n.core.fail(err)

		return n
	}

	n.core.refs = append(n.core.refs, inc.owner)
	n.core.includes = append(n.core.includes, inc.include)

	return n
}

// IncludeOne loads a many-to-one or one-to-one relation in one extra query. An
// unmatched relation stays nil. Parents with the same related row share one
// value. See Include for the optional function.
func (q *Query[T]) IncludeOne[R any](rel **R, shape ...func(*Query[R]) *Query[R]) *Query[T] {
	n := q.next()

	inc, err := oneInclude(n.core.state, rel, shape, n.core.noTracking)
	if err != nil {
		n.core.fail(err)

		return n
	}

	n.core.refs = append(n.core.refs, inc.owner)
	n.core.includes = append(n.core.includes, inc.include)

	return n
}

type ownedInclude struct {
	include
	owner *meta.Model
}

func shaped[R any](s *state, shape []func(*Query[R]) *Query[R], noTracking bool) *Query[R] {
	sub := newQuery[R](s)
	sub.core.noTracking = noTracking

	for _, f := range shape {
		sub = f(sub)
	}

	return sub
}

func manyInclude[R any](
	s *state,
	rel *[]R,
	shape []func(*Query[R]) *Query[R],
	noTracking bool,
) (ownedInclude, error) {
	r, link, err := linkOf(pointerTo(rel))
	if err != nil {
		return ownedInclude{}, err
	}

	sub := scoped(&shaped(s, shape, noTracking).core, r)
	load := func(ctx context.Context, parents []unsafe.Pointer, tracked bool) error {
		return loadMany(ctx, r, link, untrackedUnless(sub, tracked), parents)
	}

	return ownedInclude{newInclude(r, link, load), r.Owner}, nil
}

func oneInclude[R any](
	s *state,
	rel **R,
	shape []func(*Query[R]) *Query[R],
	noTracking bool,
) (ownedInclude, error) {
	r, link, err := linkOf(pointerTo(rel))
	if err != nil {
		return ownedInclude{}, err
	}

	sub := scoped(&shaped(s, shape, noTracking).core, r)

	if r.Pick != nil {
		sub = sub.clone()
		sub.order = pickOrder(r, link)
		sub.limit = new(1)
	}

	load := func(ctx context.Context, parents []unsafe.Pointer, tracked bool) error {
		return loadOne(ctx, r, link, untrackedUnless(sub, tracked), parents)
	}

	return ownedInclude{newInclude(r, link, load), r.Owner}, nil
}

// pickOrder returns the order whose first row r picks: its own, and then the key,
// so that every way to read the relation picks the same one of two that tie.
func pickOrder(r *meta.Relation, link meta.Link) []qb.Order {
	order := []qb.Order{*r.Pick}

	for _, key := range link.Target.Keys {
		// SQL Server refuses a column twice in an ORDER BY.
		if column := link.Target.ColumnOf(key); column != r.Pick.Value {
			order = append(order, qb.Order{Value: column})
		}
	}

	return order
}

// scoped applies a relation's scope to a query of its target. A morph condition
// on the owner's side does not belong there, and is applied to the parents instead.
func scoped(sub *untyped, r *meta.Relation) *untyped {
	if len(r.Scope) == 0 {
		return sub
	}

	n := sub.clone()

	for _, c := range r.Scope {
		if !ownerSide(r, c) {
			n.where = append(n.where, c)
		}
	}

	return n
}

// ownerSide reports whether a scope condition is on the relation's owner.
func ownerSide(r *meta.Relation, c qb.Cond) bool {
	compare, ok := qb.CompareOf(c)
	if !ok {
		return false
	}

	column, ok := compare.Left.(qb.Column)

	return ok && r.MorphField != nil && r.Owner.Has(r.MorphField) &&
		column.Table == r.Owner.Table &&
		column.Name == r.MorphField.Column
}

// morphParents keeps the parents whose polymorphic type is this relation's.
func morphParents(r *meta.Relation, parents []unsafe.Pointer) []unsafe.Pointer {
	f := r.MorphField
	if f == nil || !r.Owner.Has(f) {
		return parents
	}

	return slices.DeleteFunc(slices.Clone(parents), func(p unsafe.Pointer) bool {
		return f.Value(p).Interface() != r.MorphValue
	})
}

func untrackedUnless(sub *untyped, tracked bool) *untyped {
	if tracked {
		return sub
	}

	n := sub.clone()
	n.noTracking = true

	return n
}

// parentKeys groups the parents of an include by the key their related rows
// refer to. A parent is known by its place among them, so that what is gathered
// for each is kept in a slice and not in a map.
type parentKeys struct {
	// index holds the place in keys of each key, and ints that of each int64, as
	// most are, which is found with nothing put on the heap.
	index map[any]int32
	ints  map[int64]int32
	keys  []any // in first-seen order
	// parents holds the places of the parents with each key.
	parents [][]int32
	// loose holds the places of the text keys by their looseText, made once
	// all keys are in, when a row first matches none of them exactly.
	loose [2]map[string][]int32
}

// groupByKey groups parents by the value of field. Parents with a NULL key are
// left out.
func groupByKey(field *meta.Field, parents []unsafe.Pointer) *parentKeys {
	g := &parentKeys{
		keys:    make([]any, 0, len(parents)),
		parents: make([][]int32, 0, len(parents)),
	}

	// Most keys have one parent, so each group starts as one cell of a block
	// that is as long as the parents, with no room to grow: a second parent with
	// the same key copies the group out on append.
	cells := make([]int32, len(parents))

	for i, p := range parents {
		key, ok := field.Key(p)
		if !ok {
			continue
		}

		at, seen := g.find(key)
		if !seen {
			at = g.add(key, len(parents))
			g.parents[at] = cells[i : i : i+1]
		}

		g.parents[at] = append(g.parents[at], int32(i))
	}

	return g
}

// find returns the place of key.
func (g *parentKeys) find(key any) (int32, bool) {
	if n, ok := key.(int64); ok {
		at, seen := g.ints[n]

		return at, seen
	}

	at, seen := g.index[key]

	return at, seen
}

// add gives a new key a place, with no parents yet. most is how many keys there
// may be.
func (g *parentKeys) add(key any, most int) int32 {
	at := int32(len(g.keys))
	g.keys = append(g.keys, key)
	g.parents = append(g.parents, nil)

	if n, ok := key.(int64); ok {
		if g.ints == nil {
			g.ints = make(map[int64]int32, most)
		}

		g.ints[n] = at

		return at
	}

	if g.index == nil {
		g.index = make(map[any]int32, most)
	}

	g.index[key] = at

	return at
}

// of returns the places of the parents whose key field holds in a related row.
func (g *parentKeys) of(field *meta.Field, row unsafe.Pointer) []int32 {
	if n, ok, fast := field.IntKey(row); fast {
		if !ok {
			return nil
		}

		if at, seen := g.ints[n]; seen {
			return g.parents[at]
		}

		return nil
	}

	key, ok := field.Key(row)
	if !ok {
		return nil
	}

	return g.match(key)
}

// match returns the places of the parents with key, a key of a row the database
// read for one of g's keys. It compared them by the column's collation, which
// can ignore case and trailing spaces, as MySQL's, MariaDB's and SQL Server's do
// by default. So a text key that is none of g's exactly is the one it equals
// without regard to case, or else to trailing spaces as well (#733).
func (g *parentKeys) match(key any) []int32 {
	if at, seen := g.find(key); seen {
		return g.parents[at]
	}

	text, ok := key.(string)
	if !ok {
		return nil
	}

	if places := g.loosePlaces(text); len(places) > 0 {
		return g.parentsAt(places)
	}

	return nil
}

// loosePlaces returns the places of the keys that text equals without regard to
// case, or else to trailing spaces as well.
func (g *parentKeys) loosePlaces(text string) []int32 {
	if g.loose[0] == nil {
		g.loose = looseIndex(g.keys)
	}

	for i, loose := range looseText(text) {
		if places := g.loose[i][loose]; len(places) > 0 {
			return places
		}
	}

	return nil
}

// parentsAt returns the places of the parents of the keys at places.
func (g *parentKeys) parentsAt(places []int32) []int32 {
	if len(places) == 1 {
		return g.parents[places[0]]
	}

	var out []int32

	for _, at := range places {
		out = append(out, g.parents[at]...)
	}

	return out
}

// looseText returns text as a collation that ignores case compares it, and as
// one that ignores trailing spaces as well.
func looseText(text string) [2]string {
	folded := strings.Map(foldCase, text)

	return [2]string{folded, strings.TrimRight(folded, " ")}
}

// foldCase maps letters that differ only in case to the same one.
func foldCase(r rune) rune { return unicode.ToLower(unicode.ToUpper(r)) }

// looseIndex returns the places of the text keys among keys by each of their
// looseText.
func looseIndex(keys []any) [2]map[string][]int32 {
	index := [2]map[string][]int32{{}, {}}

	for at, key := range keys {
		if text, ok := key.(string); ok {
			for i, loose := range looseText(text) {
				index[i][loose] = append(index[i][loose], int32(at))
			}
		}
	}

	return index
}

// textKey returns the key field holds in row, if it is text.
func textKey(field *meta.Field, row unsafe.Pointer) (string, bool) {
	key, ok := field.Key(row)
	if !ok {
		return "", false
	}

	text, ok := key.(string)

	return text, ok
}

// looseMatches finds the text keys in groups that no row was matched to, though
// the key of one of rows equals one without regard to case or trailing spaces.
// Whether the database took the two for the same depends on the column's
// collation, so it asks the database, in one more statement for those keys. It
// returns, for each of rows, the places of the parents it matched that way, or
// nil if there are none. A load needs it when the keys in groups are not unique
// among the parents, as foreign keys are not, so that a row that matched one
// key exactly may have matched others too (#733).
func looseMatches(
	ctx context.Context,
	sub *untyped,
	field *meta.Field,
	groups *parentKeys,
	rows []unsafe.Pointer,
	secret bool,
) ([][]int32, error) {
	if len(groups.keys) == 0 || len(rows) == 0 {
		return nil, nil
	}

	// The keys of one field are all of one kind.
	if _, ok := groups.keys[0].(string); !ok {
		return nil, nil
	}

	hit := make([]bool, len(groups.keys))

	for _, row := range rows {
		text, ok := textKey(field, row)
		if !ok {
			continue
		}

		if at, seen := groups.find(text); seen {
			hit[at] = true

			continue
		}

		for _, at := range groups.loosePlaces(text) {
			hit[at] = true
		}
	}

	var missed map[string][]int32

	for at, key := range groups.keys {
		text, ok := key.(string)
		if !ok || hit[at] || len(groups.parents[at]) == 0 {
			continue
		}

		if missed == nil {
			missed = map[string][]int32{}
		}

		loose := looseText(text)[1]
		missed[loose] = append(missed[loose], int32(at))
	}

	var (
		asked []int32
		keys  []any
	)

	for _, row := range rows {
		if len(missed) == 0 {
			break
		}

		text, ok := textKey(field, row)
		if !ok {
			continue
		}

		loose := looseText(text)[1]
		for _, at := range missed[loose] {
			asked = append(asked, at)
			keys = append(keys, groups.keys[at])
		}

		delete(missed, loose)
	}

	if len(asked) == 0 {
		return nil, nil
	}

	foundKeys, err := looseKeys(ctx, sub, field, keys, secret)
	if err != nil {
		return nil, err
	}

	byLoose := looseIndex(foundKeys)

	// The keys of rows each asked parent was matched to: those that equal its
	// own without regard to case, or else to trailing spaces as well.
	matched := map[any][]int32{}

	for _, at := range asked {
		for i, loose := range looseText(groups.keys[at].(string)) {
			if places := byLoose[i][loose]; len(places) > 0 {
				for _, f := range places {
					matched[foundKeys[f]] = append(matched[foundKeys[f]], at)
				}

				break
			}
		}
	}

	var extra [][]int32

	for i, row := range rows {
		key, ok := field.Key(row)
		if !ok || len(matched[key]) == 0 {
			continue
		}

		if extra == nil {
			extra = make([][]int32, len(rows))
		}

		for _, at := range matched[key] {
			extra[i] = append(extra[i], groups.parents[at]...)
		}
	}

	return extra, nil
}

// looseKeys reads the keys the database matches to keys, by the column's
// collation. It reads the key column alone and builds no entity, so AfterLoad
// does not run on a row that holds nothing else, and a hook that checks another
// column cannot fail the load. The include's order, distinct, limit and offset
// stay off: a key read does not need them, and PostgreSQL, MySQL and SQL Server
// refuse an order by a column a DISTINCT select of the key alone does not read
// (#733).
func looseKeys(
	ctx context.Context,
	sub *untyped,
	field *meta.Field,
	keys []any,
	secret bool,
) ([]any, error) {
	if err := sub.readyToRead(); err != nil {
		return nil, err
	}

	build := func(batch []any) *qb.Select {
		q := sub.clone()
		q.selected = []*meta.Field{field}
		q.omitted, q.computed, q.includes, q.inJoin = nil, nil, nil, nil
		q.distinct = false
		q.order = nil
		q.limit, q.offset = nil, nil
		q.group, q.having = nil, nil

		q.where = append(
			q.where,
			qb.In{Left: q.sources[0].col(field), Values: boundKeys(batch, secret), Array: true},
		)

		return q.statement(q.selection())
	}

	var found []any

	for read, err := range sub.state.keyedReads(ctx, keys, build) {
		if err != nil {
			return nil, err
		}

		rows, err := sub.state.queryKeyed(ctx, read)
		if err != nil {
			return nil, err
		}

		ctx = sub.state.ownRead(ctx)

		pairs, err := collectKeys(rows, field)
		if err != nil {
			return nil, err
		}

		for _, pair := range pairs {
			if !slices.Contains(found, pair[0]) {
				found = append(found, pair[0])
			}
		}
	}

	return found, nil
}

// boundKeys returns keys as the values of an IN. They are bound from one block,
// by pointer, which puts each in its qb.Expr with no allocation, unless secret has
// them hidden from logs.
func boundKeys(keys []any, secret bool) []qb.Expr {
	// One key, as the parent of a Find has, fits in one allocation.
	if len(keys) == 1 {
		one := &struct {
			values [1]qb.Expr
			param  qb.Param
		}{param: hidden(keys[0], secret)}

		one.values[0] = &one.param

		return one.values[:]
	}

	values := make([]qb.Expr, len(keys))
	params := make([]qb.Param, len(keys))

	for i, k := range keys {
		params[i] = hidden(k, secret)
		values[i] = &params[i]
	}

	return values
}

// fetchRelated returns the rows of sub whose column field is one of keys, which
// secret has hidden from logs, and whether one statement reads them all. With
// whole set, it reads nothing when one statement does not.
func fetchRelated(
	ctx context.Context,
	sub *untyped,
	field *meta.Field,
	keys []any,
	secret bool,
	whole bool,
) ([]unsafe.Pointer, bool, error) {
	if err := sub.readyToRead(); err != nil {
		return nil, false, err
	}

	q := sub.clone()
	q.need(field)

	build := func(batch []any) *qb.Select {
		return q.whereRelated(field, qb.In{Values: boundKeys(batch, secret), Array: true})
	}

	if whole && len(keys) > 0 {
		if len(keys) > q.state.keyBatchSize() {
			return nil, false, nil
		}

		read, err := q.state.renderKeyed(ctx, keys, build(keys))
		if err != nil || len(read.args) > dialect.SyntaxOf(q.state.dialect).ParameterLimit() {
			return nil, false, err
		}

		found, err := q.fetchKeyed(ctx, read)

		return found, true, err
	}

	var out []unsafe.Pointer

	fits := true

	for read, err := range q.state.keyedReads(ctx, keys, build) {
		if err != nil {
			return nil, false, err
		}

		fits = len(read.keys) == len(keys)

		found, err := q.fetchKeyed(ctx, read)
		if err != nil {
			return nil, false, err
		}

		out = append(out, found...)
		ctx = q.state.ownRead(ctx)
	}

	return out, fits, nil
}

// whereRelated returns the SELECT of the rows of q whose column field is in what
// in lists, with the includes q joins.
func (q *untyped) whereRelated(field *meta.Field, in qb.In) *qb.Select {
	in.Left = q.sources[0].col(field)

	n := *q
	n.where = append(slices.Clip(q.where), in)

	stmt := n.relatedStatement(field)
	n.addJoined(stmt)

	return stmt
}

// fetchKeyed is fetch for a read of q's rows by their keys.
func (q *untyped) fetchKeyed(ctx context.Context, read keyedRead) ([]unsafe.Pointer, error) {
	return q.fetchWith(ctx, read.stmt.Limit, func(ctx context.Context) (exec.Rows, error) {
		if q.debug {
			q.state.debugStatement(ctx, read.stmt)
		}

		return q.state.queryKeyed(ctx, read)
	})
}

// fetchOrdered returns the rows of sub that links pairs with the parents in
// groups, and the parents of each row, for related rows whose keys take more
// than one statement. Read by their keys, the rows of one parent would come from
// several statements, each in order only by itself, and Go can't sort them as
// the database's collation does (#725). So each statement reads all the rows of
// some parents, and a row that belongs to parents in two statements comes twice.
// secret hides the keys from logs.
func fetchOrdered(
	ctx context.Context,
	sub *untyped,
	links *pivotLinks,
	groups *parentKeys,
	secret bool,
) ([]unsafe.Pointer, [][]int32, error) {
	if err := sub.readyToRead(); err != nil {
		return nil, nil, err
	}

	q := sub.clone()
	q.need(links.field)

	// Of each pair, only the key of the related row, in no order.
	build := func(batch []any) *qb.Select {
		pairs := links.pairs(boundKeys(batch, secret))
		pairs.Columns, pairs.Order = pairs.Columns[1:], nil

		return q.whereRelated(links.field, qb.In{Sub: pairs})
	}

	var (
		out     []unsafe.Pointer
		owners  [][]int32
		batchOf []map[int32]bool
		first   int
	)

	for read, err := range q.state.keyedReads(ctx, groups.keys, build) {
		if err != nil {
			return nil, nil, err
		}

		reads := make(map[int32]bool, len(read.keys))

		for _, parents := range groups.parents[first : first+len(read.keys)] {
			for _, p := range parents {
				reads[p] = true
			}
		}

		first += len(read.keys)

		found, err := q.fetchKeyed(ctx, read)
		if err != nil {
			return nil, nil, err
		}

		for _, row := range found {
			var of []int32

			for _, p := range links.of(links.field, row) {
				if reads[p] {
					of = append(of, p)
				}
			}

			out = append(out, row)
			owners = append(owners, of)
			batchOf = append(batchOf, reads)
		}

		ctx = q.state.ownRead(ctx)
	}

	// A row read by two batches is in out twice. Loose parents are found before
	// the batch filter, so each copy goes only to the parents of its own batch.
	extra, err := looseMatches(ctx, sub, links.field, links.parentKeys, out, secret)
	if err != nil {
		return nil, nil, err
	}

	for i := range extra {
		for _, p := range extra[i] {
			if batchOf[i][p] && !slices.Contains(owners[i], p) {
				owners[i] = append(owners[i], p)
			}
		}
	}

	return out, owners, nil
}

// relatedStatement applies Limit and Offset per parent, using row numbers.
func (q *untyped) relatedStatement(field *meta.Field) *qb.Select {
	if q.limit == nil && q.offset == nil {
		return q.statement(q.selection())
	}

	inner := q.statement(append(q.selection(), q.numbered(q.sources[0].col(field))))

	return q.window(inner, []qb.Selected{{Value: qb.Star{}}})
}

// partitionAlias names the numbered rows of a limited include.
const partitionAlias = "ant_partition"

// numbered returns a column that numbers q's rows in q's order, starting again
// for each value of parent. With no order, it numbers them in key order,
// which keeps the same rows on every database (#400). A model with no key has no
// such order, so which of its rows are kept is the database's choice, as for a
// plain Limit.
func (q *untyped) numbered(parent qb.Expr) qb.Selected {
	order := q.order

	if len(order) == 0 {
		keys := q.model().Keys
		order = make([]qb.Order, len(keys))

		for i, key := range keys {
			order[i] = qb.Order{Value: q.sources[0].col(key)}
		}
	}

	return qb.Selected{
		Value: qb.Func{
			Name: "ROW_NUMBER",
			Over: &qb.Window{
				PartitionBy: []qb.Expr{parent},
				OrderBy:     order,
			},
		},
		Alias: partitionColumn,
	}
}

// window reads columns of the rows of inner that q's Limit and Offset keep for
// each parent, by the numbers numbered gave them, in that order.
func (q *untyped) window(inner *qb.Select, columns []qb.Selected) *qb.Select {
	inner.Order, inner.Limit, inner.Offset = nil, nil, nil

	number := qb.Column{Alias: partitionAlias, Name: partitionColumn}
	skipped := 0

	if q.offset != nil {
		skipped = *q.offset
	}

	outer := &qb.Select{
		Columns: columns,
		From:    qb.Source{Sub: inner, Alias: partitionAlias},
		Where:   []qb.Cond{qb.Compare{Left: number, Op: qb.OpGt, Right: qb.Param{Value: skipped}}},
		Order:   []qb.Order{{Value: number}},
	}

	if q.limit != nil {
		outer.Where = append(
			outer.Where,
			qb.Compare{Left: number, Op: qb.OpLte, Right: qb.Param{Value: skipped + *q.limit}},
		)
	}

	return outer
}

func slot[V any](parent unsafe.Pointer, r *meta.Relation) *V {
	return (*V)(unsafe.Add(parent, r.Offset))
}

// pivotLinks holds the parents by a key of their related rows, as read through a
// join table.
type pivotLinks struct {
	*parentKeys
	// field holds the key in the related model.
	field *meta.Field
	// pairs returns the statement that reads the key of each parent in values with
	// those of its related rows.
	pairs func(values []qb.Expr) *qb.Select
}

// loadPivot maps each related row to its parents, through the join table.
//
// With no Limit or Offset the key is the one the join table refers to, read
// from the join table alone. With one, which rows a parent keeps depends on the
// related query's conditions and order, and a row can be kept for one parent
// and not for another. So the join table is joined to the related query, the
// rows are numbered for each parent there, and the key is the related row's
// own, which says which rows were kept: through a table in between, many
// related rows share the key that refers to it.
func loadPivot(
	ctx context.Context,
	sub *untyped,
	r *meta.Relation,
	link meta.Link,
	groups *parentKeys,
) (*pivotLinks, error) {
	if sub.state == nil {
		return nil, ErrNotOpen
	}

	p := r.Pivot

	model, err := sub.state.pivots.model(p)
	if err != nil {
		return nil, err
	}

	field := link.Foreign
	limited := sub.limit != nil || sub.offset != nil

	if limited {
		if err := sub.readyToRead(); err != nil {
			return nil, err
		}

		if field = link.Target.Key(); field == nil {
			return nil, fmt.Errorf(
				"%w: Limit and Offset on %s.%s need a single-column key on %s",
				ErrNoKey,
				r.Owner.Type.Name(),
				r.Name,
				link.Target.Type.Name(),
			)
		}
	}

	targets := &parentKeys{}
	filters := modelFilters(source{model: model}, nil)

	pairs := func(values []qb.Expr) *qb.Select {
		if limited {
			return sub.pivotWindow(p, model, link, field, values)
		}

		local := qb.Column{Table: p.Table, Name: p.Local}

		return &qb.Select{
			Columns: []qb.Selected{
				{Value: local},
				{Value: qb.Column{Table: p.Table, Name: p.Foreign}},
			},
			From: qb.Source{Table: p.Table},
			Where: append(
				[]qb.Cond{qb.In{Left: local, Values: values, Array: true}},
				filters...,
			),
		}
	}

	build := func(batch []any) *qb.Select { return pairs(boundKeys(batch, link.Sensitive())) }

	for read, err := range sub.state.keyedReads(ctx, groups.keys, build) {
		if err != nil {
			return nil, err
		}

		rows, err := sub.state.queryKeyed(ctx, read)
		if err != nil {
			return nil, err
		}

		ctx = sub.state.ownRead(ctx)

		found, err := collectKeys(rows, link.Local, field)
		if err != nil {
			return nil, err
		}

		for _, pair := range found {
			local, key := pair[0], pair[1]

			at, seen := targets.find(key)
			if !seen {
				at = targets.add(key, len(found))
			}

			targets.parents[at] = append(targets.parents[at], groups.match(local)...)
		}
	}

	return &pivotLinks{parentKeys: targets, field: field, pairs: pairs}, nil
}

// pivotWindow returns the statement that pairs each parent in values with the
// key of the related rows that q's Limit and Offset keep for it.
func (q *untyped) pivotWindow(
	p *meta.Pivot,
	model *meta.Model,
	link meta.Link,
	key *meta.Field,
	values []qb.Expr,
) *qb.Select {
	const (
		pivot  = "ant_pivot"
		parent = "ant_parent"
		row    = "ant_key"
	)

	owner := qb.Column{Alias: pivot, Name: p.Local}
	root := q.sources[0]

	inner := q.statement([]qb.Selected{
		{Value: owner, Alias: parent},
		{Value: root.col(key), Alias: row},
		q.numbered(owner),
	})

	inner.Joins = append(slices.Clip(inner.Joins), qb.Join{
		Kind:   qb.InnerJoin,
		Source: pivotSource(p, pivot, modelFilters(source{model: model}, nil)),
		On: []qb.Cond{
			qb.Compare{
				Left:  qb.Column{Alias: pivot, Name: p.Foreign},
				Op:    qb.OpEq,
				Right: root.col(link.Foreign),
			},
		},
	})

	inner.Where = append(slices.Clip(inner.Where), qb.In{Left: owner, Values: values, Array: true})

	return q.window(inner, []qb.Selected{
		{Value: qb.Column{Alias: partitionAlias, Name: parent}},
		{Value: qb.Column{Alias: partitionAlias, Name: row}},
	})
}

// distinct drops repeated parents, as from Load given one entity twice, so that
// each gets its related rows once.
func distinct(parents []unsafe.Pointer) []unsafe.Pointer {
	// The rows of one query lie in memory in the order they were read, mostly.
	rising := true

	for i := 1; i < len(parents) && rising; i++ {
		rising = uintptr(parents[i-1]) < uintptr(parents[i])
	}

	if rising {
		return parents
	}

	seen := make(map[unsafe.Pointer]bool, len(parents))

	return slices.DeleteFunc(slices.Clone(parents), func(p unsafe.Pointer) bool {
		if seen[p] {
			return true
		}

		seen[p] = true

		return false
	})
}

// rowOwners tells whose the related rows of an Include are.
type rowOwners struct {
	groups *parentKeys
	// field is the field of a row that says whose it is.
	field *meta.Field
	// rows holds the parents of each row, where the key alone doesn't tell them.
	rows [][]int32
}

// of returns the parents of row, the i-th one read.
func (o rowOwners) of(i int, row unsafe.Pointer) []int32 {
	if o.rows != nil {
		return o.rows[i]
	}

	return o.groups.of(o.field, row)
}

// fetchChildren returns the related rows of the parents in groups, each parent's
// in the order sub asks for, and whose they are.
func fetchChildren(
	ctx context.Context,
	r *meta.Relation,
	link meta.Link,
	sub *untyped,
	groups *parentKeys,
) ([]unsafe.Pointer, rowOwners, error) {
	owners := rowOwners{groups: groups, field: link.Foreign}

	if r.Pivot != nil {
		links, err := loadPivot(ctx, sub, r, link, groups)
		if err != nil {
			return nil, owners, err
		}

		// The join table's query applied them, for each parent.
		sub = sub.clone()
		sub.limit, sub.offset = nil, nil

		owners.groups, owners.field = links.parentKeys, links.field

		ordered := len(sub.order) > 0

		children, fits, err := fetchRelated(
			ctx,
			sub,
			links.field,
			links.keys,
			link.Sensitive(),
			ordered,
		)

		switch {
		case err != nil || fits:
			return children, owners, err
		case ordered:
			children, owners.rows, err = fetchOrdered(ctx, sub, links, groups, link.Sensitive())

			return children, owners, err
		default:
			// Past one statement, a case-insensitive key read can return the same
			// related row in two batches. One copy is enough when no order was asked.
			return oneRowPerKey(children, links.field), owners, nil
		}
	}

	children, _, err := fetchRelated(ctx, sub, link.Foreign, groups.keys, link.Sensitive(), false)

	return children, owners, err
}

// oneRowPerKey keeps the first row of each key.
func oneRowPerKey(rows []unsafe.Pointer, field *meta.Field) []unsafe.Pointer {
	seen := make(map[any]bool, len(rows))
	out := rows[:0]

	for _, row := range rows {
		key, ok := field.Key(row)
		if ok && seen[key] {
			continue
		}

		if ok {
			seen[key] = true
		}

		out = append(out, row)
	}

	return out
}

// loadMany fills a one-to-many relation. Each parent's slice is built apart and
// then set in one write, so a parent never holds half of its rows, or another
// load's rows as well.
func loadMany(
	ctx context.Context,
	r *meta.Relation,
	link meta.Link,
	sub *untyped,
	parents []unsafe.Pointer,
) error {
	parents = distinct(parents)
	groups := groupByKey(link.Local, parents)

	q := sub.clone()
	q.inSlice = true

	children, whose, err := fetchChildren(ctx, r, link, q, groups)
	if err != nil {
		return err
	}

	// The parents of each row, found once.
	owners := make([][]int32, len(children))

	for i, child := range children {
		owners[i] = whose.of(i, child)
	}

	// Rows of the join table that differ in case can refer to one related row.
	// The ordered path past one batch already attached those parents, each to
	// the copy of its own batch.
	if r.Pivot != nil && whose.rows == nil {
		extra, err := looseMatches(ctx, q, whose.field, whose.groups, children, link.Sensitive())
		if err != nil {
			return err
		}

		for i := range extra {
			for _, p := range extra[i] {
				if !slices.Contains(owners[i], p) {
					owners[i] = append(owners[i], p)
				}
			}
		}
	}

	// The rows are counted for each parent first, so that each slice is cut to
	// its size from a block, not grown one row at a time: growing costs an
	// allocation for most rows and leaves up to half of a slice unused. A slice
	// with no room moves on the next append, and the tracker follows a tracked
	// element there by its key (unit.reconcile and unit.adopt).
	counts := make([]int, len(parents))
	total := 0

	for i := range children {
		total += len(owners[i])

		for _, p := range owners[i] {
			counts[p]++
		}
	}

	var (
		target = sub.sources[0]
		loaded = make([]track.Slice, len(parents))
		block  entities
		size   = target.model.Type.Size()
	)

	for i, child := range children {
		for _, p := range owners[i] {
			// A block holds the rows of many parents, as a block of entities does,
			// and is never larger than that, unless one parent needs more.
			if n := counts[p]; loaded[p].Base() == nil {
				if block.left < n {
					block = target.entities(max(n, min(total, entityBlock)))
				}

				loaded[p] = track.SliceAt(block.take(n), n)
				total -= n
				counts[p] = 0 // from here on, the rows in it
			}

			at := unsafe.Add(loaded[p].Base(), uintptr(counts[p])*size)
			target.copy(at, child)

			counts[p]++
		}
	}

	for i, p := range parents {
		// A parent with no rows gets an empty slice, which says it was loaded.
		if loaded[i].Base() == nil {
			loaded[i] = track.SliceAt(target.alloc(0), 0)
		}

		if r.Inverse != nil {
			for n := range loaded[i].Len() {
				element := unsafe.Add(loaded[i].Base(), uintptr(n)*size)
				*(*unsafe.Pointer)(r.Inverse.Slot(element)) = p
			}
		}

		*slot[track.Slice](p, r) = loaded[i]
	}

	if sub.state != nil && sub.tracked() {
		// What the elements loaded themselves is recorded on their entries.
		put := len(sub.includes) == 0 &&
			sub.state.tracker.LoadRelated(r, link.Target, parents, loaded)

		if !put {
			trackMany(sub.state, r, link, parents, sub.includes)
		}

		return nil
	}

	for _, p := range parents {
		holdUntracked(sub.state, r, link, p)
	}

	return nil
}

// holdUntracked records what relation r of a tracked parent holds after a load that
// tracks no rows, as one of some of their columns: a row taken out of r is then let go
// of, as one that was loaded whole is (#837).
func holdUntracked(s *state, r *meta.Relation, link meta.Link, parent unsafe.Pointer) {
	if s == nil || !s.settings.tracking || r.Pivot != nil && r.Pivot.ReadOnly {
		return
	}

	e := s.tracker.Get(parent)
	if e == nil {
		return
	}

	related := r.Related(parent)

	// Of a row whose key was not loaded nothing is known.
	if slices.ContainsFunc(related, func(entity unsafe.Pointer) bool {
		_, ok := link.Target.KeyOf(entity)

		return !ok || awaitsKey(link.Target, entity)
	}) {
		return
	}

	if r.Kind == meta.Many || len(related) > 0 {
		s.tracker.HoldUntracked(e, r, link.Target, related)
	}
}

// trackMany tracks each loaded element where it finally lives, and records the
// entries each parent loaded, to notice changes to the slice. The elements were
// loaded into values of their own, which are not tracked, so what their nested
// includes loaded is recorded on each element's entry here. A parent that held
// other elements before lets go of their entries, as its slice no longer holds
// them, so that an edit to one is not saved behind what it shows, unless one
// was marked by hand.
func trackMany(
	s *state,
	r *meta.Relation,
	link meta.Link,
	parents []unsafe.Pointer,
	nested []include,
) {
	for _, p := range parents {
		elements := *slot[track.Slice](p, r)

		members := make(map[any]*track.Entry, elements.Len())

		for i := range elements.Len() {
			element := unsafe.Add(elements.Base(), uintptr(i)*link.Target.Type.Size())

			entry := s.tracker.Copy(link.Target, element)
			if entry == nil {
				continue
			}

			if key, ok := link.Target.KeyOf(element); ok {
				members[key] = entry
			}

			for _, inc := range nested {
				recordLoaded(s, entry, inc.relation)
			}
		}

		if r.Pivot != nil && r.Pivot.ReadOnly {
			continue // a through relation is read, never written
		}

		e := s.tracker.Get(p)
		if e == nil {
			continue
		}

		kept := make(map[*track.Entry]bool, len(members))

		for _, entry := range members {
			kept[entry] = true
		}

		// An element marked by hand, as by Remove, keeps its mark.
		for _, old := range e.Members[r] {
			if old != nil && !kept[old] && old.State == track.Unchanged {
				s.tracker.Forget(old)
			}
		}

		e.SetMembers(r, members)
	}
}

// recordLoaded records on entry what its relation r holds, as a load of r into a
// tracked entity records it.
func recordLoaded(s *state, entry *track.Entry, r *meta.Relation) {
	link, err := linkFor(r)
	if err != nil || r.Pivot != nil && r.Pivot.ReadOnly {
		return
	}

	related := r.Related(entry.Entity)

	if slices.ContainsFunc(related, func(entity unsafe.Pointer) bool {
		return s.tracker.Get(entity) == nil
	}) {
		holdUntracked(s, r, link, entry.Entity)

		return
	}

	if r.Kind == meta.One {
		for _, entity := range related {
			if key, ok := link.Target.KeyOf(entity); ok {
				entry.SetParent(r, key)
			}
		}

		return
	}

	members := map[any]*track.Entry{}

	for _, entity := range related {
		if key, ok := link.Target.KeyOf(entity); ok {
			members[key] = s.tracker.Get(entity)
		}
	}

	entry.SetMembers(r, members)
}

func loadOne(
	ctx context.Context,
	r *meta.Relation,
	link meta.Link,
	sub *untyped,
	parents []unsafe.Pointer,
) error {
	eligible := morphParents(r, parents)

	children, owners, err := fetchChildren(ctx, r, link, sub, groupByKey(link.Local, eligible))
	if err != nil {
		return err
	}

	loaded := make([]unsafe.Pointer, len(eligible))

	for i, child := range children {
		for _, p := range owners.of(i, child) {
			if loaded[p] == nil {
				loaded[p] = child
			}
		}
	}

	// Foreign keys that differ in case can refer to one row.
	if r.Pivot != nil || link.BelongsTo {
		extra, err := looseMatches(
			ctx,
			sub,
			owners.field,
			owners.groups,
			children,
			link.Sensitive(),
		)
		if err != nil {
			return err
		}

		for i, places := range extra {
			for _, p := range places {
				if loaded[p] == nil {
					loaded[p] = children[i]
				}
			}
		}
	}

	// A row of another type in the same table has no related row of this one.
	if len(eligible) < len(parents) {
		for _, p := range parents {
			*slot[unsafe.Pointer](p, r) = nil
		}
	}

	for i, p := range eligible {
		*slot[unsafe.Pointer](p, r) = loaded[i]
	}

	if sub.state != nil && sub.tracked() {
		for _, p := range parents {
			e := sub.state.tracker.Get(p)
			if e == nil || *slot[unsafe.Pointer](p, r) == nil {
				continue
			}

			key, _ := link.Target.KeyOf(*slot[unsafe.Pointer](p, r))
			e.SetParent(r, key)
		}

		return nil
	}

	for _, p := range parents {
		holdUntracked(sub.state, r, link, p)
	}

	return nil
}

// Pointers returns pointers to the elements of values, for passing a slice of
// values to Load.
func Pointers[T any](values []T) []*T {
	out := make([]*T, len(values))

	for i := range values {
		out[i] = &values[i]
	}

	return out
}

func (t *Table[T]) run[_ Lazy](ctx context.Context, inc include, entities []*T) error {
	if _, err := t.model(); err != nil {
		return err
	}

	return t.state.include(ctx, inc, addresses(entities))
}

// include fills a relation on entities already in memory.
func (s *state) include(ctx context.Context, inc include, entities []unsafe.Pointer) error {
	if slices.Contains(entities, nil) {
		return ErrNilEntity
	}

	if len(entities) == 0 {
		return nil
	}

	ctx, release, err := s.claim(ctx, s.touchesTracker())
	if err != nil {
		return err
	}

	defer release()

	return inc.load(ctx, slices.Clone(entities), s.settings.tracking)
}

// Load fills a one-to-many relation on entities already in memory, in one extra
// query. See Include for the optional shape, passed through LoadShaped.
func (t *Table[T]) Load[R any](ctx context.Context, rel *[]R, entities ...*T) error {
	inc, err := manyInclude[R](t.state, rel, nil, t.state == nil || !t.state.settings.tracking)
	if err != nil {
		return err
	}

	return t.run(ctx, inc.include, entities)
}

// LoadOne fills a many-to-one or one-to-one relation on entities already in
// memory, in one extra query.
func (t *Table[T]) LoadOne[R any](ctx context.Context, rel **R, entities ...*T) error {
	inc, err := oneInclude[R](t.state, rel, nil, t.state == nil || !t.state.settings.tracking)
	if err != nil {
		return err
	}

	return t.run(ctx, inc.include, entities)
}

// LoadMissing is Load for only the entities whose relation is still nil.
func (t *Table[T]) LoadMissing[R any](ctx context.Context, rel *[]R, entities ...*T) error {
	ctx, missing, release, err := t.unloaded(
		ctx,
		pointerTo(rel),
		entities,
		func(r *meta.Relation, e unsafe.Pointer) bool { return *slot[[]R](e, r) == nil },
	)
	if err != nil {
		return err
	}

	defer release()

	return t.Load(ctx, rel, missing...)
}

// LoadMissingOne is LoadOne for only the entities whose relation is still nil. That
// includes those with no related row, so it asks for them again.
func (t *Table[T]) LoadMissingOne[R any](ctx context.Context, rel **R, entities ...*T) error {
	ctx, missing, release, err := t.unloaded(
		ctx,
		pointerTo(rel),
		entities,
		func(r *meta.Relation, e unsafe.Pointer) bool { return *slot[*R](e, r) == nil },
	)
	if err != nil {
		return err
	}

	defer release()

	return t.LoadOne(ctx, rel, missing...)
}

// unloaded returns the entities whose relation rel is unset. It reads the relations
// under a claim, which the caller releases once it has loaded them, so that another
// operation can't be loading them meanwhile.
func (t *Table[T]) unloaded[_ Lazy](
	ctx context.Context,
	rel fieldPointer,
	entities []*T,
	unset func(r *meta.Relation, e unsafe.Pointer) bool,
) (context.Context, []*T, func(), error) {
	r, err := relation(rel)
	if err != nil {
		return ctx, nil, nil, err
	}

	if _, err := t.model(); err != nil {
		return ctx, nil, nil, err
	}

	ctx, release, err := t.state.claim(ctx, t.state.touchesTracker())
	if err != nil {
		return ctx, nil, nil, err
	}

	var missing []*T

	for _, e := range entities {
		if e == nil {
			release()

			return ctx, nil, nil, ErrNilEntity
		}

		if unset(r, unsafe.Pointer(e)) {
			missing = append(missing, e)
		}
	}

	return ctx, missing, release, nil
}

// Related returns a query for the rows related to entity through a one-to-many or
// many-to-many relation.
func Related[T, R any](h Handle, entity *T, rel *[]R) *Query[R] {
	return relatedTo[T, R](h, entity, rel)
}

// RelatedOne returns a query for the row related to entity through a
// many-to-one or one-to-one relation. With Latest or Oldest that is the row it
// picks.
func RelatedOne[T, R any](h Handle, entity *T, rel **R) *Query[R] {
	return relatedTo[T, R](h, entity, rel)
}

func relatedTo[T, R, V any](h Handle, entity *T, rel *V) *Query[R] {
	var s *state

	if h != nil {
		s = h.context().state
	}

	q := newQuery[R](s)

	r, link, err := linkOf(pointerTo(rel))

	switch {
	case err != nil:
		q.core.fail(err)

		return q
	case entity == nil:
		q.core.fail(ErrNilEntity)

		return q
	}

	if model := configure[T](); r.Owner != model {
		q.core.fail(wrongRelation(r, model))

		return q
	}

	key, ok := link.Local.Key(unsafe.Pointer(entity))
	if !ok || len(morphParents(r, []unsafe.Pointer{unsafe.Pointer(entity)})) == 0 {
		q.core.where = append(q.core.where, qb.Or{})

		return q
	}

	if err := pickable(r, link); err != nil {
		q.core.fail(err)

		return q
	}

	q.core.where = append(
		q.core.where,
		relatedRows(r, link, q.core.sources[0], hidden(asDay(link.Local, key), link.Sensitive())),
	)

	q.core.filtered = true

	return &Query[R]{*scoped(&q.core, r)}
}

// relatedRows returns the condition that a row of target is one that r relates to
// the owner with the given key: through the join table, if r has one, and only the
// row a Latest or Oldest picks. It names no other table outside a subquery, so that
// a bulk write can use it too.
func relatedRows(r *meta.Relation, link meta.Link, target source, owner qb.Expr) qb.Cond {
	if r.Pick != nil {
		key := link.Target.Key()

		row := pickedRow{
			relation: r,
			link:     link,
			owner:    owner,
			alias:    relatedAlias + "_pick",
		}

		return row.is(target.col(key), key, everyFilter)
	}

	p := r.Pivot
	if p == nil {
		return qb.Compare{Left: target.col(link.Foreign), Op: qb.OpEq, Right: owner}
	}

	const pivot = "ant_related_pivot"

	return qb.In{
		Left: target.col(link.Foreign),
		Sub: &qb.Select{
			Columns: []qb.Selected{{Value: qb.Column{Alias: pivot, Name: p.Foreign}}},
			From:    relatedPivotSource(p, pivot),
			Where: []qb.Cond{
				qb.Compare{
					Left:  qb.Column{Alias: pivot, Name: p.Local},
					Op:    qb.OpEq,
					Right: owner,
				},
			},
		},
	}
}
