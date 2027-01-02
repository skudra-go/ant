package ant

import (
	"cmp"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

// Ordered is cmp.Ordered with time.Time.
//
// Deprecated: ant's ordering and comparison helpers take a field of any type,
// as the database orders a pointer, an sql.Null, a uuid or a decimal as well,
// so none of them uses Ordered any more. It is kept for code that names it.
type Ordered interface {
	cmp.Ordered | time.Time
}

// Cond is a query condition. Errors in a condition surface at the terminal
// call of the query that uses it.
type Cond struct {
	node qb.Cond
	refs []*meta.Model
	err  error
	// depth is how many relation subqueries this condition nests, so each level names its table differently.
	depth int
	// opposite builds what Not makes of the condition, where SQL's NOT would
	// not match the rows it leaves out. Eq and Ne, and In and NotIn, on a
	// column that can hold NULL, are each other's opposite, and And and Or
	// pass theirs on by De Morgan. Nil means NOT node (decision 146).
	opposite func() qb.Cond
}

// negation is what Not makes of c.
func (c Cond) negation() qb.Cond {
	if c.opposite != nil {
		return c.opposite()
	}

	return qb.Not{Child: c.node}
}

// orNull is c OR column IS NULL, the form of Ne and NotIn on a column that can
// hold NULL, which matches it as Go's != does.
func orNull(c qb.Cond, column qb.Expr) qb.Cond {
	return qb.Or{Children: []qb.Cond{c, qb.IsNull{Left: column}}}
}

// on builds a condition on one column, or on a value inside a JSON column
// other than an object or an array, which only IsNull asks about.
func on(field fieldPointer, node func(qb.Expr) qb.Cond) Cond {
	f, model, err := valueOf(field)
	if err != nil {
		return Cond{err: err}
	}

	return onField(f, model, node)
}

// onField is on for a resolved field.
func onField(f *meta.Field, model *meta.Model, node func(qb.Expr) qb.Cond) Cond {
	built := node(model.ColumnOf(f))

	if f.Sensitive {
		built = hideParams(built)
	}

	return Cond{node: built, refs: model.Self()}
}

// hideParams marks the values a condition compares with as secret.
func hideParams(c qb.Cond) qb.Cond {
	hide := func(e qb.Expr) qb.Expr {
		if p, ok := qb.ParamOf(e); ok {
			return qb.Param{Value: qb.Secret{V: p.Value}}
		}

		return e
	}

	switch c := c.(type) {
	case *qb.Compare:
		return hideParams(*c)
	case qb.Compare:
		c.Right = hide(c.Right)

		return c
	case qb.In:
		values := make([]qb.Expr, len(c.Values))

		for i, v := range c.Values {
			values[i] = hide(v)
		}

		c.Values = values

		return c
	case qb.Between:
		c.Low, c.High = hide(c.Low), hide(c.High)

		return c
	case qb.And:
		c.Children = hideEach(c.Children)

		return c
	case qb.Or:
		c.Children = hideEach(c.Children)

		return c
	case qb.Not:
		c.Child = hideParams(c.Child)

		return c
	}

	return c
}

// hideEach is hideParams of each of conds, as In with nil and NotIn on a
// nullable column join their comparison with an IS NULL.
func hideEach(conds []qb.Cond) []qb.Cond {
	out := make([]qb.Cond, len(conds))

	for i, c := range conds {
		out[i] = hideParams(c)
	}

	return out
}

// compare is on for a comparison with a value, written out so that the most
// common condition allocates no closure.
func compare(field fieldPointer, op qb.Op, v any) Cond {
	f, model, err := valueOf(field)
	if err == nil && op != qb.OpLike && op != qb.OpILike {
		err = unordered(f, model)
	}

	if err != nil {
		return Cond{err: err}
	}

	v = asDay(f, v)

	if f.Sensitive {
		v = qb.Secret{V: v}
	}

	return Cond{
		node: qb.CompareValue(model.ColumnOf(f), op, v),
		refs: model.Self(),
	}
}

// nullCheck is IsNull or IsNotNull, which also ask whether an object or an
// array inside a JSON column is there.
func nullCheck(field fieldPointer, negate bool) Cond {
	f, model, err := readFieldOf(field)
	if err != nil {
		return Cond{err: err}
	}

	return onField(f, model, func(c qb.Expr) qb.Cond { return qb.IsNull{Left: c, Negate: negate} })
}

// unordered refuses an order comparison on a value inside a JSON column whose
// Go type writes its own JSON: it is read as text, which orders "10" before
// "9".
func unordered(f *meta.Field, model *meta.Model) error {
	if f.JSONPath == nil || !f.JSONPath.OwnJSON {
		return nil
	}

	return fmt.Errorf(
		"%w: %s.%s is %s, which writes its own JSON, so it compares as text: Eq, Ne and In work, ordering does not",
		ErrJSONPath,
		model.Type.Name(),
		f.Name,
		f.Type,
	)
}

// membership is In or NotIn. A value stored as NULL means what it means to Eq
// and Ne, IS NULL or IS NOT NULL, which SQL's IN cannot say: NULL IN (NULL) is
// unknown. Without one, NotIn on a column that can hold NULL matches NULL, as
// Ne does, and In and NotIn are each other's opposite under Not. With one, SQL's
// NOT of either is already the other.
func membership(field fieldPointer, count int, value func(int) any, negate bool) Cond {
	f, model, err := valueOf(field)
	if err != nil {
		return Cond{err: err}
	}

	column := model.ColumnOf(f)
	nullable := canBeNull(f)

	nodes := make([]qb.Expr, 0, count)

	var params []qb.Param

	null := false

	for i := range count {
		v := value(i)

		if isNull(v) {
			null = true

			continue
		}

		v = asDay(f, v)

		if f.Sensitive {
			v = qb.Secret{V: v}
		}

		if nullable || count == 1 {
			nodes = append(nodes, qb.Param{Value: v})

			continue
		}

		if len(params) == 0 {
			params = make([]qb.Param, min(32, count-i))
		}

		params[0].Value = v
		nodes = append(nodes, &params[0])
		params = params[1:]
	}

	c := Cond{node: inList(column, nodes, null, negate, nullable), refs: model.Self()}

	if nullable && !null && len(nodes) > 0 {
		c.opposite = func() qb.Cond { return inList(column, nodes, false, !negate, true) }
	}

	return c
}

// inList is In, or NotIn with negate, of values, with null for a value stored
// as NULL among them, on a column that nullable says can hold NULL.
func inList(column qb.Expr, values []qb.Expr, null, negate, nullable bool) qb.Cond {
	in := qb.In{Left: column, Values: values, Negate: negate}

	switch {
	case !null && negate && nullable && len(values) > 0:
		return orNull(in, column)
	case !null:
		return in
	case len(values) == 0:
		return qb.IsNull{Left: column, Negate: negate}
	case negate:
		return qb.And{Children: []qb.Cond{in, qb.IsNull{Left: column, Negate: true}}}
	}

	return orNull(in, column)
}

// isNull reports whether v is stored as NULL: a nil pointer, slice or map, the
// zero value of a netip address or prefix, or a value such as an invalid
// sql.Null[T] that converts to nil. A write stores the same ones as NULL.
func isNull(v any) bool {
	rv := reflect.ValueOf(v)
	stores := valuer.Through(rv)

	switch rv.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Pointer:
		if rv.IsNil() {
			return true
		}
	case reflect.Slice, reflect.Map:
		if !rv.IsNil() {
			break
		}

		// One with a conversion of its own says itself what nil is, but a slice
		// that isn't of bytes only if it has it without a pointer, as in
		// meta.Field.Bound.
		_, converts := v.(driver.Valuer)
		if stores == nil || rv.Kind() == reflect.Slice && !converts &&
			rv.Type().Elem().Kind() != reflect.Uint8 {
			return true
		}
	}

	if zeroNetip(v) {
		return true
	}

	if stores != nil {
		value, err := stores.Value()

		return err == nil && value == nil
	}

	return false
}

