package ant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

// source is one table in a query. alloc makes a zero value of its model.
type source struct {
	model    *meta.Model
	alias    string
	nullable bool
	memory
}

// memory does what needs a model's type at compile time, for code that is compiled
// once for every model and knows its entities by their addresses.
type memory interface {
	// alloc returns the address of n new entities, side by side.
	alloc(n int) unsafe.Pointer
	copy(dst, src unsafe.Pointer)
}

// memoryOf is the memory of T, as a nil pointer, which costs a source nothing. Its
// methods take a pointer, as the compiler writes two of each that takes a value.
type memoryOf[T any] struct{}

func (*memoryOf[T]) alloc(n int) unsafe.Pointer {
	return unsafe.Pointer(unsafe.SliceData(make([]T, n)))
}

func (*memoryOf[T]) copy(dst, src unsafe.Pointer) { *(*T)(dst) = *(*T)(src) }

// sourceOf returns T as a source of a query of s. A query with no context cannot
// run, and may be a condition of a model that is being configured, so it leaves
// T to be configured when something needs that: waiting for it here could wait
// without end (#812).
func sourceOf[T any](s *state) source {
	model := meta.Of[T]()

	if s != nil {
		configureModel(model)
	}

	return source{model: model, memory: (*memoryOf[T])(nil)}
}

func (s source) col(f *meta.Field) qb.Column {
	column := s.model.Col(f)
	column.Alias = s.alias

	return column
}

// builder holds the state common to every query shape. Builder methods record
// errors here, and terminal calls return them.
type builder struct {
	state        *state
	sources      []source
	joins        []qb.Join
	joined       []source      // the source of each join, for its global filters
	refs         []*meta.Model // models that conditions and orderings refer to
	where        []qb.Cond
	order        []qb.Order
	limit        *int
	offset       *int
	distinct     bool
	group        []qb.Expr
	having       []qb.Cond
	lock         *qb.Lock
	comment      string
	hint         string
	debug        bool // Debug was called, so each statement read with it is logged
	toMany       int  // joins through a one-to-many relation
	with         []qb.CTE
	recursive    bool
	from         *qb.Source // replaces the root table, keeping its name
	ignored      []string   // global filters switched off
	ignoreAll    bool
	filtered     bool // has a condition that can exclude rows
	allRows      bool // AllRows was called
	err          error
	fromKey      bool // selects the model's stored key, which finds the rows to write
	fromFiltered bool // has a condition that can exclude rows
	fromKeyless  bool // is a query that does not select the model's whole key
	fromLive     bool // reads from a query that left soft-deleted rows out
}

// fail records err for the terminal call. A pointer that is not a probe field
// names the query's models in its fix here, the one place every condition,
// ordering, assignment and relation of a query passes through.
func (b *builder) fail(err error) {
	if err != nil {
		if named := inQuery(err, b.modelNames()); named != nil {
			err = named
		}
	}

	b.err = errors.Join(b.err, err)
}

// paging returns n for a Limit or an Offset, and fails the query when it is
// negative. The databases disagree on a negative limit: most refuse it, and
// SQLite reads it as no limit at all.
func (b *builder) paging(name string, n int) *int {
	if n < 0 {
		b.fail(fmt.Errorf("%w: %s cannot be negative, got %d", ErrPaging, name, n))
	}

	return &n
}

func (b *builder) narrowed() bool { return b.filtered || b.fromFiltered }

// cloned returns a copy of b that the copy's builder method can add to. A list
// that is only ever appended to is shared with b, clipped so that the first
// append copies it, which spares a query a copy of every list at every step of
// its chain. The others have elements that are changed in place, so they are
// copied. Whoever changes an element of a shared list copies the list first, as
// addSource does.
func (b builder) cloned() builder {
	b.sources = slices.Clip(b.sources)
	b.joins = slices.Clone(b.joins)
	b.joined = slices.Clone(b.joined)
	b.refs = slices.Clip(b.refs)
	b.where = slices.Clip(b.where)
	b.order = slices.Clone(b.order)
	b.group = slices.Clip(b.group)
	b.having = slices.Clip(b.having)
	b.with = slices.Clip(b.with)
	b.ignored = slices.Clip(b.ignored)

	return b
}

