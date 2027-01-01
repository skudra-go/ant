// Package qb is the dialect-neutral query AST. The query builder produces these
// nodes, and a dialect renders them to SQL. It is public so that a dialect outside
// this module can implement dialect.Dialect, and most programs never need it.
package qb

import (
	"context"
	"database/sql/driver"
	"log/slog"
	"slices"
	"strconv"
	"strings"
)

// TableRef names a table. Nodes share a pointer, so a name set by model
// configuration reaches nodes built before it ran.
type TableRef struct {
	Schema string
	Name   string
}

// Expr is a value in a statement.
type Expr interface{ expr() }

// Column names a column. Alias, when set, replaces the table qualifier, and a
// nil Table with no Alias leaves the column unqualified.
type Column struct {
	Table *TableRef
	Alias string
	Name  string
	// JSON says the column holds JSON where the database has a type for it.
	// MySQL compares such a column with text as if the text were a JSON string,
	// so the renderer casts what it is compared with.
	JSON bool
}

// Param is a bound value. A statement can hold a *Param in place of a Param,
// which means the same and lets many values share one allocation, as the rows
// of a multi-row INSERT do.
type Param struct{ Value any }

// ParamOf returns the bound value e is, whether it is held as a Param or as a
// *Param.
func ParamOf(e Expr) (Param, bool) {
	switch p := e.(type) {
	case Param:
		return p, true
	case *Param:
		if p != nil {
			return *p, true
		}
	}

	return Param{}, false
}

// Secret holds a value that must stay out of logs. It reaches the driver as the
// value inside, and prints as [redacted].
type Secret struct{ V any }

// Value implements driver.Valuer.
func (s Secret) Value() (driver.Value, error) {
	return driver.DefaultParameterConverter.ConvertValue(s.V)
}

// String implements fmt.Stringer.
func (Secret) String() string { return "[redacted]" }

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// Star is the * in COUNT(*).
type Star struct{}

// Now is the database's current time, to compare a stored time with: CURRENT_TIMESTAMP,
// or what Syntax.Now gives. WithoutZone says the stored time is in a column that keeps
// no zone, so the current time is what Syntax.NowWithoutZone gives, if it is set.
type Now struct{ WithoutZone bool }

// CurrentDate is the database's current date, to compare the date of a stored time
// with: CURRENT_DATE, or what Syntax.CurrentDate gives. WithoutZone is as in Now.
type CurrentDate struct{ WithoutZone bool }

// Default is the DEFAULT keyword in an INSERT.
type Default struct{}

// Func is a function call. Over makes it a window function.
type Func struct {
	Name     string
	Args     []Expr
	Distinct bool
	Filter   []Cond
	Over     *Window
	// Chars says that Name, a LENGTH of one argument, counts the characters of a
	// text. It is written as Syntax.CharLength where LENGTH counts otherwise.
	Chars bool
	// Fixed, if set, says whether the text Chars counts is a column of a fixed
	// width, which Syntax.FixedCharLength counts without its padding. It is a
	// pointer so that model configuration reaches nodes built before it ran.
	Fixed *bool
}

// Window is an OVER clause.
type Window struct {
	PartitionBy []Expr
	OrderBy     []Order
}

// Fragment is raw SQL. Each ? outside a quoted region takes the next argument.
// A fragment works as an expression and as a condition.
type Fragment struct {
	SQL  string
	Args []Expr
	// Needs names a capability the text depends on, so a database without it
	// gets a clear error. See dialect.Feature.
	Needs string
}

// Binary is a binary operator, such as addition.
type Binary struct {
	Left  Expr
	Op    string
	Right Expr
	// Integer marks arithmetic on integers, which stays integer arithmetic:
	// a division cuts the fraction off, written as each database needs.
	Integer bool
}

// Subquery is a parenthesized SELECT.
type Subquery struct {
	Select *Select
	// Relation is Exists.Relation, for the rows of a relation read as a value.
	Relation bool
	// Deferred is Exists.Deferred.
	Deferred *Deferred
}

