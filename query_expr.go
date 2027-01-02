package ant

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

// Expr is a typed SQL expression: a column, an aggregate, or a raw fragment.
// V is the Go type it produces, so comparisons and mappings are checked by the
// compiler.
type Expr[V any] struct {
	// A field with a name, as an embedded one would give Expr a copy of each of its
	// methods for each V (decision 354).
	core expression
}

// expression is an Expr without its type. Its methods do the work, so they are compiled
// once, where those of Expr are compiled for each V in every package that has one.
type expression struct {
	node qb.Expr
	refs []*meta.Model
	err  error
	// nullable says the expression reads a column that can hold NULL, so Ne
	// matches NULL, as ant.Ne does.
	nullable bool
	// column is the field whose values the expression gives, or nil: a time
	// compared with a column declared date is the day it shows, and a CASE takes
	// the type of the column.
	column *meta.Field
}

// of returns e as an expression that gives the values of f.
func (e expression) of(f *meta.Field) expression {
	e.column = f

	return e
}

// isDay reports whether e gives the values of a column declared date.
func (e expression) isDay() bool { return e.column != nil && e.column.IsDate() }

// Col returns the expression for a column, or for a value inside an ant.JSON
// column, as &Users.Meta.V.Address.City, read as its Go type (decision 217).
func Col[V any](field *V) Expr[V] {
	return Expr[V]{columnExpr(pointerTo(field))}
}

// columnExpr is Col for a field known by its pointer.
func columnExpr(field fieldPointer) expression {
	f, model, err := valueOf(field)
	if err != nil {
		return expression{err: err}
	}

	return expression{
		node:     model.ColumnOf(f),
		refs:     model.Self(),
		nullable: canBeNull(f),
		column:   f,
	}
}

// SQL returns an expression from raw SQL. Each ? takes the next argument, and
// a different number of arguments than marks is an error. With no arguments, a
// ? is written as it is. An argument that is an Expr renders inline, and any
// other is a bound value. Never build the text from untrusted values.
func SQL[V any](text string, args ...any) Expr[V] { return Expr[V]{rawExpr(text, args)} }

func rawExpr(text string, args []any) expression {
	var e expression

	nodes := make([]qb.Expr, len(args))

	for i, a := range args {
		if inner, ok := a.(exprNode); ok {
			arg := inner.untyped()
			if arg.err != nil {
				e.err = arg.err

				return e
			}

			nodes[i] = arg.node

			e.refs = append(e.refs, arg.refs...)

			continue
		}

		nodes[i] = qb.Param{Value: a}
	}

	// A value given with a sensitive column is as secret as the column.
	if readsSensitive(qb.Fragment{Args: nodes}, e.refs) {
		hideBare(nodes)
	}

	e.node = qb.Fragment{SQL: text, Args: nodes}

	return e
}

// needing marks raw SQL as depending on f, so a database without it gets a clear
// error instead of a syntax error.
func needing(node any, f dialect.Feature) qb.Fragment {
	fragment, _ := node.(qb.Fragment)
	fragment.Needs = string(f)

	return fragment
}

// FailedExpr returns an expression that reports err at the terminal call, for
// helpers that can fail while building one.
func FailedExpr[V any](err error) Expr[V] { return Expr[V]{expression{err: err}} }

// exprNode is an Expr of any type.
type exprNode interface{ untyped() expression }

func (e Expr[V]) untyped() expression { return e.core }

func (e expression) untyped() expression { return e }

// compare compares e with v, a value of type t.
func (e expression) compare(op qb.Op, v any, t reflect.Type) Cond {
	if e.isDay() {
		v = markDay(v)
	}

	node := qb.CompareValue(e.node, op, hidden(v, readsSensitive(e.node, e.refs)).Value)
	node.Decimal = valuer.IsDecimal(t)

	return Cond{node: node, refs: e.refs, err: e.err}
}