func (b *builder) addWhere(conds []Cond) {
	for _, c := range conds {
		if c.err != nil {
			b.fail(c.err)

			continue
		}

		b.refs = append(b.refs, c.refs...)
		b.where = append(b.where, c.node)
		b.filtered = b.filtered || !qb.MatchesAll(c.node)
	}
}

func (b *builder) addOrder(terms []Sort) {
	for _, s := range terms {
		if s.err != nil {
			b.fail(s.err)

			continue
		}

		b.refs = append(b.refs, s.refs...)
		b.order = append(b.order, s.order)
	}
}

func (b *builder) sourceFor(model *meta.Model) (source, bool) {
	i := slices.IndexFunc(b.sources, func(s source) bool { return s.model == model })
	if i < 0 {
		return source{}, false
	}

	return b.sources[i], true
}

// addSource adds a joined table, aliased if its table is already in the query.
func (b *builder) addSource(s source, kind qb.JoinKind) source {
	if _, used := b.sourceFor(s.model); used {
		s.alias = "t" + string(rune('0'+len(b.sources)))
	}

	if kind == qb.LeftJoin || kind == qb.FullJoin {
		s.nullable = true
	}

	if kind == qb.RightJoin || kind == qb.FullJoin {
		// The sources may be shared with the query this one was made from.
		b.sources = slices.Clone(b.sources)

		for i := range b.sources {
			b.sources[i].nullable = true
		}
	}

	b.sources = append(b.sources, s)

	return s
}

// joinRelation joins target through the relation r.
func joinRelation(b *builder, kind qb.JoinKind, target source, r *meta.Relation, link meta.Link) {
	owner, ok := b.sourceFor(r.Owner)
	if !ok {
		b.fail(b.wrongModel(r.Owner, usage{
			name:     r.Name,
			clause:   calledName(),
			relation: true,
		}))

		return
	}

	if err := pickable(r, link); err != nil {
		b.fail(err)

		return
	}

	if r.Kind == meta.Many {
		b.toMany++
	}

	s := b.addSource(target, kind)
	joined := qb.Source{Table: s.model.Table, Alias: s.alias}

	scope := joinedScope(r, s, true)

	// picks returns the condition that a joined column holds the field f of the
	// row a has-one with Latest or Oldest is, for one that has either.
	picks := func(column qb.Expr, f *meta.Field) []qb.Cond {
		if r.Pick == nil {
			return nil
		}

		row := pickedRow{
			relation: r,
			link:     link,
			owner:    owner.col(link.Local),
			alias:    "ant_pick" + strconv.Itoa(len(b.joins)),
		}

		return []qb.Cond{row.is(column, f, b.filters)}
	}

	if r.Pick != nil {
		key := link.Target.Key()
		scope = append(scope, picks(s.col(key), key)...)
	}

	if p := r.Pivot; p != nil {
		filters := b.filters(s)
		if kind != qb.InnerJoin && (len(filters) > 0 || len(r.Scope) > 0) {
			joinOuterPivot(b, kind, owner, s, r, link, filters, picks)

			return
		}

		alias := "ant_pivot" + strconv.Itoa(len(b.joins))
		b.joined = append(b.joined, source{})

		match := qb.Compare{
			Left:  owner.col(link.Local),
			Op:    qb.OpEq,
			Right: qb.Column{Alias: alias, Name: p.Local},
		}

		b.joins = append(b.joins, qb.Join{
			Kind:   kind,
			Source: relatedPivotSource(p, alias),
			// Only the picked row's link, or a left join keeps the others, with no row.
			On: append(
				[]qb.Cond{match},
				picks(qb.Column{Alias: alias, Name: p.Foreign}, link.Foreign)...),
		})

		b.joined = append(b.joined, s)

		b.joins = append(b.joins, qb.Join{
			Kind:   kind,
			Source: joined,
			On: append(
				[]qb.Cond{
					qb.Compare{
						Left:  qb.Column{Alias: alias, Name: p.Foreign},
						Op:    qb.OpEq,
						Right: s.col(link.Foreign),
					},
				},
				scope...),
		})

		return
	}

	b.joined = append(b.joined, s)

	b.joins = append(b.joins, qb.Join{
		Kind:   kind,
		Source: joined,
		On: append(
			[]qb.Cond{
				qb.Compare{Left: owner.col(link.Local), Op: qb.OpEq, Right: s.col(link.Foreign)},
			},
			scope...),
	})
}