// When is one branch of a Case.
type When struct {
	If   Cond
	Then Expr
}

// Case is a CASE expression.
type Case struct {
	Whens []When
	Else  Expr
}

// Collate applies a collation.
type Collate struct {
	Value     Expr
	Collation string
}

// Cast converts a value to a database type.
type Cast struct {
	Value Expr
	Type  string
	// Enum says Type names an enum type, which is quoted as a name. A
	// database with no enum types, as Syntax.NoEnumTypes says, writes the
	// value alone.
	Enum bool
	// Untyped says the cast is only for a bound value that the database cannot
	// type by itself, as Syntax.ValueType says. Any other is written alone.
	Untyped bool
}

// Row is a parenthesized list of values, as in (a, b) IN ((1, 2)).
type Row struct{ Values []Expr }

func (Cast) expr()        {}
func (Row) expr()         {}
func (Column) expr()      {}
func (Param) expr()       {}
func (Star) expr()        {}
func (Now) expr()         {}
func (CurrentDate) expr() {}
func (Default) expr()     {}
func (Func) expr()        {}
func (Fragment) expr()    {}
func (Binary) expr()      {}
func (Subquery) expr()    {}
func (Case) expr()        {}
func (Collate) expr()     {}
func (Exists) expr()      {}

// Op is a comparison operator.
type Op int

// Comparison operators.
const (
	OpEq Op = iota
	OpNe
	OpGt
	OpGte
	OpLt
	OpLte
	OpLike
	OpILike
)

// Cond is a node in a condition tree.
type Cond interface{ cond() }

// Compare compares two expressions.
type Compare struct {
	Left  Expr
	Op    Op
	Right Expr
	// Decimal marks a compare whose value is a decimal, known from the type of
	// the expression it was built on. A database that binds a decimal as text
	// casts it where it meets an expression (Syntax.CastNumeric).
	Decimal bool
	// Escape is the escape character of a LIKE or ILIKE, written as an ESCAPE
	// clause, or 0 for the database's default.
	Escape rune
}

// CompareValue compares left with a bound value. The node and the value share one
// allocation, so it is held as a *Compare, which means what a Compare does.
func CompareValue(left Expr, op Op, v any) *Compare {
	held := &struct {
		compare Compare
		value   Param
	}{value: Param{Value: v}}

	held.compare = Compare{Left: left, Op: op, Right: &held.value}

	return &held.compare
}

// CompareOf returns the comparison c is, whether it is held as a Compare or as a
// *Compare.
func CompareOf(c Cond) (Compare, bool) {
	switch c := c.(type) {
	case Compare:
		return c, true
	case *Compare:
		if c != nil {
			return *c, true
		}
	}

	return Compare{}, false
}

// In tests membership in a list, or in a subquery if Sub or Deferred is set.
type In struct {
	Left   Expr
	Values []Expr
	Sub    *Select
	Negate bool
	// Array asks for the values as one array where the database takes one, so
	// that the statement is the same however many there are. Values that are not
	// all integers or all text go as a list all the same.
	Array bool
	// Deferred, if set, builds the subquery, and Sub is nil.
	Deferred *Deferred
}

// List reports whether c tests membership in a list, not in a subquery.
func (c In) List() bool { return c.Sub == nil && c.Deferred == nil }

// Between tests an inclusive range.
type Between struct {
	Left      Expr
	Low, High Expr
}

// IsNull tests for NULL.
type IsNull struct {
	Left   Expr
	Negate bool
}

// Exists tests whether a subquery has rows.
type Exists struct {
	Select *Select
	Negate bool
	// Relation marks a subquery built for a relation condition.
	Relation bool
	// Deferred, if set, builds the subquery, and Select is nil.
	Deferred *Deferred
}

// Deferred is a subquery that is built when the statement is written, as the
// models it reads were not configured before.
type Deferred struct {
	Build func() (*Select, error)

	origin *Deferred
}