// equality is Eq, or Ne with ne, as ant.Eq and ant.Ne are.
func (e expression) equality(v any, t reflect.Type, ne bool) Cond {
	if isNull(v) {
		return e.null(ne)
	}

	eq := e.compare(qb.OpEq, v, t)
	held := eq.node.(*qb.Compare)
	unequal := qb.Compare{
		Left:    e.node,
		Op:      qb.OpNe,
		Right:   held.Right,
		Decimal: held.Decimal,
	}

	switch {
	case !e.nullable && ne:
		eq.node = unequal
	case ne:
		node := eq.node
		eq.node = orNull(unequal, e.node)
		eq.opposite = func() qb.Cond { return node }
	case e.nullable:
		eq.opposite = func() qb.Cond { return orNull(unequal, e.node) }
	}

	return eq
}

func (e expression) compareExpr(op qb.Op, other expression) Cond {
	err := errors.Join(e.err, other.err)
	left, right := e.node, other.node

	if e.column != nil {
		right = caseBeside(e.column, right)
	}

	if other.column != nil {
		left = caseBeside(other.column, left)
	}

	return Cond{
		node: qb.Compare{Left: left, Op: op, Right: right},
		refs: append(slices.Clone(e.refs), other.refs...),
		err:  err,
	}
}

// unequalExpr is NeExpr. <> matches nothing where a side is NULL, so a side that can be
// is asked about it. The other side is asked too: raw SQL and a subquery don't say
// whether they can be NULL, and two NULLs don't differ.
func (e expression) unequalExpr(other expression) Cond {
	out := e.compareExpr(qb.OpNe, other)
	unequal := out.node.(qb.Compare)
	either := []qb.Cond{unequal}

	if e.nullable {
		either = append(either, onlyOneNull(unequal.Left, unequal.Right))
	}

	if other.nullable {
		either = append(either, onlyOneNull(unequal.Right, unequal.Left))
	}

	if len(either) == 1 {
		return out
	}

	equal := unequal
	equal.Op = qb.OpEq
	out.node = qb.Or{Children: either}
	out.opposite = func() qb.Cond { return equal }

	return out
}

// onlyOneNull matches rows where null is NULL and value is not.
func onlyOneNull(null, value qb.Expr) qb.Cond {
	return qb.And{
		Children: []qb.Cond{
			qb.IsNull{Left: null},
			qb.IsNull{Left: value, Negate: true},
		},
	}
}

// null is IsNull, or IsNotNull with negate.
func (e expression) null(negate bool) Cond {
	return Cond{node: qb.IsNull{Left: e.node, Negate: negate}, refs: e.refs, err: e.err}
}

// binary is e op v, where v is a value of type t, as e is.
func (e expression) binary(op string, v any, t reflect.Type) expression {
	return expression{
		node: qb.Binary{
			Left:    e.node,
			Op:      op,
			Right:   hidden(v, readsSensitive(e.node, e.refs)),
			Integer: isInteger(valuer.Held(t)),
		},
		refs:     e.refs,
		err:      e.err,
		nullable: e.nullable,
	}
}

// binaryExpr is binary with an expression of type u in place of a value.
func (e expression) binaryExpr(op string, other expression, t, u reflect.Type) expression {
	return expression{
		node: qb.Binary{
			Left:    e.node,
			Op:      op,
			Right:   other.node,
			Integer: isInteger(valuer.Held(t)) && isInteger(valuer.Held(u)),
		},
		refs:     slices.Concat(e.refs, other.refs),
		err:      errors.Join(e.err, other.err),
		nullable: e.nullable || other.nullable,
	}
}

func (e expression) over(w Window) expression {
	if e.err != nil {
		return e
	}

	f, ok := e.node.(qb.Func)
	if !ok {
		return expression{err: errors.New("ant: Over needs a function")}
	}

	if w.err != nil {
		return expression{err: w.err}
	}

	f.Over = &qb.Window{PartitionBy: w.partition, OrderBy: w.order}
	e.node = f
	e.refs = slices.Concat(e.refs, w.refs)

	return e
}

