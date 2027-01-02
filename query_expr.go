package ant

import (
	"database/sql"
	"errors"
	"math/big"
	"reflect"
	"slices"
	"strings"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

// Expr is a typed SQL expression: a column, an aggregate, or a raw fragment.
// V is the Go type it produces, so comparisons and mappings are checked by the
// compiler.
type Expr[V any] struct {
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
func (e Expr[V]) of(f *meta.Field) Expr[V] {
	e.column = f

	return e
}

// isDay reports whether e gives the values of a column declared date.
func (e Expr[V]) isDay() bool { return e.column != nil && e.column.IsDate() }

// Col returns the expression for a column, or for a value inside an ant.JSON
// column, as &Users.Meta.V.Address.City, read as its Go type (decision 217).
func Col[V any](field *V) Expr[V] {
	f, model, err := valueOf(field)
	if err != nil {
		return Expr[V]{err: err}
	}

	return Expr[V]{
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
func SQL[V any](text string, args ...any) Expr[V] {
	e := Expr[V]{}

	nodes := make([]qb.Expr, len(args))

	for i, a := range args {
		if inner, ok := a.(exprNode); ok {
			node, refs, err := inner.parts()
			if err != nil {
				e.err = err

				return e
			}

			nodes[i] = node

			e.refs = append(e.refs, refs...)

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
func FailedExpr[V any](err error) Expr[V] { return Expr[V]{err: err} }

// exprNode is an Expr of any type.
type exprNode interface {
	parts() (qb.Expr, []*meta.Model, error)
	// canBeNull says the expression reads a column that can hold NULL.
	canBeNull() bool
}

func (e Expr[V]) parts() (qb.Expr, []*meta.Model, error) { return e.node, e.refs, e.err }

func (e Expr[V]) canBeNull() bool { return e.nullable }

func (e Expr[V]) compare(op qb.Op, v V) Cond {
	var value any = v

	if e.isDay() {
		value = markDay(v)
	}

	node := qb.CompareValue(e.node, op, hidden(value, readsSensitive(e.node, e.refs)).Value)
	node.Decimal = isDecimal(reflect.TypeFor[V]())

	return Cond{node: node, refs: e.refs, err: e.err}
}

// Eq matches rows where the expression equals v. A v stored as NULL, such as a
// nil pointer or an invalid sql.Null[T], matches NULL, as with ant.Eq, and Not
// of Eq is Ne.
func (e Expr[V]) Eq(v V) Cond {
	if isNull(v) {
		return e.IsNull()
	}

	return e.equality(v, false)
}

// Ne matches rows where the expression does not equal v. On a column that can
// hold NULL, or an expression over one, a NULL matches a non-NULL v, and a v
// stored as NULL matches the non-NULL values, as with ant.Ne.
func (e Expr[V]) Ne(v V) Cond {
	if isNull(v) {
		return e.IsNotNull()
	}

	return e.equality(v, true)
}

// equality is Eq, or Ne with ne, of a value not stored as NULL, as ant.Eq and
// ant.Ne are.
func (e Expr[V]) equality(v V, ne bool) Cond {
	eq := e.compare(qb.OpEq, v)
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

// Gt matches rows where the expression is greater than v.
func (e Expr[V]) Gt(v V) Cond { return e.compare(qb.OpGt, v) }

// Gte matches rows where the expression is greater than or equal to v.
func (e Expr[V]) Gte(v V) Cond { return e.compare(qb.OpGte, v) }

// Lt matches rows where the expression is less than v.
func (e Expr[V]) Lt(v V) Cond { return e.compare(qb.OpLt, v) }

// Lte matches rows where the expression is less than or equal to v.
func (e Expr[V]) Lte(v V) Cond { return e.compare(qb.OpLte, v) }

func (e Expr[V]) compareExpr(op qb.Op, other Expr[V]) Cond {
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

// EqExpr matches rows where two expressions are equal.
func (e Expr[V]) EqExpr(other Expr[V]) Cond { return e.compareExpr(qb.OpEq, other) }

// GtExpr matches rows where the expression is greater than another expression.
func (e Expr[V]) GtExpr(other Expr[V]) Cond { return e.compareExpr(qb.OpGt, other) }

// LtExpr matches rows where the expression is less than another expression.
func (e Expr[V]) LtExpr(other Expr[V]) Cond { return e.compareExpr(qb.OpLt, other) }

// IsNull matches rows where the expression is NULL.
func (e Expr[V]) IsNull() Cond {
	return Cond{node: qb.IsNull{Left: e.node}, refs: e.refs, err: e.err}
}

// IsNotNull matches rows where the expression is not NULL.
func (e Expr[V]) IsNotNull() Cond {
	return Cond{node: qb.IsNull{Left: e.node, Negate: true}, refs: e.refs, err: e.err}
}

// holdsInteger reports whether a V is an integer, or a pointer to or sql.Null of one.
func holdsInteger[V any]() bool {
	return isInteger(heldType(reflect.TypeFor[V]()))
}

func (e Expr[V]) binary(op string, v V) Expr[V] {
	return Expr[V]{
		node: qb.Binary{
			Left:    e.node,
			Op:      op,
			Right:   hidden(v, readsSensitive(e.node, e.refs)),
			Integer: holdsInteger[V](),
		},
		refs:     e.refs,
		err:      e.err,
		nullable: e.nullable,
	}
}

// Plus adds v.
func (e Expr[V]) Plus(v V) Expr[V] { return e.binary("+", v) }

// Minus subtracts v.
func (e Expr[V]) Minus(v V) Expr[V] { return e.binary("-", v) }

// Times multiplies by v.
func (e Expr[V]) Times(v V) Expr[V] { return e.binary("*", v) }

// Div divides by v. On an integer it cuts the fraction off, toward zero, as Go
// does, on every database: MySQL and MariaDB write it DIV, and PostgreSQL div(),
// since the sum of a bigint there is a numeric, which / divides exactly.
func (e Expr[V]) Div(v V) Expr[V] { return e.binary("/", v) }

// binaryExpr is binary with another expression in place of a value.
func (e Expr[V]) binaryExpr[N any](op string, other Expr[N]) Expr[V] {
	return Expr[V]{
		node: qb.Binary{
			Left:    e.node,
			Op:      op,
			Right:   other.node,
			Integer: holdsInteger[V]() && holdsInteger[N](),
		},
		refs:     slices.Concat(e.refs, other.refs),
		err:      errors.Join(e.err, other.err),
		nullable: e.nullable || other.nullable,
	}
}

// PlusExpr adds another expression.
func (e Expr[V]) PlusExpr(other Expr[V]) Expr[V] { return e.binaryExpr("+", other) }

// MinusExpr subtracts another expression.
func (e Expr[V]) MinusExpr(other Expr[V]) Expr[V] { return e.binaryExpr("-", other) }

// TimesExpr multiplies by another expression, such as another column:
//
//	revenue := ant.SumExpr(ant.Col(&Items.Price).TimesExpr(ant.Col(&Items.Quantity)))
//
// The other can be of another type, as a decimal price times a whole quantity is,
// and the result has the type of the first.
func (e Expr[V]) TimesExpr[N any](other Expr[N]) Expr[V] { return e.binaryExpr("*", other) }

// DivExpr divides by another expression, which can be of another type, as with
// TimesExpr. Two integers divide as with Div. A zero divides into an error on
// PostgreSQL and SQL Server, and into NULL on the others.
func (e Expr[V]) DivExpr[N any](other Expr[N]) Expr[V] { return e.binaryExpr("/", other) }

// Over makes an aggregate or ranking function a window function.
func (e Expr[V]) Over(w Window) Expr[V] {
	if e.err != nil {
		return e
	}

	f, ok := e.node.(qb.Func)
	if !ok {
		return Expr[V]{err: errors.New("ant: Over needs a function")}
	}

	if w.err != nil {
		return Expr[V]{err: w.err}
	}

	f.Over = &qb.Window{PartitionBy: w.partition, OrderBy: w.order}

	return Expr[V]{
		node:     f,
		refs:     slices.Concat(e.refs, w.refs),
		nullable: e.nullable,
		column:   e.column,
	}
}

// Filter limits an aggregate to rows that meet conds.
func (e Expr[V]) Filter(conds ...Cond) Expr[V] {
	if e.err != nil {
		return e
	}

	f, ok := e.node.(qb.Func)
	if !ok {
		return Expr[V]{err: errors.New("ant: Filter needs a function")}
	}

	// Others can be made from e too, so what it holds is not appended to.
	refs := slices.Clone(e.refs)
	f.Filter = slices.Clone(f.Filter)

	for _, c := range conds {
		if c.err != nil {
			return Expr[V]{err: c.err}
		}

		refs = append(refs, c.refs...)
		f.Filter = append(f.Filter, c.node)
	}

	return Expr[V]{
		node:     f,
		refs:     refs,
		nullable: e.nullable,
		column:   e.column,
	}
}

// Asc orders by the expression, ascending.
func (e Expr[V]) Asc() Sort {
	return Sort{order: qb.Order{Value: e.node}, refs: e.refs, err: e.err}
}

// Desc orders by the expression, descending.
func (e Expr[V]) Desc() Sort {
	return Sort{order: qb.Order{Value: e.node, Desc: true}, refs: e.refs, err: e.err}
}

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
func Into[V any](dst *V, src *V) Mapping { return IntoExpr(dst, Col(src)) }

// IntoExpr maps an expression to a field of the projected type.
func IntoExpr[V any](dst *V, src Expr[V]) Mapping {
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

// Number is a Go number type.
//
// Deprecated: Sum, Avg, Inc and the other arithmetic helpers take a field of
// any type, as the database adds up a pointer, an sql.Null or a decimal as
// well, so none of them uses Number any more. It is kept for code that names
// it.
type Number interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 |
		~float32 | ~float64
}

func relatedExpr[O, R, V any](rel *V, conds []Cond, value func(alias string) qb.Expr) Expr[O] {
	sub, err := rowsOf(rel, conds, value)
	if err != nil {
		return Expr[O]{err: err}
	}

	return Expr[O]{
		node: qb.Subquery{Select: sub.stmt, Deferred: sub.deferred, Relation: true},
		refs: sub.refs,
	}
}

// CountRelated counts the rows related through a one-to-many relation that
// meet conds. Use it with Query.With or in a Mapping.
func CountRelated[R any](rel *[]R, conds ...Cond) Expr[int64] {
	return relatedExpr[int64, R](rel, conds, func(string) qb.Expr {
		return qb.Func{Name: "COUNT", Args: []qb.Expr{qb.Star{}}}
	})
}

// aggregateRelated applies an aggregate to a field of the related rows.
func aggregateRelated[O, R, V any](
	name string,
	rel *[]R,
	field *V,
	conds []Cond,
	wrap func(qb.Expr) qb.Expr,
) Expr[O] {
	f, _, err := readFieldOf(field)
	if err != nil {
		return Expr[O]{err: err}
	}

	e := relatedExpr[O, R](rel, conds, func(alias string) qb.Expr {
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

// SumRelated adds up a field of the related rows, giving zero if there are
// none. The field is of any type the database adds up, such as a number, a
// decimal, or a pointer or sql.Null of one, as with Sum.
func SumRelated[R, V any](rel *[]R, field *V, conds ...Cond) Expr[V] {
	return aggregateRelated[V](`SUM`, rel, field, conds, func(sum qb.Expr) qb.Expr {
		return qb.Func{Name: "COALESCE", Args: []qb.Expr{sum, qb.Fragment{SQL: "0"}}}
	})
}

// AvgRelated averages a field of the related rows. It is NULL if there are
// none.
func AvgRelated[R, V any](rel *[]R, field *V, conds ...Cond) Expr[sql.Null[float64]] {
	return aggregateRelated[sql.Null[float64]]("AVG", rel, field, conds, unchanged)
}

// MinRelated returns the smallest value of a field of the related rows. It is
// NULL if there are none. The field is of any type the database orders, as
// with OrderBy.
func MinRelated[R, V any](rel *[]R, field *V, conds ...Cond) Expr[sql.Null[V]] {
	return aggregateRelated[sql.Null[V]]("MIN", rel, field, conds, unchanged)
}

// MaxRelated returns the largest value of a field of the related rows. It is
// NULL if there are none.
func MaxRelated[R, V any](rel *[]R, field *V, conds ...Cond) Expr[sql.Null[V]] {
	return aggregateRelated[sql.Null[V]]("MAX", rel, field, conds, unchanged)
}

func function[O any](name string, distinct bool, args ...exprNode) Expr[O] {
	f := qb.Func{Name: name, Distinct: distinct}

	var refs []*meta.Model

	nullable := false

	for _, a := range args {
		node, r, err := a.parts()
		if err != nil {
			return Expr[O]{err: err}
		}

		f.Args = append(f.Args, node)
		refs = append(refs, r...)
		nullable = nullable || a.canBeNull()
	}

	// A value given with a sensitive column is as secret as the column.
	if readsSensitive(f, refs) {
		hideBare(f.Args)
	}

	// A function of a column that can hold NULL is NULL with it, so Ne of
	// LOWER(nick) matches NULL as Ne of nick does.
	return Expr[O]{node: f, refs: refs, nullable: nullable}
}

// Count counts rows.
func Count() Expr[int64] {
	return Expr[int64]{node: qb.Func{Name: "COUNT", Args: []qb.Expr{qb.Star{}}}}
}

// CountNonNull counts rows where field is not NULL. CountOf runs it over a query.
func CountNonNull[V any](field *V) Expr[int64] {
	return function[int64]("COUNT", false, Col(field))
}

// CountDistinct counts the different non-NULL values of field.
func CountDistinct[V any](
	field *V,
) Expr[int64] {
	return function[int64]("COUNT", true, Col(field))
}

// Sum adds up a column of any type the database adds up, such as a number, a
// decimal, or a pointer or sql.Null of one. It is NULL over no rows, or over
// rows that are all NULL, which a pointer or an sql.Null reads as such and
// another type as its zero value.
func Sum[V any](field *V) Expr[V] { return function[V]("SUM", false, Col(field)) }

// Avg averages a column of any type the database averages, as a float64.
func Avg[V any](field *V) Expr[float64] { return function[float64]("AVG", false, Col(field)) }

// SumExpr is Sum of an expression, such as a price times a quantity.
func SumExpr[V any](e Expr[V]) Expr[V] { return function[V]("SUM", false, e) }

// AvgExpr is Avg of an expression.
func AvgExpr[V any](e Expr[V]) Expr[float64] { return function[float64]("AVG", false, e) }

// MinExpr is Min of an expression.
func MinExpr[V any](e Expr[V]) Expr[V] { return function[V]("MIN", false, e).of(e.column) }

// MaxExpr is Max of an expression.
func MaxExpr[V any](e Expr[V]) Expr[V] { return function[V]("MAX", false, e).of(e.column) }

// Min returns a column's smallest value. The column is of any type the
// database orders, as with OrderBy, and Max is the same.
func Min[V any](field *V) Expr[V] {
	column := Col(field)

	return function[V]("MIN", false, column).of(column.column)
}

// Max returns a column's largest value.
func Max[V any](field *V) Expr[V] {
	column := Col(field)

	return function[V]("MAX", false, column).of(column.column)
}

// Nullable reads e as an sql.Null[V], for an expression that can be NULL where
// V can't hold it: Max over no rows, or a column of a left join's side. A
// projection reads such a NULL into a plain V field as its zero value; an
// sql.Null field tells it from a stored zero.
func Nullable[V any](e Expr[V]) Expr[sql.Null[V]] {
	return Expr[sql.Null[V]]{
		node:     e.node,
		refs:     e.refs,
		err:      e.err,
		nullable: true,
		column:   e.column,
	}
}

// NullablePtr reads e as a *V, for an expression of a column that can't be NULL
// where the type of a pointer field is wanted, as Nullable does for sql.Null. The
// SQL stays the same:
//
//	ant.InSub(&Posts.EditorID, ant.SubExpr(admins, ant.NullablePtr(ant.Col(&Users.ID))))
//
// For the way back, from a *V to a V, Coalesce says what NULL becomes.
func NullablePtr[V any](e Expr[V]) Expr[*V] {
	return Expr[*V]{
		node:     e.node,
		refs:     e.refs,
		err:      e.err,
		nullable: true,
		column:   e.column,
	}
}

// Func calls a database function by name. Arguments that are an Expr render
// inline, and any other is a bound value. The name is not quoted, so it must
// never come from untrusted input.
func Func[R any](name string, args ...any) Expr[R] {
	var nodes []exprNode

	for _, a := range args {
		if e, ok := a.(exprNode); ok {
			nodes = append(nodes, e)
		} else {
			nodes = append(nodes, Expr[any]{node: qb.Param{Value: a}})
		}
	}

	return function[R](name, false, nodes...)
}

// Coalesce returns the first non-NULL of field and fallback.
func Coalesce[V any](
	field *V,
	fallback V,
) Expr[V] {
	column := Col(field)

	if column.isDay() {
		day := Expr[V]{node: qb.Param{Value: markDay(fallback)}}

		return Func[V]("COALESCE", column, day).of(column.column)
	}

	return Func[V]("COALESCE", column, fallback).of(column.column)
}

// Lower lowercases a text column. The field is text of any Go type, such as a
// string, a *string or an sql.Null[string], here and in Upper, Length and
// Collate, and NULL stays NULL.
func Lower[V any](field *V) Expr[V] { return function[V]("LOWER", false, Col(field)) }

// Upper uppercases a text column.
func Upper[V any](field *V) Expr[V] { return function[V]("UPPER", false, Col(field)) }

// Length returns the length of a text column, in characters. SQL Server
// counts a character outside the Basic Multilingual Plane, such as an emoji, as
// two, unless the column's collation is one of those for supplementary
// characters, whose names end in _SC or have _SC_ in them.
//
// The spaces that pad a fixed-width column are not counted. SQL Server needs the
// model to declare the column with Fixed for that: it counts the padding of a
// CHAR or NCHAR column the model does not declare so.
func Length[V any](field *V) Expr[int] {
	column, _, err := readFieldOf(field)
	if err != nil {
		return Expr[int]{err: err}
	}

	length := function[int]("LENGTH", false, Col(field))

	if f, ok := length.node.(qb.Func); ok {
		f.Chars = !holdsBytes(reflect.TypeFor[V]())
		f.Fixed = &column.Storage.Fixed
		length.node = f
	}

	return length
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
	e := Col(field)

	return Expr[V]{
		node:     qb.Collate{Value: e.node, Collation: collation},
		refs:     e.refs,
		err:      e.err,
		nullable: e.nullable,
	}
}

// DatePart extracts part of a date column, such as "year" or "month". The field
// is a time of any Go type, as with Past.
// It returns ErrUnsupported on databases other than PostgreSQL.
func DatePart[V any](field *V, part string) Expr[float64] {
	e := SQL[float64]("DATE_PART(?, ?)", part, Col(field))
	e.node = needing(e.node, dialect.DatePart)

	return e
}

// RowNumber numbers rows within a window, from 1.
func RowNumber() Expr[int64] { return Expr[int64]{node: qb.Func{Name: "ROW_NUMBER"}} }

// Rank ranks rows within a window, leaving gaps after ties.
func Rank() Expr[int64] { return Expr[int64]{node: qb.Func{Name: "RANK"}} }

// DenseRank ranks rows within a window, with no gaps after ties.
func DenseRank() Expr[int64] { return Expr[int64]{node: qb.Func{Name: "DENSE_RANK"}} }

// Lag returns field from the previous row of a window.
func Lag[V any](
	field *V,
) Expr[sql.Null[V]] {
	column := Col(field)

	return function[sql.Null[V]]("LAG", false, column).of(column.column)
}

// Lead returns field from the next row of a window.
func Lead[V any](
	field *V,
) Expr[sql.Null[V]] {
	column := Col(field)

	return function[sql.Null[V]]("LEAD", false, column).of(column.column)
}

// Window is an OVER clause, from PartitionBy or OrderedBy.
type Window struct {
	partition []qb.Expr
	order     []qb.Order
	refs      []*meta.Model
	err       error
}

// PartitionBy starts a window divided by a column.
func PartitionBy[V any](field *V) Window { return Window{}.PartitionBy(Col(field)) }

// OrderedBy starts a window over all rows in the given order.
func OrderedBy(terms ...Sort) Window { return Window{}.OrderBy(terms...) }

// PartitionBy divides the window by more expressions.
func (w Window) PartitionBy(exprs ...exprNode) Window {
	w.partition = slices.Clone(w.partition)

	for _, e := range exprs {
		node, refs, err := e.parts()
		if err != nil {
			w.err = err

			continue
		}

		w.partition = append(w.partition, node)
		w.refs = append(slices.Clone(w.refs), refs...)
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
	if cond.err != nil || then.err != nil {
		c.err = errors.Join(cond.err, then.err)

		return c
	}

	c.node.Whens = append(slices.Clone(c.node.Whens), qb.When{If: cond.node, Then: then.node})
	c.refs = append(append(slices.Clone(c.refs), cond.refs...), then.refs...)

	return c
}

// ElseExpr finishes the expression, with an expression for rows no branch matched.
func (c CaseExpr[V]) ElseExpr(value Expr[V]) Expr[V] {
	c.node.Else = value.node
	c.refs = append(slices.Clone(c.refs), value.refs...)

	return Expr[V]{
		node: c.hide(),
		refs: c.refs,
		err:  errors.Join(c.err, value.err),
	}
}

// Else finishes the expression with a value for when no branch matches.
func (c CaseExpr[V]) Else(value V) Expr[V] {
	c.node.Else = qb.Param{Value: value}

	return Expr[V]{node: c.hide(), refs: c.refs, err: c.err}
}

// End finishes the expression, which is NULL when no branch matches.
func (c CaseExpr[V]) End() Expr[sql.Null[V]] {
	return Expr[sql.Null[V]]{node: c.hide(), refs: c.refs, err: c.err}
}

// hide returns the CASE with its values hidden from logs if it reads a
// sensitive column: what it picks tells what the column holds.
func (c CaseExpr[V]) hide() qb.Case {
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

// isDecimal reports whether t holds a shopspring decimal: the Decimal itself,
// a pointer to one, a NullDecimal or sql.Null[Decimal], a type that embeds one,
// or a named type defined over one. The driver binds such a value as its string, so the type decides, not
// the value. Named by package path, as the DDL writers name it, so the
// dependency stays optional.
func isDecimal(t reflect.Type) bool {
	t = heldType(t)

	if t.PkgPath() == "github.com/shopspring/decimal" && t.Name() == "Decimal" {
		return true
	}

	if t.Kind() != reflect.Struct {
		return false
	}

	// A named type defined over Decimal (type Money decimal.Decimal) has the
	// same two fields, whatever its package: a value and an exponent.
	if t.NumField() == 2 {
		value := t.Field(0)
		exp := t.Field(1)

		if value.Name == "value" && value.Type == reflect.TypeFor[*big.Int]() &&
			exp.Name == "exp" &&
			exp.Type.Kind() == reflect.Int32 {
			return true
		}
	}

	for f := range t.Fields() {
		if f.Anonymous && isDecimal(f.Type) {
			return true
		}
	}

	return false
}