// Origin returns the Deferred that d is a renamed copy of, or d itself.
func (d *Deferred) Origin() *Deferred {
	if d.origin != nil {
		return d.origin
	}

	return d
}

// DeferredIn returns the deferred subqueries among conds, however deep they sit
// in the clauses of a subquery that is built already.
func DeferredIn(conds []Cond) []*Deferred {
	var found []*Deferred

	requalify{found: &found}.conds(conds)

	return found
}

// Lazy is a condition built at render time, when the call's context is known.
// Global filters use it, so they reach subqueries built with no context. A nil
// condition from Build matches every row.
type Lazy struct {
	Build func(context.Context) (Cond, error)
	// Key, if not nil, says which filter this is, with any comparable value. A
	// Lazy met while the condition of one with the same Key is written matches
	// every row: a filter that reads its own model, as one through a
	// self-referencing relation does, would otherwise be built without end.
	Key any
}

// And is true when every child is true.
type And struct{ Children []Cond }

// Or is true when any child is true.
type Or struct{ Children []Cond }

// Not negates its child.
type Not struct{ Child Cond }

func (Compare) cond()  {}
func (In) cond()       {}
func (Between) cond()  {}
func (IsNull) cond()   {}
func (Exists) cond()   {}
func (Fragment) cond() {}
func (Lazy) cond()     {}
func (And) cond()      {}
func (Or) cond()       {}
func (Not) cond()      {}

// MatchesAll reports whether c is true for every row regardless of the data,
// such as an And with no children or a NotIn with no values.
func MatchesAll(c Cond) bool {
	switch c := c.(type) {
	case And:
		return !slices.ContainsFunc(c.Children, func(child Cond) bool { return !MatchesAll(child) })
	case Or:
		return slices.ContainsFunc(c.Children, MatchesAll)
	case In:
		return c.Negate && c.List() && len(c.Values) == 0
	case Not:
		return matchesNone(c.Child)
	}

	return false
}

func matchesNone(c Cond) bool {
	switch c := c.(type) {
	case And:
		return slices.ContainsFunc(c.Children, matchesNone)
	case Or:
		return !slices.ContainsFunc(
			c.Children,
			func(child Cond) bool { return !matchesNone(child) },
		)
	case In:
		return !c.Negate && c.List() && len(c.Values) == 0
	case Not:
		return MatchesAll(c.Child)
	}

	return false
}

// Aliased qualifies references to table with alias, including correlations
// inside subqueries where a local table does not hide the outer qualifier.
func Aliased(c Cond, table *TableRef, alias string) Cond {
	return requalify{table: table, to: alias}.cond(c)
}

// Moved returns c with its references to table, including correlations inside its
// subqueries, as references to the table to, whose column for each one column returns.
// Each bound value becomes the one that value returns for it, which also gets what it is
// bound beside, still with the columns of table: the other side of a comparison, or the
// whole call, CASE or SQL fragment it is in.
func Moved(
	c Cond,
	table, to *TableRef,
	column func(Column) Column,
	value func(beside Expr, value Param) Param,
) Cond {
	return requalify{
		table:  table,
		to:     to.Name,
		column: column,
		value:  value,
	}.cond(c)
}

// requalify moves columns to the qualifier to: those of table that have no alias
// yet, or with no table, those qualified by from.
type requalify struct {
	table *TableRef
	from  string
	to    string
	// column, if set, returns the column of another table that one stands for, in place
	// of giving it the alias to.
	column func(Column) Column
	// value, if set, returns what to bind in place of a value bound beside an expression.
	value func(Expr, Param) Param
	found *[]*Deferred // if set, gets each deferred subquery met
	names map[string]bool
	probe *bool
}

// bound returns e, which stands beside an expression, as value has it bound.
func (q requalify) bound(beside, e Expr) Expr {
	p, ok := ParamOf(e)
	if q.value == nil || !ok {
		return e
	}

	return q.value(beside, p)
}