func (e expression) filter(conds []Cond) expression {
	if e.err != nil {
		return e
	}

	f, ok := e.node.(qb.Func)
	if !ok {
		return expression{err: errors.New("ant: Filter needs a function")}
	}

	// Others can be made from e too, so what it holds is not appended to.
	e.refs = slices.Clone(e.refs)
	f.Filter = slices.Clone(f.Filter)

	for _, c := range conds {
		if c.err != nil {
			return expression{err: c.err}
		}

		e.refs = append(e.refs, c.refs...)
		f.Filter = append(f.Filter, c.node)
	}

	e.node = f

	return e
}

func (e expression) sort(desc bool) Sort {
	return Sort{order: qb.Order{Value: e.node, Desc: desc}, refs: e.refs, err: e.err}
}

// Eq matches rows where the expression equals v. A v stored as NULL, such as a
// nil pointer or an invalid sql.Null[T], matches NULL, as with ant.Eq, and Not
// of Eq is Ne.
func (e Expr[V]) Eq(v V) Cond { return e.core.equality(v, reflect.TypeFor[V](), false) }

// Ne matches rows where the expression does not equal v. On a column that can
// hold NULL, or an expression over one, a NULL matches a non-NULL v, and a v
// stored as NULL matches the non-NULL values, as with ant.Ne.
func (e Expr[V]) Ne(v V) Cond { return e.core.equality(v, reflect.TypeFor[V](), true) }

// Gt matches rows where the expression is greater than v.
func (e Expr[V]) Gt(v V) Cond { return e.core.compare(qb.OpGt, v, reflect.TypeFor[V]()) }

// Gte matches rows where the expression is greater than or equal to v.
func (e Expr[V]) Gte(v V) Cond { return e.core.compare(qb.OpGte, v, reflect.TypeFor[V]()) }

// Lt matches rows where the expression is less than v.
func (e Expr[V]) Lt(v V) Cond { return e.core.compare(qb.OpLt, v, reflect.TypeFor[V]()) }

// Lte matches rows where the expression is less than or equal to v.
func (e Expr[V]) Lte(v V) Cond { return e.core.compare(qb.OpLte, v, reflect.TypeFor[V]()) }

// EqExpr matches rows where two expressions are equal.
func (e Expr[V]) EqExpr(other Expr[V]) Cond { return e.core.compareExpr(qb.OpEq, other.core) }

// GtExpr matches rows where the expression is greater than another expression.
func (e Expr[V]) GtExpr(other Expr[V]) Cond { return e.core.compareExpr(qb.OpGt, other.core) }

// LtExpr matches rows where the expression is less than another expression.
func (e Expr[V]) LtExpr(other Expr[V]) Cond { return e.core.compareExpr(qb.OpLt, other.core) }

// NeExpr matches rows where the expression differs from another expression. As with Ne,
// NULL differs from a value, where ant knows from a column that the expression can be
// NULL. Two NULLs are neither equal nor different.
func (e Expr[V]) NeExpr(other Expr[V]) Cond { return e.core.unequalExpr(other.core) }

// GteExpr matches rows where the expression is at least another expression.
func (e Expr[V]) GteExpr(other Expr[V]) Cond { return e.core.compareExpr(qb.OpGte, other.core) }

// LteExpr matches rows where the expression is at most another expression.
func (e Expr[V]) LteExpr(other Expr[V]) Cond { return e.core.compareExpr(qb.OpLte, other.core) }

// IsNull matches rows where the expression is NULL.
func (e Expr[V]) IsNull() Cond { return e.core.null(false) }

// IsNotNull matches rows where the expression is not NULL.
func (e Expr[V]) IsNotNull() Cond { return e.core.null(true) }

// Plus adds v.
func (e Expr[V]) Plus(v V) Expr[V] { return Expr[V]{e.core.binary("+", v, reflect.TypeFor[V]())} }

// Minus subtracts v.
func (e Expr[V]) Minus(v V) Expr[V] { return Expr[V]{e.core.binary("-", v, reflect.TypeFor[V]())} }

// Times multiplies by v.
func (e Expr[V]) Times(v V) Expr[V] { return Expr[V]{e.core.binary("*", v, reflect.TypeFor[V]())} }