// zeroNetip reports whether v holds the zero netip.Addr or netip.Prefix, which is
// no address and is written as NULL.
func zeroNetip(v any) bool {
	switch v := v.(type) {
	case netip.Addr:
		return !v.IsValid()
	case *netip.Addr:
		return v != nil && !v.IsValid()
	case netip.Prefix:
		return !v.IsValid()
	case *netip.Prefix:
		return v != nil && !v.IsValid()
	case sql.Null[netip.Addr]:
		return v.Valid && !v.V.IsValid()
	case sql.Null[*netip.Addr]:
		return v.Valid && zeroNetip(v.V)
	case sql.Null[netip.Prefix]:
		return v.Valid && !v.V.IsValid()
	case sql.Null[*netip.Prefix]:
		return v.Valid && zeroNetip(v.V)
	}

	return false
}

// Eq matches rows where field equals v. A v stored as NULL, such as a nil
// pointer, matches NULL. A non-nil pointer compares the pointed-to value.
// Not(Eq(field, v)) is Ne(field, v).
func Eq[V comparable](field *V, v V) Cond {
	return equality(pointerTo(field), v, false)
}

// Ne matches rows where field does not equal v, as Go's != does: on a column
// that can hold NULL, a NULL matches a non-NULL v, as column <> v OR column IS
// NULL. A v stored as NULL matches the non-NULL values. Not(Ne(field, v)) is
// Eq(field, v).
func Ne[V comparable](field *V, v V) Cond {
	return equality(pointerTo(field), v, true)
}