// boundEach is bound for each of in.
func (q requalify) boundEach(beside Expr, in []Expr) []Expr {
	if q.value == nil || in == nil {
		return in
	}

	out := make([]Expr, len(in))

	for i, e := range in {
		out[i] = q.bound(beside, e)
	}

	return out
}

func (q requalify) matches(c Column) bool {
	if q.table != nil {
		return c.Table == q.table && c.Alias == ""
	}

	return columnQualifier(c) == q.from
}

func (q requalify) selectNode(s *Select) *Select {
	if q.found != nil || q.names != nil {
		q.collect(s)

		return s
	}

	if s == nil {
		return nil
	}

	return q.related(s)
}

// subquery is related for a subquery that may be deferred, which it stays.
func (q requalify) subquery(s *Select, d *Deferred) (*Select, *Deferred) {
	if d == nil {
		return q.selectNode(s), nil
	}

	if q.found != nil {
		*q.found = append(*q.found, d)
	}

	if q.found != nil || q.names != nil {
		return s, d
	}

	if q.probe != nil {
		*q.probe = true

		return s, d
	}

	return nil, &Deferred{
		origin: d.Origin(),
		Build: func() (*Select, error) {
			built, err := d.Build()
			if err != nil {
				return nil, err
			}

			return q.selectNode(built), nil
		},
	}
}

// collect adds the deferred subqueries in every clause of s to found, if it is
// set.
func (q requalify) collect(s *Select) {
	if s == nil {
		return
	}

	for _, cte := range s.With {
		q.collect(cte.Select)
	}

	for _, c := range s.Columns {
		q.expr(c.Value)
	}

	q.collectSource(s.From)

	for _, j := range s.Joins {
		q.collectSource(j.Source)
		q.conds(j.On)
	}

	q.conds(s.Where)
	q.exprs(s.GroupBy)
	q.conds(s.Having)

	for _, set := range s.Sets {
		q.collect(set.Select)
	}

	for _, o := range s.Order {
		q.expr(o.Value)
	}
}

func (q requalify) collectSource(s Source) {
	if q.names != nil {
		q.names[strings.ToLower(s.qualifier())] = true
	}

	q.collect(s.Sub)

	if s.Raw != nil {
		q.exprs(s.Raw.Args)
	}

	if s.Values != nil {
		for _, row := range s.Values.Rows {
			q.exprs(row)
		}
	}

	if s.Joined != nil {
		q.collectSource(s.Joined.From)

		for _, j := range s.Joined.Joins {
			q.collectSource(j.Source)
			q.conds(j.On)
		}
	}
}

// related returns a copy of a subquery with its outer references moved.
func (q requalify) related(s *Select) *Select {
	out := *s
	out.With = slices.Clone(s.With)
	out.Sets = slices.Clone(s.Sets)
	out.From = cloneJoined(out.From)
	out.Joins = slices.Clone(s.Joins)

	for i := range out.Joins {
		out.Joins[i].Source = cloneJoined(out.Joins[i].Source)
	}

	for i := range out.With {
		out.With[i].Select = q.selectNode(out.With[i].Select)
	}

	for i := range out.Sets {
		out.Sets[i].Select = q.selectNode(out.Sets[i].Select)
	}

	from := q.from

	if q.table != nil {
		from = q.table.Name
	}

	conflict := out.binding(q.to)
	if q.probe == nil && conflict != nil && q.movesOuter(&out, from) {
		names := map[string]bool{strings.ToLower(from): true}
		requalify{names: names}.collect(s)

		alias := nextAlias(conflict.qualifier())
		for names[strings.ToLower(alias)] {
			alias = nextAlias(alias)
		}

		out.rename(conflict, alias)
	}

	q.outer(&out, from)

	return &out
}

func (q requalify) movesOuter(s *Select, from string) bool {
	var moved bool

	probe := *s
	probe.Joins = slices.Clone(s.Joins)
	q.probe = &moved
	q.outer(&probe, from)

	return moved
}