// joinOuterPivot outer-joins a many-to-many or through target via a
// parenthesized pivot-and-target inner join so filtered-out targets do not leave
// empty rows behind while keeping the real target table and primary key (#726).
func joinOuterPivot(
	b *builder,
	kind qb.JoinKind,
	owner, s source,
	r *meta.Relation,
	link meta.Link,
	filters []qb.Cond,
	picks func(qb.Expr, *meta.Field) []qb.Cond,
) {
	p := r.Pivot
	pivotAlias := "ant_pivot" + strconv.Itoa(len(b.joins))
	targetScope := joinedScope(r, s, false)

	innerOn := make([]qb.Cond, 0, 1+len(targetScope)+len(filters))
	innerOn = append(innerOn, qb.Compare{
		Left:  qb.Column{Alias: pivotAlias, Name: p.Foreign},
		Op:    qb.OpEq,
		Right: s.col(link.Foreign),
	})
	innerOn = append(innerOn, targetScope...)
	innerOn = append(innerOn, filters...)

	// Filters were already placed inside the inner join, so statement() must not
	// re-append them to the outer ON clause.
	b.joined = append(b.joined, source{})

	outerOn := []qb.Cond{
		qb.Compare{
			Left:  owner.col(link.Local),
			Op:    qb.OpEq,
			Right: qb.Column{Alias: pivotAlias, Name: p.Local},
		},
	}

	for _, c := range r.Scope {
		if ownerSide(r, c) {
			outerOn = append(outerOn, c)
		}
	}

	if r.Pick != nil {
		key := link.Target.Key()
		outerOn = append(outerOn, picks(s.col(key), key)...)
	}

	b.joins = append(b.joins, qb.Join{
		Kind: kind,
		Source: qb.Source{
			Joined: &qb.Joined{
				From: relatedPivotSource(p, pivotAlias),
				Joins: []qb.Join{
					{
						Kind:   qb.InnerJoin,
						Source: qb.Source{Table: s.model.Table, Alias: s.alias},
						On:     innerOn,
					},
				},
			},
		},
		On: outerOn,
	})
}

// joinOn joins target on conditions, or unconditionally for a cross join.
func joinOn(b *builder, kind qb.JoinKind, target source, conds []Cond) {
	s := b.addSource(target, kind)

	on := make([]qb.Cond, 0, len(conds))

	for _, c := range conds {
		if c.err != nil {
			b.fail(c.err)

			continue
		}

		b.refs = append(b.refs, c.refs...)
		on = append(on, c.node)
	}

	b.joined = append(b.joined, s)

	b.joins = append(b.joins, qb.Join{
		Kind:   kind,
		Source: qb.Source{Table: s.model.Table, Alias: s.alias},
		On:     on,
	})
}

// ready returns every error that stops the query from running.
func (b *builder) ready() error {
	err := b.faults()

	if ref := b.outside(); ref != nil {
		return errors.Join(err, b.wrongModel(ref, b.fieldUsed(ref)))
	}

	return err
}

// faults returns the errors ready returns, but for a reference to a model
// outside the query.
func (b *builder) faults() error {
	err := b.err

	if b.state == nil {
		err = errors.Join(err, ErrNotOpen)
	}

	for _, s := range b.sources {
		err = errors.Join(err, s.model.Err())
	}

	return err
}

// outside returns the first model the query refers to and does not read from,
// or nil when it reads from them all.
func (b *builder) outside() *meta.Model {
	for _, ref := range b.refs {
		if _, ok := b.sourceFor(ref); !ok {
			return ref
		}
	}

	return nil
}

// usage is how a query used a field or a relation of a model outside it, for
// the error that says so.
type usage struct {
	name     string // the field or relation, as Rank, or ""
	clause   string // what used it, as Where or Query.Include, or ""
	relation bool
}