// equality is Eq, or Ne with ne. On a column that can hold NULL, Ne matches NULL
// too, and each is the other's opposite under Not. A column that can't keeps its
// plain = or <>, which allocates no closure.
func equality(field fieldPointer, v any, ne bool) Cond {
	if isNull(v) {
		return nullCheck(field, ne)
	}

	f, model, err := valueOf(field)
	if err != nil {
		return Cond{err: err}
	}

	value := asDay(f, v)

	if f.Sensitive {
		value = qb.Secret{V: value}
	}

	column := model.ColumnOf(f)

	switch {
	case !canBeNull(f) && ne:
		return Cond{node: qb.CompareValue(column, qb.OpNe, value), refs: model.Self()}
	case !canBeNull(f):
		return Cond{node: qb.CompareValue(column, qb.OpEq, value), refs: model.Self()}
	}

	eq := qb.CompareValue(column, qb.OpEq, value)
	unequal := qb.Compare{Left: column, Op: qb.OpNe, Right: eq.Right}

	if ne {
		return Cond{
			node:     orNull(unequal, column),
			refs:     model.Self(),
			opposite: func() qb.Cond { return eq },
		}
	}

	return Cond{
		node:     eq,
		refs:     model.Self(),
		opposite: func() qb.Cond { return orNull(unequal, column) },
	}
}

// Gt matches rows where field is greater than v. The field can be of any type
// the database orders, such as a number, text, a time, a uuid, a decimal, or a
// pointer or sql.Null of one: the database, not Go, decides the order. As in
// SQL, a NULL column, or a v stored as NULL, matches nothing. Gte, Lt, Lte and
// Between are the same.
func Gt[V any](field *V, v V) Cond { return compare(pointerTo(field), qb.OpGt, v) }

// Gte matches rows where field is greater than or equal to v.
func Gte[V any](field *V, v V) Cond { return compare(pointerTo(field), qb.OpGte, v) }

// Lt matches rows where field is less than v.
func Lt[V any](field *V, v V) Cond { return compare(pointerTo(field), qb.OpLt, v) }

// Lte matches rows where field is less than or equal to v.
func Lte[V any](field *V, v V) Cond { return compare(pointerTo(field), qb.OpLte, v) }

// In matches rows where field equals one of values, as Eq would. With no
// values, it matches nothing. A nil value matches NULL, as with Eq.
// Not(In(field, values...)) is NotIn(field, values...).
func In[V comparable](field *V, values ...V) Cond {
	value := func(i int) any { return values[i] }

	return membership(pointerTo(field), len(values), value, false)
}

// NotIn matches rows where field equals none of values, as Ne would. With no
// values, it matches everything, including NULL. A nil value leaves NULL out,
// as with Ne, and otherwise a NULL column matches, as with Ne.
func NotIn[V comparable](field *V, values ...V) Cond {
	value := func(i int) any { return values[i] }

	return membership(pointerTo(field), len(values), value, true)
}

// Between matches rows where field is within low and high, inclusive.
func Between[V any](field *V, low, high V) Cond { return between(pointerTo(field), low, high) }

func between(field fieldPointer, low, high any) Cond {
	f, model, err := valueOf(field)
	if err == nil {
		err = unordered(f, model)
	}

	if err != nil {
		return Cond{err: err}
	}

	return onField(f, model, func(c qb.Expr) qb.Cond {
		return qb.Between{
			Left: c,
			Low:  qb.Param{Value: asDay(f, low)},
			High: qb.Param{Value: asDay(f, high)},
		}
	})
}