func (s *Select) binding(name string) *Source {
	if name == "" {
		return nil
	}

	var folded *Source

	if exact := findBinding(&s.From, name, &folded); exact != nil {
		return exact
	}

	for i := range s.Joins {
		if exact := findBinding(&s.Joins[i].Source, name, &folded); exact != nil {
			return exact
		}
	}

	return folded
}

func findBinding(src *Source, name string, folded **Source) *Source {
	if src.Joined != nil {
		if exact := findBinding(&src.Joined.From, name, folded); exact != nil {
			return exact
		}

		for i := range src.Joined.Joins {
			if exact := findBinding(&src.Joined.Joins[i].Source, name, folded); exact != nil {
				return exact
			}
		}

		return nil
	}

	q := src.qualifier()
	if q == name {
		return src
	}

	if *folded == nil && strings.EqualFold(q, name) {
		*folded = src
	}

	return nil
}

func cloneJoined(s Source) Source {
	if s.Joined == nil {
		return s
	}

	joined := *s.Joined
	joined.From = cloneJoined(joined.From)
	joined.Joins = slices.Clone(joined.Joins)

	for i := range joined.Joins {
		joined.Joins[i].Source = cloneJoined(joined.Joins[i].Source)
	}

	s.Joined = &joined

	return s
}

func sourceShadows(src Source, name string) bool {
	if src.Joined == nil {
		return src.qualifier() == name
	}

	if sourceShadows(src.Joined.From, name) {
		return true
	}

	return slices.ContainsFunc(src.Joined.Joins, func(j Join) bool {
		return sourceShadows(j.Source, name)
	})
}

func columnQualifier(c Column) string {
	if c.Alias == "" && c.Table != nil {
		return c.Table.Name
	}

	return c.Alias
}

func (s Source) qualifier() string {
	switch {
	case s.Alias != "":
		return s.Alias
	case s.Name != "":
		return s.Name
	case s.Table != nil:
		return s.Table.Name
	default:
		return ""
	}
}

func (q requalify) source(s Source) Source {
	s.Sub = q.selectNode(s.Sub)

	if s.Raw != nil {
		raw := *s.Raw
		raw.Args = q.exprs(raw.Args)
		s.Raw = &raw
	}

	if s.Values != nil {
		values := *s.Values
		values.Rows = make([][]Expr, len(s.Values.Rows))

		for i, row := range s.Values.Rows {
			values.Rows[i] = q.exprs(row)
		}

		s.Values = &values
	}

	if s.Joined != nil {
		joined := *s.Joined
		joined.From = q.source(joined.From)
		joined.Joins = slices.Clone(joined.Joins)

		for i, j := range joined.Joins {
			j.Source = q.source(j.Source)
			j.On = q.conds(j.On)
			joined.Joins[i] = j
		}

		s.Joined = &joined
	}

	return s
}

func (q requalify) joinedOuter(src Source, from string, outerVisible bool) (Source, bool) {
	if src.Joined == nil {
		return q.source(src), src.qualifier() != from
	}

	joined := *src.Joined
	joined.Joins = slices.Clone(joined.Joins)

	var innerVisible bool

	joined.From, innerVisible = q.joinedOuter(joined.From, from, outerVisible)

	for i := range joined.Joins {
		j := &joined.Joins[i]
		if !j.Lateral || (outerVisible && innerVisible) {
			var notShadowed bool

			j.Source, notShadowed = q.joinedOuter(j.Source, from, outerVisible && innerVisible)
			innerVisible = innerVisible && notShadowed
		} else {
			innerVisible = innerVisible && !sourceShadows(j.Source, from)
		}

		if outerVisible && innerVisible {
			j.On = q.conds(j.On)
		}
	}

	src.Joined = &joined

	return src, innerVisible
}