// wrongModel is the error for a reference to m, a model outside the query. It
// names the field or the relation that was used, as Post.Rank, so a long chain
// is not bisected to find it (#166), or the model alone when there is no name;
// what used it, when known; and the fix, in the query's probes.
func (b *builder) wrongModel(m *meta.Model, u usage) error {
	model := m.Type.Name()
	name := model

	if u.name != "" {
		name += "." + u.name
	}

	if u.clause != "" {
		name = u.clause + " uses " + name
	}

	probes := probesOf(b.modelNames())
	fix := "use a field of " + probes + ", or join " + model +
		" (Join, JoinOn) to read its columns"

	switch {
	case u.relation:
		fix = "use a relation of " + probes + "; " + u.name + " belongs to " + model
	case u.clause == "Set":
		fix = "set a field of " + probes
	}

	return fmt.Errorf("%w: %s in a query of %s; %s", ErrWrongModel, name, b.queryNames(), fix)
}

// fieldUsed returns the field of m that a condition, an ordering or a grouping
// of the query reads, and which of them read it, or the zero usage when none of
// them does: an assignment and what a subquery reads from outside it are not
// looked into. It runs only once the query has failed, so what a query carries
// stays the models it refers to.
func (b *builder) fieldUsed(m *meta.Model) usage {
	for _, c := range b.where {
		if name := fieldRead(c, m); name != "" {
			return usage{name: name, clause: "Where"}
		}
	}

	for _, o := range b.order {
		if name := fieldRead(o.Value, m); name != "" {
			return usage{name: name, clause: "OrderBy"}
		}
	}

	for _, g := range b.group {
		if name := fieldRead(g, m); name != "" {
			return usage{name: name, clause: "GroupBy"}
		}
	}

	for _, c := range b.having {
		if name := fieldRead(c, m); name != "" {
			return usage{name: name, clause: "Having"}
		}
	}

	return usage{}
}

// fieldRead returns the name of the first field of m that node reads, or "". A
// column is m's when it is qualified with m's table and m maps a field to it.
func fieldRead(node any, m *meta.Model) string {
	name := ""

	reads(node, func(c qb.Column) bool {
		if c.Table == nil || m.Table == nil || c.Table.Name != m.Table.Name {
			return false
		}

		f := m.Column(c.Name)
		if f == nil {
			return false
		}

		name = f.Name

		return true
	})

	return name
}

// modelNames returns the names of the models the query reads from.
func (b *builder) modelNames() []string {
	names := make([]string, 0, len(b.sources))

	for _, s := range b.sources {
		if s.model != nil {
			names = append(names, s.model.Type.Name())
		}
	}

	return names
}

// queryNames lists the models the query reads from, for an error that has to
// say which model the offending field belonged to and which was expected.
func (b *builder) queryNames() string {
	names := b.modelNames()

	if len(names) == 0 {
		return "no model"
	}

	return strings.Join(names, ", ")
}

// filters returns a source's global filters, resolved at render time.
func (b *builder) filters(s source) []qb.Cond {
	if b.ignoreAll || s.model == nil {
		return nil
	}

	return modelFilters(s, b.ignored)
}

func modelFilters(s source, ignored []string) []qb.Cond {
	if s.model == nil {
		return nil
	}

	var out []qb.Cond

	for i, f := range s.model.Filters {
		if slices.Contains(ignored, f.Name) {
			continue
		}

		out = append(out, qb.Lazy{
			Key: &s.model.Filters[i],
			Build: func(ctx context.Context) (qb.Cond, error) {
				c, err := f.Build(ctx)
				if err != nil || c == nil || s.alias == "" {
					return c, err
				}

				return qb.Aliased(c, s.model.Table, s.alias), nil
			},
		})
	}

	return out
}

// conditions returns the WHERE conditions with the root's global filters. Rows
// from a derived source had filters applied where they came from.
func (b *builder) conditions() []qb.Cond {
	if b.from != nil {
		return b.where
	}

	return append(slices.Clip(b.where), b.filters(b.sources[0])...)
}

// configure configures the models b reads, which sourceOf may have left.
func (b *builder) configure() {
	for _, s := range b.sources {
		if !s.model.Configured() {
			configureModel(s.model)
		}
	}
}

// subselect returns the SELECT of value as a subquery, or how to build it once
// the models b reads are configured.
func (b *builder) subselect(value qb.Expr) (*qb.Select, *qb.Deferred) {
	columns := []qb.Selected{{Value: value}}

	if !slices.ContainsFunc(b.sources, func(s source) bool { return !s.model.Configured() }) {
		return b.statement(columns), nil
	}

	return nil, &qb.Deferred{
		Build: sync.OnceValues(func() (*qb.Select, error) {
			b.configure()

			for _, s := range b.sources {
				if err := s.model.Err(); err != nil {
					return nil, err
				}
			}

			return b.statement(columns), nil
		}),
	}
}