// Like matches rows where field matches a SQL LIKE pattern, in which % matches
// any text and _ matches one character. The field is a text column of any Go
// type, such as a string, a *string or an sql.Null[string], and a NULL one
// matches nothing.
func Like[V any, P ~string](
	field *V,
	pattern P,
) Cond {
	return compare(pointerTo(field), qb.OpLike, string(pattern))
}

// ILike is Like ignoring case.
func ILike[V any, P ~string](
	field *V,
	pattern P,
) Cond {
	return compare(pointerTo(field), qb.OpILike, string(pattern))
}

// likeEscape is the escape character of Contains, StartsWith and EndsWith. It
// is written as an ESCAPE clause on every database, since the default differs:
// a backslash on PostgreSQL and MySQL, none on SQLite and SQL Server. A
// backslash is avoided for the same reason.
const likeEscape = '!'

// likeSpecial are the characters a LIKE pattern gives a meaning: the
// wildcards, SQL Server's character classes, and the escape itself.
const likeSpecial = "%_[!"

// literalLike returns text as a LIKE pattern that matches only text itself.
func literalLike(text string) string {
	if !strings.ContainsAny(text, likeSpecial) {
		return text
	}

	var b strings.Builder

	b.Grow(len(text) + 4)

	for _, r := range text {
		if strings.ContainsRune(likeSpecial, r) {
			b.WriteRune(likeEscape)
		}

		b.WriteRune(r)
	}

	return b.String()
}

// literal is a LIKE or ILIKE of a pattern built around text, which matches as
// written.
func literal(field fieldPointer, op qb.Op, prefix, text, suffix string) Cond {
	c := compare(field, op, prefix+literalLike(text)+suffix)
	if compared, ok := c.node.(*qb.Compare); ok {
		compared.Escape = likeEscape // the node was made here, so no one else holds it
	}

	return c
}

// Contains matches rows where field contains text as written: a %, _ or any
// other character in text matches only itself, so text can come straight from
// a search box. Like(field, "%"+text+"%") would read those as wildcards. The
// field is a text column of any Go type, and a NULL one matches nothing.
// Whether case matters is up to the column's collation, as with Like.
func Contains[V any, S ~string](field *V, text S) Cond {
	return literal(pointerTo(field), qb.OpLike, "%", string(text), "%")
}

// StartsWith matches rows where field starts with text, as written. See
// Contains.
func StartsWith[V any, S ~string](field *V, text S) Cond {
	return literal(pointerTo(field), qb.OpLike, "", string(text), "%")
}

// EndsWith matches rows where field ends with text, as written. See Contains.
func EndsWith[V any, S ~string](field *V, text S) Cond {
	return literal(pointerTo(field), qb.OpLike, "%", string(text), "")
}

// IContains is Contains ignoring case, as ILike is Like.
func IContains[V any, S ~string](field *V, text S) Cond {
	return literal(pointerTo(field), qb.OpILike, "%", string(text), "%")
}

// IStartsWith is StartsWith ignoring case.
func IStartsWith[V any, S ~string](field *V, text S) Cond {
	return literal(pointerTo(field), qb.OpILike, "", string(text), "%")
}

// IEndsWith is EndsWith ignoring case.
func IEndsWith[V any, S ~string](field *V, text S) Cond {
	return literal(pointerTo(field), qb.OpILike, "%", string(text), "")
}

// AnyOf matches rows where at least one of fields equals v.
func AnyOf[V comparable](v V, fields ...*V) Cond { return Or(eachField(v, fields)...) }

// AllOf matches rows where every one of fields equals v.
func AllOf[V comparable](v V, fields ...*V) Cond { return And(eachField(v, fields)...) }

// NoneOf matches rows where none of fields equals v.
func NoneOf[V comparable](v V, fields ...*V) Cond { return Not(Or(eachField(v, fields)...)) }

func eachField[V comparable](v V, fields []*V) []Cond {
	conds := make([]Cond, len(fields))

	for i, f := range fields {
		conds[i] = Eq(f, v)
	}

	return conds
}

// Past matches rows where a time column is before the current time.
// SQLite uses the host clock when the query is rendered.
// The field maps to a SQL date or time, such as a time.Time, a *time.Time, an
// sql.Null[time.Time] or ant.DeletedAt, and a NULL one matches nothing, here
// and in Future and Today.
// For UnixTime or UnixMilli columns, use Lt with a cutoff of the field's type.
func Past[V any](field *V) Cond {
	column, zoneless := dateColumn(pointerTo(field), "Past", "ant.Lt")

	return column.compareExpr(qb.OpLt, expression{node: qb.Now{WithoutZone: zoneless}})
}