func (q requalify) outer(s *Select, from string) {
	var visible bool

	s.From, visible = q.joinedOuter(s.From, from, true)

	for i := range s.Joins {
		j := &s.Joins[i]
		if !j.Lateral || visible {
			var notShadowed bool

			j.Source, notShadowed = q.joinedOuter(j.Source, from, visible)
			visible = visible && notShadowed
		} else {
			visible = false
		}

		if visible {
			j.On = q.conds(j.On)
		}
	}

	if visible {
		q.inside(s)
	}
}

func (s *Select) rename(binding *Source, alias string) {
	q := requalify{from: binding.qualifier(), to: alias}
	visible := q.renameSource(&s.From, binding, false)

	for i := range s.Joins {
		j := &s.Joins[i]
		if j.Lateral && visible {
			j.Source = q.source(j.Source)
		} else {
			visible = q.renameSource(&j.Source, binding, visible)
		}

		if visible {
			j.On = q.conds(j.On)
		}
	}

	binding.Alias = alias

	q.inside(s)

	if s.Lock != nil && s.Lock.Of == q.from {
		lock := *s.Lock
		lock.Of = alias
		s.Lock = &lock
	}
}

func (q requalify) renameSource(src, binding *Source, visible bool) bool {
	if src.Joined == nil {
		return visible || src == binding
	}

	visible = q.renameSource(&src.Joined.From, binding, visible)

	for i := range src.Joined.Joins {
		j := &src.Joined.Joins[i]
		if j.Lateral && visible {
			j.Source = q.source(j.Source)
		} else {
			visible = q.renameSource(&j.Source, binding, visible)
		}

		if visible {
			j.On = q.conds(j.On)
		}
	}

	return visible
}

func (q requalify) inside(s *Select) {
	s.Where = q.conds(s.Where)
	s.GroupBy = q.exprs(s.GroupBy)
	s.Having = q.conds(s.Having)

	s.Columns = slices.Clone(s.Columns)

	for i := range s.Columns {
		s.Columns[i].Value = q.expr(s.Columns[i].Value)
	}

	s.Order = slices.Clone(s.Order)

	for i := range s.Order {
		s.Order[i].Value = q.expr(s.Order[i].Value)
	}
}

// nextAlias returns the name a relation's subquery takes when alias, its own, is
// taken by a query around it: alias_f1, then alias_f2. Renaming it meets any
// subquery inside that has the new name, which is renamed in turn.
func nextAlias(alias string) string {
	if i := strings.LastIndex(alias, "_f"); i >= 0 {
		if n, err := strconv.Atoi(alias[i+2:]); err == nil {
			return alias[:i+2] + strconv.Itoa(n+1)
		}
	}

	return alias + "_f1"
}

func (q requalify) cond(c Cond) Cond {
	expr := q.expr

	switch c := c.(type) {
	case *Compare:
		return q.cond(*c)
	case Compare:
		return Compare{
			Left:    expr(c.Left),
			Op:      c.Op,
			Right:   expr(q.bound(c.Left, c.Right)),
			Decimal: c.Decimal,
			Escape:  c.Escape,
		}
	case In:
		c.Values = q.exprs(q.boundEach(c.Left, c.Values))
		c.Left = expr(c.Left)
		c.Sub, c.Deferred = q.subquery(c.Sub, c.Deferred)

		return c
	case Between:
		low, high := q.bound(c.Left, c.Low), q.bound(c.Left, c.High)

		return Between{expr(c.Left), expr(low), expr(high)}
	case IsNull:
		return IsNull{expr(c.Left), c.Negate}
	case Fragment:
		c.Args = q.exprs(q.boundEach(c, c.Args))

		return c
	case Lazy:
		if q.probe != nil {
			*q.probe = true

			return c
		}

		return Lazy{
			Key: c.Key,
			Build: func(ctx context.Context) (Cond, error) {
				built, err := c.Build(ctx)
				if err != nil || built == nil {
					return built, err
				}

				return q.cond(built), nil
			},
		}
	case And:
		return And{q.conds(c.Children)}
	case Or:
		return Or{q.conds(c.Children)}
	case Not:
		return Not{q.cond(c.Child)}
	case JSONHasKey:
		c.Doc = expr(c.Doc)

		return c
	case JSONContains:
		if q.value != nil {
			_, secret := q.value(c.Doc, Param{Value: c.Value}).Value.(Secret)
			c.Sensitive = c.Sensitive || secret
		}

		c.Doc = expr(c.Doc)

		return c
	case Exists:
		c.Select, c.Deferred = q.subquery(c.Select, c.Deferred)

		return c
	}

	return c
}