// Div divides by v. On an integer it cuts the fraction off, toward zero, as Go
// does, on every database: MySQL and MariaDB write it DIV, and PostgreSQL div(),
// since the sum of a bigint there is a numeric, which / divides exactly.
func (e Expr[V]) Div(v V) Expr[V] { return Expr[V]{e.core.binary("/", v, reflect.TypeFor[V]())} }

// PlusExpr adds another expression.
func (e Expr[V]) PlusExpr(other Expr[V]) Expr[V] {
	t := reflect.TypeFor[V]()

	return Expr[V]{e.core.binaryExpr("+", other.core, t, t)}
}

// MinusExpr subtracts another expression.
func (e Expr[V]) MinusExpr(other Expr[V]) Expr[V] {
	t := reflect.TypeFor[V]()

	return Expr[V]{e.core.binaryExpr("-", other.core, t, t)}
}

// TimesExpr multiplies by another expression, such as another column:
//
//	revenue := ant.SumExpr(ant.Col(&Items.Price).TimesExpr(ant.Col(&Items.Quantity)))
//
// The other can be of another type, as a decimal price times a whole quantity is,
// and the result has the type of the first.
func (e Expr[V]) TimesExpr[N any](other Expr[N]) Expr[V] {
	return Expr[V]{e.core.binaryExpr("*", other.core, reflect.TypeFor[V](), reflect.TypeFor[N]())}
}

// DivExpr divides by another expression, which can be of another type, as with
// TimesExpr. Two integers divide as with Div. A zero divides into an error on
// PostgreSQL and SQL Server, and into NULL on the others.
func (e Expr[V]) DivExpr[N any](other Expr[N]) Expr[V] {
	return Expr[V]{e.core.binaryExpr("/", other.core, reflect.TypeFor[V](), reflect.TypeFor[N]())}
}

// Over makes an aggregate or ranking function a window function.
func (e Expr[V]) Over(w Window) Expr[V] { return Expr[V]{e.core.over(w)} }

// Filter limits an aggregate to rows that meet conds.
func (e Expr[V]) Filter(conds ...Cond) Expr[V] { return Expr[V]{e.core.filter(conds)} }

// Asc orders by the expression, ascending.
func (e Expr[V]) Asc() Sort { return e.core.sort(false) }

// Desc orders by the expression, descending.
func (e Expr[V]) Desc() Sort { return e.core.sort(true) }

// Sort is one term of an ordering, from Asc or Desc.
type Sort struct {
	order qb.Order
	refs  []*meta.Model
	err   error
}

// NullsFirst sorts NULL values before all others.
func (s Sort) NullsFirst() Sort {
	s.order.Nulls = qb.NullsFirst

	return s
}

// NullsLast sorts NULL values after all others.
func (s Sort) NullsLast() Sort {
	s.order.Nulls = qb.NullsLast

	return s
}

// Mapping sets one field of a projection, from Into or IntoExpr.
type Mapping struct {
	dst   *meta.Field
	owner *meta.Model // dst's model, for the error when it is not the projected type
	node  qb.Expr
	refs  []*meta.Model
	err   error
}

// Into maps a column to a field of the projected type. dst is a field of a
// probe of that type, and src a field of a probe in the query.
func Into[V any](dst *V, src *V) Mapping {
	return into(pointerTo(dst), columnExpr(pointerTo(src)))
}

// IntoExpr maps an expression to a field of the projected type.
func IntoExpr[V any](dst *V, src Expr[V]) Mapping { return into(pointerTo(dst), src.core) }

func into(dst fieldPointer, src expression) Mapping {
	if src.err != nil {
		return Mapping{err: src.err}
	}

	f, owner, err := fieldOf(dst)
	if err != nil {
		return Mapping{err: err}
	}

	return Mapping{
		dst:   f,
		owner: owner,
		node:  src.node,
		refs:  src.refs,
	}
}

func relatedExpr(rel fieldPointer, conds []Cond, value func(alias string) qb.Expr) expression {
	sub, err := rowsOf(rel, conds, value)
	if err != nil {
		return expression{err: err}
	}

	return expression{
		node: qb.Subquery{Select: sub.stmt, Deferred: sub.deferred, Relation: true},
		refs: sub.refs,
	}
}