// Future matches rows where a time column is after the current time.
// SQLite uses the host clock when the query is rendered.
// For UnixTime or UnixMilli columns, use Gt with a cutoff of the field's type.
func Future[V any](field *V) Cond {
	column, zoneless := dateColumn(pointerTo(field), "Future", "ant.Gt")

	return column.compareExpr(qb.OpGt, expression{node: qb.Now{WithoutZone: zoneless}})
}

// Today matches rows where a time column falls on the current date: in UTC on
// MySQL and MariaDB and for a PostgreSQL column declared timestamp, which keeps no
// zone, and in the session's time zone for any other on PostgreSQL.
// A column without a zone must hold UTC, as the times ant writes do. A
// time the server makes, such as DEFAULT CURRENT_TIMESTAMP, is UTC only when the
// session's time zone is, which the loc of MySQL's driver does not set.
// It returns ErrUnsupported on SQLite and SQL Server, and for UnixTime or
// UnixMilli columns on any database.
func Today[V any](field *V) Cond {
	column, zoneless := dateColumn(pointerTo(field), "Today", "ant.Gte and ant.Lt")
	c := SQLCond(
		"CAST(? AS date) = ?",
		column,
		expression{node: qb.CurrentDate{WithoutZone: zoneless}},
	)
	c.node = needing(c.node, dialect.DateCast)

	return c
}

// dateColumn returns the column of field for one of the predicates on the current
// time, and whether it is declared a timestamp without a zone.
func dateColumn(field fieldPointer, helper, comparison string) (expression, bool) {
	column := columnExpr(field)
	if column.err == nil && unixColumnType(field.valueType()) {
		column.err = fmt.Errorf(
			"%w: %s requires a date or time column, not %s; use %s with a cutoff of the field's type",
			ErrUnsupported,
			helper,
			field.valueType(),
			comparison,
		)
	}

	f, _, err := fieldOf(field)

	return column, err == nil && f.WithoutZone()
}

func unixColumnType(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null[") {
		return unixColumnType(t.Field(0).Type)
	}

	return t == reflect.TypeFor[UnixTime]() || t == reflect.TypeFor[UnixMilli]()
}

// SQLCond returns a condition from raw SQL. Each ? takes the next argument, and
// a different number of arguments than marks is an error. With no arguments, a
// ? is written as it is. An argument that is an Expr renders inline, and any
// other is a bound value. Never build the text from untrusted values.
func SQLCond(text string, args ...any) Cond {
	e := rawExpr(text, args)
	if e.err != nil {
		return Cond{err: e.err}
	}

	return Cond{node: e.node.(qb.Fragment), refs: e.refs}
}

// FailedCond returns a condition that reports err at the terminal call, for use
// by condition helpers that can fail.
func FailedCond(err error) Cond { return Cond{err: err} }

// IsNull matches rows where field is NULL.
func IsNull[V any](field *V) Cond { return nullCheck(pointerTo(field), false) }

// IsNotNull matches rows where field is not NULL.
func IsNotNull[V any](field *V) Cond { return nullCheck(pointerTo(field), true) }

// EqCol matches rows where two columns are equal. Both fields have the same Go type.
// EqColNullable compares a pointer field with one that is not, and Nullable and
// NullablePtr give any expression the type of a column that can be NULL.
func EqCol[V comparable](a, b *V) Cond {
	left, leftModel, err := valueOf(pointerTo(a))
	if err != nil {
		return Cond{err: err}
	}

	right, rightModel, err := valueOf(pointerTo(b))
	if err != nil {
		return Cond{err: err}
	}

	return Cond{
		node: qb.Compare{
			Left:  leftModel.ColumnOf(left),
			Op:    qb.OpEq,
			Right: rightModel.ColumnOf(right),
		},
		refs: []*meta.Model{leftModel, rightModel},
	}
}

// EqColNullable matches rows where a column that can be NULL equals one that can't, such
// as an optional foreign key and the key it refers to. NULL equals nothing.
func EqColNullable[V comparable](nullable **V, required *V) Cond {
	return columnExpr(pointerTo(nullable)).compareExpr(qb.OpEq, columnExpr(pointerTo(required)))
}