func (q requalify) conds(in []Cond) []Cond {
	if in == nil {
		return nil
	}

	out := make([]Cond, len(in))

	for i, c := range in {
		out[i] = q.cond(c)
	}

	return out
}

func (q requalify) exprs(in []Expr) []Expr {
	if in == nil {
		return nil
	}

	out := make([]Expr, len(in))

	for i, e := range in {
		out[i] = q.expr(e)
	}

	return out
}

func (q requalify) expr(e Expr) Expr {
	expr := q.expr

	switch e := e.(type) {
	case Column:
		if q.names != nil {
			q.names[strings.ToLower(columnQualifier(e))] = true

			return e
		}

		if q.matches(e) {
			if q.probe != nil {
				*q.probe = true
			}

			if q.column != nil {
				return q.column(e)
			}

			e.Alias = q.to
		}

		return e
	case Subquery:
		e.Select, e.Deferred = q.subquery(e.Select, e.Deferred)

		return e
	case Exists:
		return q.cond(e).(Exists)
	case Func:
		e.Args = q.exprs(q.boundEach(e, e.Args))
		e.Filter = q.conds(e.Filter)

		if e.Over != nil {
			over := Window{PartitionBy: q.exprs(e.Over.PartitionBy)}

			for _, o := range e.Over.OrderBy {
				o.Value = expr(o.Value)
				over.OrderBy = append(over.OrderBy, o)
			}

			e.Over = &over
		}

		return e
	case Fragment:
		e.Args = q.exprs(q.boundEach(e, e.Args))

		return e
	case Binary:
		e.Left, e.Right = expr(e.Left), expr(q.bound(e.Left, e.Right))

		return e
	case Case:
		whens := make([]When, len(e.Whens))

		for i, w := range e.Whens {
			whens[i] = When{q.cond(w.If), expr(q.bound(e, w.Then))}
		}

		return Case{whens, expr(q.bound(e, e.Else))}
	case Collate:
		return Collate{expr(e.Value), e.Collation}
	case Cast:
		return Cast{expr(e.Value), e.Type, e.Enum, e.Untyped}
	case Row:
		return Row{q.exprs(e.Values)}
	case JSONValue:
		e.Doc = expr(e.Doc)

		return e
	case JSONLength:
		e.Doc = expr(e.Doc)

		return e
	}

	return e
}

// Assignment sets a column in an UPDATE.
type Assignment struct {
	Column string
	Value  Expr
}

// Order is one ORDER BY term.
type Order struct {
	Value Expr
	Desc  bool
	Nulls NullsOrder
}

// NullsOrder places NULLs in an ordering.
type NullsOrder int

// Placements of NULLs.
const (
	NullsDefault NullsOrder = iota
	NullsFirst
	NullsLast
)

// Selected is one item of a SELECT list.
type Selected struct {
	Value Expr
	Alias string
}

// Joined is a parenthesized table join, such as (a JOIN b ON ...).
type Joined struct {
	From  Source
	Joins []Join
}

// Source is a table, subquery, name, raw SQL, values list, or parenthesized
// join in a FROM or JOIN. One with both a Table and a Sub is the part of Table
// that Sub selects, and is written as the table itself when the Lazy
// conditions of Sub leave none.
type Source struct {
	Table  *TableRef
	Sub    *Select
	Name   string // a CTE or other unqualified name
	Raw    *Fragment
	Values *Values
	Joined *Joined
	Alias  string
}