// CountRelated counts the rows related through a one-to-many relation that
// meet conds. Use it with Query.With or in a Mapping.
func CountRelated[R any](rel *[]R, conds ...Cond) Expr[int64] {
	return Expr[int64]{relatedExpr(pointerTo(rel), conds, func(string) qb.Expr {
		return qb.Func{Name: "COUNT", Args: []qb.Expr{qb.Star{}}}
	})}
}

// aggregateRelated applies an aggregate to a field of the related rows.
func aggregateRelated(
	name string,
	rel fieldPointer,
	field fieldPointer,
	conds []Cond,
	wrap func(qb.Expr) qb.Expr,
) expression {
	f, _, err := readFieldOf(field)
	if err != nil {
		return expression{err: err}
	}

	e := relatedExpr(rel, conds, func(alias string) qb.Expr {
		var value qb.Expr = qb.Column{Alias: alias, Name: f.Column}

		if j := f.JSONPath; j != nil {
			value = qb.JSONValue{
				Doc:  qb.Column{Alias: alias, Name: j.Column.Column},
				Path: j.Keys,
				As:   j.As,
			}
		}

		return wrap(qb.Func{Name: name, Args: []qb.Expr{value}})
	})

	// A sum or an average has a type of its own.
	if name == "MIN" || name == "MAX" {
		return e.of(f)
	}

	return e
}

func unchanged(e qb.Expr) qb.Expr { return e }

func orZero(sum qb.Expr) qb.Expr {
	return qb.Func{Name: "COALESCE", Args: []qb.Expr{sum, qb.Fragment{SQL: "0"}}}
}

// SumRelated adds up a field of the related rows, giving zero if there are
// none. The field is of any type the database adds up, such as a number, a
// decimal, or a pointer or sql.Null of one, as with Sum.
func SumRelated[R, V any](rel *[]R, field *V, conds ...Cond) Expr[V] {
	return Expr[V]{aggregateRelated("SUM", pointerTo(rel), pointerTo(field), conds, orZero)}
}

// AvgRelated averages a field of the related rows. It is NULL if there are
// none.
func AvgRelated[R, V any](rel *[]R, field *V, conds ...Cond) Expr[sql.Null[float64]] {
	return Expr[sql.Null[float64]]{
		aggregateRelated("AVG", pointerTo(rel), pointerTo(field), conds, unchanged),
	}
}

// MinRelated returns the smallest value of a field of the related rows. It is
// NULL if there are none. The field is of any type the database orders, as
// with OrderBy.
func MinRelated[R, V any](rel *[]R, field *V, conds ...Cond) Expr[sql.Null[V]] {
	return Expr[sql.Null[V]]{
		aggregateRelated("MIN", pointerTo(rel), pointerTo(field), conds, unchanged),
	}
}

// MaxRelated returns the largest value of a field of the related rows. It is
// NULL if there are none.
func MaxRelated[R, V any](rel *[]R, field *V, conds ...Cond) Expr[sql.Null[V]] {
	return Expr[sql.Null[V]]{
		aggregateRelated("MAX", pointerTo(rel), pointerTo(field), conds, unchanged),
	}
}

func function(name string, distinct bool, args ...expression) expression {
	f := qb.Func{Name: name, Distinct: distinct}

	var refs []*meta.Model

	nullable := false

	for _, a := range args {
		if a.err != nil {
			return expression{err: a.err}
		}

		f.Args = append(f.Args, a.node)
		refs = append(refs, a.refs...)
		nullable = nullable || a.nullable
	}

	// A value given with a sensitive column is as secret as the column.
	if readsSensitive(f, refs) {
		hideBare(f.Args)
	}

	// A function of a column that can hold NULL is NULL with it, so Ne of
	// LOWER(nick) matches NULL as Ne of nick does.
	return expression{node: f, refs: refs, nullable: nullable}
}