// And matches rows where every condition matches. With no conditions, it
// matches everything.
func And(conds ...Cond) Cond {
	nodes, c := merge(conds)
	c.node = qb.And{Children: nodes}
	c.opposite = deMorgan(conds, false)

	return c
}

// Or matches rows where any condition matches. With no conditions, it matches
// nothing.
func Or(conds ...Cond) Cond {
	nodes, c := merge(conds)
	c.node = qb.Or{Children: nodes}
	c.opposite = deMorgan(conds, true)

	return c
}

// deMorgan is the opposite of And, or of Or with or, over conds, when one of
// them has an opposite: Not(And(a, b)) is Or(Not(a), Not(b)), so each keeps its
// own. It is nil when none has one, and Not writes NOT.
func deMorgan(conds []Cond, or bool) func() qb.Cond {
	for _, c := range conds {
		if c.opposite == nil {
			continue
		}

		conds = append([]Cond(nil), conds...)

		return func() qb.Cond {
			children := make([]qb.Cond, len(conds))

			for i, c := range conds {
				children[i] = c.negation()
			}

			if or {
				return qb.And{Children: children}
			}

			return qb.Or{Children: children}
		}
	}

	return nil
}

// Not matches rows where c does not match. Not of Eq, Ne, In or NotIn, and of
// And and Or over them, is the opposite helper, so on a column that can hold
// NULL, Not(Eq(field, v)) matches NULL, as Ne(field, v) does. Not of any other
// condition is SQL's NOT, under which a comparison with NULL matches nothing
// either way: Not(Gt(field, v)) leaves out a NULL field, as Gt does.
func Not(c Cond) Cond {
	out := Cond{
		node:  c.negation(),
		refs:  c.refs,
		err:   c.err,
		depth: c.depth,
	}

	if c.opposite != nil {
		node := c.node
		out.opposite = func() qb.Cond { return node }
	}

	return out
}

// InTuples matches rows whose columns, taken together, equal one of the tuples:
//
//	ant.InTuples([]ant.FieldRef{ant.F(&Orders.Region), ant.F(&Orders.Number)},
//		[]any{"eu", 1}, []any{"us", 7})
//
// As with In, an empty list matches nothing.
func InTuples(fields []FieldRef, tuples ...[]any) Cond {
	if len(fields) == 0 {
		return Cond{err: ErrNoColumns}
	}

	out := Cond{}
	left := qb.Row{}

	for _, ref := range fields {
		if err := ref.fault(); err != nil {
			return Cond{err: err}
		}

		out.refs = append(out.refs, ref.model)
		left.Values = append(left.Values, ref.model.Col(ref.field))
	}

	values := make([]qb.Expr, len(tuples))

	for i, tuple := range tuples {
		if len(tuple) != len(fields) {
			return Cond{
				err: fmt.Errorf(
					"ant: tuple %d has %d values for %d columns",
					i,
					len(tuple),
					len(fields),
				),
			}
		}

		row := qb.Row{Values: make([]qb.Expr, len(tuple))}

		for j, v := range tuple {
			row.Values[j] = fieldParam(fields[j].field, v)
		}

		values[i] = row
	}

	out.node = qb.In{Left: left, Values: values}

	return out
}

func merge(conds []Cond) ([]qb.Cond, Cond) {
	var out Cond

	nodes := make([]qb.Cond, 0, len(conds))

	for _, c := range conds {
		nodes = append(nodes, c.node)
		out.refs = append(out.refs, c.refs...)
		out.err = errors.Join(out.err, c.err)
		out.depth = max(out.depth, c.depth)
	}

	return nodes, out
}

// Has matches rows with at least one related row in a one-to-many relation
// that meets conds.
func Has[R any](rel *[]R, conds ...Cond) Cond { return related(pointerTo(rel), conds, false) }

// HasNone matches rows with no related row that meets conds.
func HasNone[R any](rel *[]R, conds ...Cond) Cond { return related(pointerTo(rel), conds, true) }

// HasOne matches rows with a related row in a many-to-one or one-to-one
// relation that meets conds. With Latest or Oldest that is the row it picks, not
// any of the rows it picks from. See Has.
func HasOne[R any](rel **R, conds ...Cond) Cond { return related(pointerTo(rel), conds, false) }