// Values is a VALUES list used as a table. Columns name its columns.
type Values struct {
	Columns []string
	Rows    [][]Expr
	// Like, if set, gives the columns the types of the columns Of of table Like,
	// on a database that would otherwise read bound values as text. It adds a
	// row of NULLs there, which a condition on a key never matches.
	Like *TableRef
	Of   []string
}

// JoinKind is the type of a join.
type JoinKind int

// Join kinds.
const (
	InnerJoin JoinKind = iota
	LeftJoin
	RightJoin
	FullJoin
	CrossJoin
)

// Join is one JOIN clause. Without On or Using, it is unconditional.
type Join struct {
	Kind    JoinKind
	Source  Source
	On      []Cond
	Using   []string
	Lateral bool
}

// Lock is a row-locking clause.
type Lock struct {
	Mode       string // "UPDATE" or "SHARE"
	NoWait     bool
	SkipLocked bool
	// Of names the one table whose rows to lock, by its alias or else its name
	// in the statement. Empty locks the rows of every table.
	Of string
}

// CTE is one WITH entry. Key names the columns that tell its rows apart, for a
// database whose recursive WITH must stop a cycle itself, as SQL Server's does:
// it has no UNION that drops the rows already reached.
type CTE struct {
	Name   string
	Select *Select
	Key    []string
}

// SetOp is a UNION, INTERSECT, or EXCEPT arm.
type SetOp struct {
	Kind   string
	All    bool
	Select *Select
}

// Select is a SELECT statement.
type Select struct {
	With      []CTE
	Recursive bool
	Comment   string
	Hint      string // an optimizer hint, written /*+ like this */
	Distinct  bool
	Columns   []Selected
	From      Source
	Joins     []Join
	Where     []Cond
	GroupBy   []Expr
	Having    []Cond
	Sets      []SetOp
	Order     []Order
	Limit     *int
	Offset    *int
	Lock      *Lock
}

// Conflict is an ON CONFLICT clause. With no Set it does nothing. Target is
// the predicate of a partial unique index on Columns, which the database
// matches only when the clause repeats it; Where limits the update.
type Conflict struct {
	Columns []string
	Target  []Cond
	Set     []Assignment
	Where   []Cond
}

// Insert is an INSERT statement. Rows holds VALUES, From an INSERT ... SELECT,
// and with neither the row is all defaults.
type Insert struct {
	Table     *TableRef
	Columns   []string
	Rows      [][]Expr
	From      *Select
	Conflict  *Conflict
	Returning []Selected
}

// Update is an UPDATE statement. From, on a database whose syntax has it
// (dialect.Syntax.UpdateFrom), is a source its values and conditions may read.
type Update struct {
	Table     *TableRef
	Set       []Assignment
	From      *Source
	Where     []Cond
	Returning []Selected
	// Keys names the columns of the primary key. MySQL and MariaDB need it for a
	// write that reads its own table, which they find the rows of first.
	Keys []string
}

// Delete is a DELETE statement.
type Delete struct {
	Table     *TableRef
	Where     []Cond
	Returning []Selected
	// Keys names the columns of the primary key, as Update's does.
	Keys []string
}

// MergeAction is one WHEN clause of a Merge. With no Set and no Columns it is
// DELETE for a matched row and DO NOTHING for an unmatched one.
type MergeAction struct {
	Matched bool
	If      []Cond
	Set     []Assignment
	Columns []string
	Values  []Expr
	Delete  bool
}

// Merge is a MERGE statement.
type Merge struct {
	Table   *TableRef
	Using   Source
	On      []Cond
	Actions []MergeAction
}

// Statement is a complete statement a dialect can render.
type Statement interface{ statement() }

func (*Merge) statement()  {}
func (*Select) statement() {}
func (*Insert) statement() {}
func (*Update) statement() {}
func (*Delete) statement() {}

// Contextual carries the call's context to the renderer, for Lazy conditions.
type Contextual struct {
	Context   context.Context
	Statement Statement
}

func (Contextual) statement() {}