// columnFunc is a function of one column.
func columnFunc(name string, field fieldPointer) expression {
	return function(name, false, columnExpr(field))
}

// valueFunc is a function of e that gives one of its values, as MIN does.
func valueFunc(name string, e expression) expression {
	return function(name, false, e).of(e.column)
}

// Count counts rows.
func Count() Expr[int64] { return Expr[int64]{countAll()} }

// CountNonNull counts rows where field is not NULL. CountOf runs it over a query.
func CountNonNull[V any](field *V) Expr[int64] {
	return Expr[int64]{columnFunc("COUNT", pointerTo(field))}
}

// CountDistinct counts the different non-NULL values of field.
func CountDistinct[V any](
	field *V,
) Expr[int64] {
	return Expr[int64]{function("COUNT", true, columnExpr(pointerTo(field)))}
}

// Sum adds up a column of any type the database adds up, such as a number, a
// decimal, or a pointer or sql.Null of one. It is NULL over no rows, or over
// rows that are all NULL, which a pointer or an sql.Null reads as such and
// another type as its zero value.
func Sum[V any](field *V) Expr[V] { return Expr[V]{columnFunc("SUM", pointerTo(field))} }

// Avg averages a column of any type the database averages, as a float64.
func Avg[V any](field *V) Expr[float64] {
	return Expr[float64]{columnFunc("AVG", pointerTo(field))}
}

// SumExpr is Sum of an expression, such as a price times a quantity.
func SumExpr[V any](e Expr[V]) Expr[V] { return Expr[V]{function("SUM", false, e.core)} }

// AvgExpr is Avg of an expression.
func AvgExpr[V any](e Expr[V]) Expr[float64] {
	return Expr[float64]{function("AVG", false, e.core)}
}

// MinExpr is Min of an expression.
func MinExpr[V any](e Expr[V]) Expr[V] { return Expr[V]{valueFunc("MIN", e.core)} }

// MaxExpr is Max of an expression.
func MaxExpr[V any](e Expr[V]) Expr[V] { return Expr[V]{valueFunc("MAX", e.core)} }

// Min returns a column's smallest value. The column is of any type the
// database orders, as with OrderBy, and Max is the same.
func Min[V any](field *V) Expr[V] {
	return Expr[V]{valueFunc("MIN", columnExpr(pointerTo(field)))}
}

// Max returns a column's largest value.
func Max[V any](field *V) Expr[V] {
	return Expr[V]{valueFunc("MAX", columnExpr(pointerTo(field)))}
}

// Nullable reads e as an sql.Null[V], for an expression that can be NULL where
// V can't hold it: Max over no rows, or a column of a left join's side. A
// projection reads such a NULL into a plain V field as its zero value; an
// sql.Null field tells it from a stored zero.
func Nullable[V any](e Expr[V]) Expr[sql.Null[V]] {
	e.core.nullable = true

	return Expr[sql.Null[V]](e)
}

// NullablePtr reads e as a *V, for an expression of a column that can't be NULL
// where the type of a pointer field is wanted, as Nullable does for sql.Null. The
// SQL stays the same:
//
//	ant.InSub(&Posts.EditorID, ant.SubExpr(admins, ant.NullablePtr(ant.Col(&Users.ID))))
//
// For the way back, from a *V to a V, Coalesce says what NULL becomes.
func NullablePtr[V any](e Expr[V]) Expr[*V] {
	e.core.nullable = true

	return Expr[*V](e)
}

// Func calls a database function by name. Arguments that are an Expr render
// inline, and any other is a bound value. The name is not quoted, so it must
// never come from untrusted input.
func Func[R any](name string, args ...any) Expr[R] { return Expr[R]{funcExpr(name, args...)} }

func funcExpr(name string, args ...any) expression {
	nodes := make([]expression, len(args))

	for i, a := range args {
		if e, ok := a.(exprNode); ok {
			nodes[i] = e.untyped()
		} else {
			nodes[i] = expression{node: qb.Param{Value: a}}
		}
	}

	return function(name, false, nodes...)
}