// statement returns the SELECT for the given list.
func (b *builder) statement(columns []qb.Selected) *qb.Select {
	b.configure()

	root := b.sources[0]

	from := qb.Source{Table: root.model.Table, Alias: root.alias}
	if b.from != nil {
		from = *b.from
	}

	// A RIGHT or FULL join keeps the joined side: a filter in its ON clause
	// cannot drop the joined model's rows, so the filter moves inside a
	// derived table. The same join leaves the root side nullable, so the
	// root's filters move out of WHERE into a derived root the same way.
	wide := false
	joins := slices.Clone(b.joins)

	for i := range joins {
		if kind := joins[i].Kind; kind == qb.RightJoin || kind == qb.FullJoin {
			wide = true
		}

		filters := b.filters(b.joined[i])
		if len(filters) == 0 {
			continue
		}

		if kind := joins[i].Kind; kind == qb.RightJoin || kind == qb.FullJoin {
			joins[i].Source = filteredSource(b.joined[i], b.innerFilters(b.joined[i]))
		} else {
			// In the ON clause, so a filter does not turn a left join into an inner one.
			joins[i].On = append(slices.Clip(joins[i].On), filters...)
		}
	}

	where := b.conditions()

	if wide && b.from == nil {
		if filters := b.filters(b.sources[0]); len(filters) > 0 {
			from = filteredSource(b.sources[0], b.innerFilters(b.sources[0]))
			where = slices.Clip(b.where)
		}
	}

	return &qb.Select{
		With:      b.with,
		Recursive: b.recursive,
		Comment:   b.comment,
		Hint:      b.hint,
		Distinct:  b.distinct,
		Columns:   columns,
		From:      from,
		Joins:     joins,
		Where:     where,
		GroupBy:   b.group,
		Having:    b.having,
		Order:     b.order,
		Limit:     b.limit,
		Offset:    b.offset,
		Lock:      b.lock,
	}
}

// innerFilters returns a source's global filters for use inside a derived
// table, where the table has no outer alias.
func (b *builder) innerFilters(s source) []qb.Cond {
	if b.ignoreAll || s.model == nil {
		return nil
	}

	s.alias = ""

	return modelFilters(s, b.ignored)
}

// filteredSource wraps a source in a derived table that applies the given
// filters, keeping the name or alias that conditions and columns refer to.
func filteredSource(s source, filters []qb.Cond) qb.Source {
	alias := s.alias
	if alias == "" {
		alias = s.model.Table.Name
	}

	return qb.Source{
		Sub: &qb.Select{
			Columns: []qb.Selected{{Value: qb.Star{}}},
			From:    qb.Source{Table: s.model.Table},
			Where:   filters,
		},
		Alias: alias,
	}
}

// query runs stmt, a statement that returns rows, and logs it first if Debug
// was called.
func (b *builder) query(ctx context.Context, stmt qb.Statement) (exec.Rows, error) {
	if b.debug {
		b.state.debugStatement(ctx, stmt)
	}

	return b.state.query(ctx, stmt)
}

// selectSQL returns the SELECT of columns that b runs, as ToSQL shows it.
func (b *builder) selectSQL(ctx context.Context, columns []qb.Selected) (string, []any, error) {
	return b.state.render(ctx, b.state.heldLock(ctx, b.statement(columns)))
}

// allColumns selects every stored column of every source.
func (b *builder) allColumns() []qb.Selected {
	var out []qb.Selected

	for _, s := range b.sources {
		if s.alias == "" {
			out = append(out, s.model.Selection()...)

			continue
		}

		for _, f := range s.model.Stored() {
			out = append(out, qb.Selected{Value: s.col(f)})
		}
	}

	return out
}

// outerRefs returns the models a subquery refers to outside itself.
func (b *builder) outerRefs() []*meta.Model {
	var out []*meta.Model

	for _, ref := range b.refs {
		if _, ok := b.sourceFor(ref); !ok {
			out = append(out, ref)
		}
	}

	return out
}