func related(rel fieldPointer, conds []Cond, negate bool) Cond {
	sub, err := rowsOf(rel, conds, func(string) qb.Expr { return qb.Fragment{SQL: "1"} })
	if err != nil {
		return Cond{err: err}
	}

	return Cond{
		node: qb.Exists{
			Select:   sub.stmt,
			Deferred: sub.deferred,
			Negate:   negate,
			Relation: true,
		},
		refs:  sub.refs,
		depth: sub.depth,
	}
}

// relationRows is a subquery for the rows related to the outer row: stmt, or
// deferred if a model it reads is not configured yet.
type relationRows struct {
	stmt     *qb.Select
	deferred *qb.Deferred
	refs     []*meta.Model // the outer models it refers to
	depth    int
}

// rowsOf returns the subquery for the rows of rel that meet conds, which
// selects value of them.
func rowsOf(
	rel fieldPointer,
	conds []Cond,
	value func(alias string) qb.Expr,
) (relationRows, error) {
	r, err := relation(rel)
	if err != nil {
		return relationRows{}, err
	}

	var on Cond

	if len(conds) > 0 {
		on = And(conds...)
	}

	target := meta.OfType(r.Target)
	out := relationRows{refs: []*meta.Model{r.Owner}, depth: on.depth + 1}

	for _, ref := range on.refs {
		if ref != target {
			out.refs = append(out.refs, ref)
		}
	}

	if r.Owner.Configured() && target.Configured() {
		out.stmt, err = relatedSelect(r, on, out.depth, value)

		return out, err
	}

	if on.err != nil {
		return relationRows{}, on.err
	}

	out.deferred = &qb.Deferred{
		Build: sync.OnceValues(func() (*qb.Select, error) {
			return relatedSelect(r, on, out.depth, value)
		}),
	}

	return out, nil
}

// relatedAlias names the inner table of a relation subquery, which is needed
// when a relation refers to its own table.
const relatedAlias = "ant_related"

// relatedSelect returns SELECT value for the rows related to the outer row that
// meet on, if it has a condition.
func relatedSelect(
	r *meta.Relation,
	on Cond,
	depth int,
	value func(alias string) qb.Expr,
) (*qb.Select, error) {
	link, err := linkFor(r)
	if err != nil {
		return nil, err
	}

	if on.err != nil {
		return nil, on.err
	}

	alias := relatedAlias

	if depth > 1 {
		alias = fmt.Sprintf("%s_%d", relatedAlias, depth-1)
	}

	if strings.EqualFold(alias, r.Owner.Table.Name) {
		alias += "_inner"
	}

	inner := link.Target.Col(link.Foreign)
	inner.Alias = alias

	stmt := &qb.Select{
		Columns: []qb.Selected{{Value: value(alias)}},
		From:    qb.Source{Table: link.Target.Table, Alias: alias},
		Where:   []qb.Cond{qb.Compare{Left: inner, Op: qb.OpEq, Right: r.Owner.Col(link.Local)}},
	}

	if p := r.Pivot; p != nil {
		pivot := "ant_related_pivot"
		if strings.EqualFold(pivot, r.Owner.Table.Name) {
			pivot += "_inner"
		}

		match := qb.Compare{
			Left:  qb.Column{Alias: pivot, Name: p.Foreign},
			Op:    qb.OpEq,
			Right: inner,
		}

		stmt.Joins = []qb.Join{
			{
				Source: relatedPivotSource(p, pivot),
				On:     []qb.Cond{match},
			},
		}

		stmt.Where = []qb.Cond{
			qb.Compare{
				Left:  qb.Column{Alias: pivot, Name: p.Local},
				Op:    qb.OpEq,
				Right: r.Owner.Col(link.Local),
			},
		}
	}

	stmt.Where = append(
		stmt.Where,
		modelFilters(source{model: link.Target, alias: alias}, nil)...)

	related := source{model: link.Target, alias: alias}
	stmt.Where = append(stmt.Where, joinedScope(r, related, true)...)

	// The conditions are on the row a pick chooses. With none, any row will do.
	if r.Pick != nil && on.node != nil {
		if err := pickable(r, link); err != nil {
			return nil, err
		}

		row := pickedRow{
			relation: r,
			link:     link,
			owner:    r.Owner.Col(link.Local),
			alias:    alias + "_pick",
		}

		key := link.Target.Key()
		stmt.Where = append(stmt.Where, row.is(related.col(key), key, everyFilter))
	}

	if on.node != nil {
		stmt.Where = append(stmt.Where, qb.Aliased(on.node, link.Target.Table, alias))
	}

	return stmt, nil
}