// Coalesce returns the first non-NULL of field and fallback.
func Coalesce[V any](
	field *V,
	fallback V,
) Expr[V] {
	return Expr[V]{coalesce(columnExpr(pointerTo(field)), fallback)}
}

func coalesce(column expression, fallback any) expression {
	if column.isDay() {
		fallback = markDay(fallback)
	}

	return function("COALESCE", false, column, expression{node: qb.Param{Value: fallback}}).
		of(column.column)
}

// Lower lowercases a text column. The field is text of any Go type, such as a
// string, a *string or an sql.Null[string], here and in Upper, Length and
// Collate, and NULL stays NULL.
func Lower[V any](field *V) Expr[V] { return Expr[V]{columnFunc("LOWER", pointerTo(field))} }

// Upper uppercases a text column.
func Upper[V any](field *V) Expr[V] { return Expr[V]{columnFunc("UPPER", pointerTo(field))} }

// Length returns the length of a text column, in characters. SQL Server
// counts a character outside the Basic Multilingual Plane, such as an emoji, as
// two, unless the column's collation is one of those for supplementary
// characters, whose names end in _SC or have _SC_ in them.
//
// The spaces that pad a fixed-width column are not counted. SQL Server needs the
// model to declare the column with Fixed for that: it counts the padding of a
// CHAR or NCHAR column the model does not declare so.
func Length[V any](field *V) Expr[int] {
	return Expr[int]{length(pointerTo(field))}
}

func length(field fieldPointer) expression {
	column, _, err := readFieldOf(field)
	if err != nil {
		return expression{err: err}
	}

	e := columnFunc("LENGTH", field)

	if f, ok := e.node.(qb.Func); ok {
		f.Chars = !holdsBytes(field.valueType())
		f.Fixed = &column.Storage.Fixed
		e.node = f
	}

	return e
}

// holdsBytes reports whether t is a []byte, or a pointer to or sql.Null of one.
func holdsBytes(t reflect.Type) bool {
	switch {
	case t.Kind() == reflect.Pointer:
		return holdsBytes(t.Elem())
	case t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null["):
		return holdsBytes(t.Field(0).Type)
	}

	return t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8
}

// Collate applies a collation to a text column.
func Collate[V any](field *V, collation string) Expr[V] {
	e := columnExpr(pointerTo(field))

	return Expr[V]{expression{
		node:     qb.Collate{Value: e.node, Collation: collation},
		refs:     e.refs,
		err:      e.err,
		nullable: e.nullable,
	}}
}

// DatePart extracts part of a date column, such as "year" or "month". The field
// is a time of any Go type, as with Past.
// It returns ErrUnsupported on databases other than PostgreSQL.
func DatePart[V any](field *V, part string) Expr[float64] {
	e := rawExpr("DATE_PART(?, ?)", []any{part, columnExpr(pointerTo(field))})
	e.node = needing(e.node, dialect.DatePart)

	return Expr[float64]{e}
}

// RowNumber numbers rows within a window, from 1.
func RowNumber() Expr[int64] { return Expr[int64]{expression{node: qb.Func{Name: "ROW_NUMBER"}}} }

// Rank ranks rows within a window, leaving gaps after ties.
func Rank() Expr[int64] { return Expr[int64]{expression{node: qb.Func{Name: "RANK"}}} }

// DenseRank ranks rows within a window, with no gaps after ties.
func DenseRank() Expr[int64] { return Expr[int64]{expression{node: qb.Func{Name: "DENSE_RANK"}}} }

// Lag returns field from the previous row of a window.
func Lag[V any](
	field *V,
) Expr[sql.Null[V]] {
	return Expr[sql.Null[V]]{valueFunc("LAG", columnExpr(pointerTo(field)))}
}

// Lead returns field from the next row of a window.
func Lead[V any](
	field *V,
) Expr[sql.Null[V]] {
	return Expr[sql.Null[V]]{valueFunc("LEAD", columnExpr(pointerTo(field)))}
}

// Window is an OVER clause, from PartitionBy or OrderedBy.
type Window struct {
	partition []qb.Expr
	order     []qb.Order
	refs      []*meta.Model
	err       error
}

// PartitionBy starts a window divided by a column.
func PartitionBy[V any](field *V) Window {
	return Window{}.PartitionBy(columnExpr(pointerTo(field)))
}

// OrderedBy starts a window over all rows in the given order.
func OrderedBy(terms ...Sort) Window { return Window{}.OrderBy(terms...) }

// PartitionBy divides the window by more expressions.
func (w Window) PartitionBy(exprs ...exprNode) Window {
	w.partition = slices.Clone(w.partition)

	for _, e := range exprs {
		by := e.untyped()
		if by.err != nil {
			w.err = by.err

			continue
		}

		w.partition = append(w.partition, by.node)
		w.refs = append(slices.Clone(w.refs), by.refs...)
	}

	return w
}

// OrderBy orders rows within the window.
func (w Window) OrderBy(terms ...Sort) Window {
	w.order = slices.Clone(w.order)

	for _, s := range terms {
		if s.err != nil {
			w.err = s.err

			continue
		}

		w.order = append(w.order, s.order)
		w.refs = append(slices.Clone(w.refs), s.refs...)
	}

	return w
}

// CaseExpr builds a CASE expression. See Case.
type CaseExpr[V any] struct {
	node qb.Case
	refs []*meta.Model
	err  error
}

// Case starts a CASE expression:
//
//	ant.Case[string]().When(ant.Lt(&Users.Age, 18), "minor").Else("adult")
func Case[V any]() CaseExpr[V] { return CaseExpr[V]{} }

// When adds a branch.
func (c CaseExpr[V]) When(cond Cond, then V) CaseExpr[V] {
	if cond.err != nil {
		c.err = cond.err

		return c
	}

	c.node.Whens = append(
		slices.Clone(c.node.Whens),
		qb.When{If: cond.node, Then: qb.Param{Value: then}},
	)

	c.refs = append(slices.Clone(c.refs), cond.refs...)

	return c
}

// WhenExpr adds a branch whose result is an expression, such as another column.
func (c CaseExpr[V]) WhenExpr(cond Cond, then Expr[V]) CaseExpr[V] {
	if cond.err != nil || then.core.err != nil {
		c.err = errors.Join(cond.err, then.core.err)

		return c
	}

	c.node.Whens = append(slices.Clone(c.node.Whens), qb.When{If: cond.node, Then: then.core.node})
	c.refs = append(append(slices.Clone(c.refs), cond.refs...), then.core.refs...)

	return c
}

// ElseExpr finishes the expression, with an expression for rows no branch matched.
func (c CaseExpr[V]) ElseExpr(value Expr[V]) Expr[V] {
	c.node.Else = value.core.node
	c.refs = append(slices.Clone(c.refs), value.core.refs...)

	return Expr[V]{expression{
		node: c.hide(),
		refs: c.refs,
		err:  errors.Join(c.err, value.core.err),
	}}
}

// Else finishes the expression with a value for when no branch matches.
func (c CaseExpr[V]) Else(value V) Expr[V] {
	c.node.Else = qb.Param{Value: value}

	return Expr[V]{expression{node: c.hide(), refs: c.refs, err: c.err}}
}

// End finishes the expression, which is NULL when no branch matches.
func (c CaseExpr[V]) End() Expr[sql.Null[V]] {
	return Expr[sql.Null[V]]{expression{node: c.hide(), refs: c.refs, err: c.err}}
}

// hide returns the CASE with its values hidden from logs if it reads a
// sensitive column: what it picks tells what the column holds.
func (c CaseExpr[V]) hide[_ Lazy]() qb.Case {
	if !readsSensitive(c.node, c.refs) {
		return c.node
	}

	out := qb.Case{Whens: slices.Clone(c.node.Whens), Else: c.node.Else}

	for i, w := range out.Whens {
		then := []qb.Expr{w.Then}
		hideBare(then)
		out.Whens[i].Then = then[0]
	}

	if out.Else != nil {
		other := []qb.Expr{out.Else}
		hideBare(other)
		out.Else = other[0]
	}

	return out
}
