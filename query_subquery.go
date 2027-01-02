package ant

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"unsafe"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
	"github.com/skudra-go/ant/schema"
)

// Sub is a query for one column of type V, for use in a condition or as a value.
type Sub[V any] struct{ core subquery }

// subquery is a Sub without its type.
type subquery struct {
	// stmt is the subquery, or deferred builds it.
	stmt     *qb.Select
	deferred *qb.Deferred
	refs     []*meta.Model
	err      error
}

// SubOf makes q a subquery selecting field. A subquery can refer to models of
// the outer query in its conditions.
func SubOf[V any](q Selectable, field *V) Sub[V] {
	return Sub[V]{subqueryOf(q, columnExpr(pointerTo(field)))}
}

// SubExpr makes q a subquery selecting an expression.
func SubExpr[V any](q Selectable, value Expr[V]) Sub[V] { return Sub[V]{subqueryOf(q, value.core)} }

func subqueryOf(q Selectable, value expression) subquery {
	b := q.base().cloned()

	if value.err != nil {
		return subquery{err: value.err}
	}

	if b.err != nil {
		return subquery{err: b.err}
	}

	b.refs = append(b.refs, value.refs...)

	out := subquery{refs: b.outerRefs()}
	out.stmt, out.deferred = b.subselect(value.node)

	return out
}

// Expr uses the subquery as a single value. It must return at most one row.
func (s Sub[V]) Expr() Expr[V] {
	return Expr[V]{expression{
		node: qb.Subquery{Select: s.core.stmt, Deferred: s.core.deferred},
		refs: s.core.refs,
		err:  s.core.err,
	}}
}

func inSub(field fieldPointer, sub subquery, negate bool) Cond {
	if sub.err != nil {
		return Cond{err: sub.err}
	}

	c := on(field, func(col qb.Expr) qb.Cond {
		return qb.In{
			Left:     col,
			Sub:      sub.stmt,
			Deferred: sub.deferred,
			Negate:   negate,
		}
	})
	c.refs = append(c.refs, sub.refs...)

	return c
}

// InSub matches rows where field is one of the subquery's values.
func InSub[V any](field *V, sub Sub[V]) Cond { return inSub(pointerTo(field), sub.core, false) }

// NotInSub matches rows where field is none of the subquery's values. As in SQL,
// a NULL among the values means nothing matches.
func NotInSub[V any](field *V, sub Sub[V]) Cond { return inSub(pointerTo(field), sub.core, true) }

func exists(q Selectable, negate bool) Cond {
	b := q.base().cloned()
	if b.err != nil {
		return Cond{err: b.err}
	}

	stmt, deferred := b.subselect(qb.Fragment{SQL: "1"})

	return Cond{
		node: qb.Exists{Select: stmt, Deferred: deferred, Negate: negate},
		refs: b.outerRefs(),
	}
}

// Exists matches rows for which q returns anything. Conditions in q can refer to
// the outer query's models.
func Exists(q Selectable) Cond { return exists(q, false) }

// NotExists matches rows for which q returns nothing.
func NotExists(q Selectable) Cond { return exists(q, true) }

// Grouped is a query with GROUP BY. Read it with Project.
type Grouped struct {
	builder
}

func (g *Grouped) base() *builder { return &g.builder }

func (g *Grouped) next() *Grouped { return &Grouped{builder: g.builder.cloned()} }

func groupedBy(b builder, e exprNode) *Grouped {
	g := &Grouped{builder: b.cloned()}

	return g.add(e)
}

func (g *Grouped) add(e exprNode) *Grouped {
	n := g.next()

	by := e.untyped()
	if by.err != nil {
		n.fail(by.err)

		return n
	}

	n.refs = append(n.refs, by.refs...)
	n.group = append(n.group, by.node)

	return n
}

// GroupBy groups rows by a column. Add more with Then, and read the results with
// Project:
//
//	ant.Project[Stat](db.Posts.GroupBy(&Posts.UserID),
//		ant.Into(&Stats.UserID, &Posts.UserID),
//		ant.IntoExpr(&Stats.Posts, ant.Count()))
func (q *Query[T]) GroupBy[V any](field *V) *Grouped {
	return groupedBy(q.core.builder, columnExpr(pointerTo(field)))
}

// GroupByExpr groups rows by an expression.
func (q *Query[T]) GroupByExpr[V any](e Expr[V]) *Grouped { return groupedBy(q.core.builder, e) }

// Then groups by another column as well.
func Then[V any](g *Grouped, field *V) *Grouped { return g.add(columnExpr(pointerTo(field))) }

// Having keeps groups that meet conds, which can use aggregates such as
// ant.Count().Gt(1).
func (g *Grouped) Having(conds ...Cond) *Grouped {
	n := g.next()

	for _, c := range conds {
		if c.err != nil {
			n.fail(c.err)

			continue
		}

		n.refs = append(n.refs, c.refs...)
		n.having = append(n.having, c.node)
	}

	return n
}

// Order orders the groups by terms from Asc and Desc.
func (g *Grouped) Order(terms ...Sort) *Grouped {
	n := g.next()
	n.order = nil
	n.addOrder(terms)

	return n
}

// Limit caps the number of groups returned.
func (g *Grouped) Limit(limit int) *Grouped {
	n := g.next()
	n.limit = n.paging("Limit", limit)

	return n
}

// Offset skips the first groups.
func (g *Grouped) Offset(offset int) *Grouped {
	n := g.next()
	n.offset = n.paging("Offset", offset)

	return n
}

// FromRaw returns a query over raw SQL, which conditions, ordering, and paging
// then build on. The SQL must return T's columns. Results are not tracked.
func FromRaw[T any](h Handle, text string, args ...any) *Query[T] {
	var s *state

	if h != nil {
		s = h.context().state
	}

	q := newQuery[T](s)

	e := rawExpr(text, args)
	if e.err != nil {
		q.core.fail(e.err)

		return q
	}

	fragment, ok := e.node.(qb.Fragment)
	if !ok {
		q.core.fail(fmt.Errorf("ant: FromRaw needs a SQL fragment"))

		return q
	}

	q.core.from = &qb.Source{Raw: &fragment, Alias: q.core.model().Table.Name}

	return q
}

// FromFunc reads from a table-valued function, written with ? for its arguments,
// as in generate_series(?, ?). Name its result columns if they differ from T's:
// unnest(?) AS "users"(name).
func FromFunc[T any](h Handle, call string, args ...any) *Query[T] {
	return FromRaw[T](h, "SELECT * FROM "+call, args...)
}

// Values reads rows held in memory as if they were a table, for joining against a
// list or using it in a subquery. It works on every dialect: PostgreSQL casts
// each value to its column's type, and the others write the rows as they are,
// but for a decimal, which they would compare as text: it is cast to a type that
// holds every row's, and a ValidationError says when the database has none.
// Results are not tracked.
//
//	wanted := ant.Values(db, Wanted{ID: 1, Limit: 5}, Wanted{ID: 2, Limit: 9})
//	ant.JoinSub(db.Users.Query(), wanted, ant.EqCol(&Users.ID, &Wanteds.ID))
func Values[T any](h Handle, rows ...T) *Query[T] {
	var s *state

	if h != nil {
		s = h.context().state
	}

	q := newQuery[T](s)

	if s == nil {
		q.core.fail(ErrNotOpen)

		return q
	}

	if len(rows) == 0 {
		q.core.fail(ErrNoRows)

		return q
	}
	// Casts tell PostgreSQL what a bound value is. A dialect with no column
	// types, or one that says it needs no casts, takes that from the values,
	// which tells it wrong only for a decimal.
	d, err := migrationsOf(s.dialect, s.settings)
	if err == nil && d.Types == nil {
		err = schema.ErrUnsupported
	}

	untyped := dialect.SyntaxOf(s.dialect).UntypedValues

	if err != nil && !errors.Is(err, schema.ErrUnsupported) {
		q.core.fail(err)

		return q
	}

	model := q.core.model()
	fields := model.Stored()
	types := make([]string, len(fields))
	// enums marks the casts to an enum's own type, which the renderer quotes,
	// or leaves off where the database holds an enum in a plain column.
	enums := make([]bool, len(fields))
	values := &qb.Values{}

	for i, f := range fields {
		values.Columns = append(values.Columns, f.Column)

		switch {
		case err != nil:
		case untyped:
			held := func(yield func(any) bool) {
				for r := range rows {
					if !yield(f.Value(unsafe.Pointer(&rows[r])).Interface()) {
						return
					}
				}
			}

			cast, unfit := decimalCast(s.dialect, d, f, held)
			if unfit != nil {
				q.base().fail(&ValidationError{Model: model.Type.Name(), Field: f.JSON, Err: unfit})

				return q
			}

			types[i] = cast
		default:
			valueType, _ := columnValue(f.Type)
			types[i] = columnTypeFor(d, valueType, f.Storage)

			if e := f.Storage.Enum; e != nil && types[i] == e.Name {
				held := enumType(d, valueType, f)

				if strings.HasSuffix(held, "[]") {
					types[i] = held
				} else {
					enums[i] = true
				}
			}
		}
	}

	for r := range rows {
		row := make([]qb.Expr, len(fields))

		for i, f := range fields {
			var cell qb.Expr = fieldParam(f, f.Value(unsafe.Pointer(&rows[r])).Interface())

			if types[i] != "" {
				cell = qb.Cast{Value: cell, Type: types[i], Enum: enums[i]}
			}

			row[i] = cell
		}

		values.Rows = append(values.Rows, row)
	}

	q.core.from = &qb.Source{Values: values, Alias: model.Table.Name}
	q.core.fromKey = slices.Contains(fields, model.Key())

	return q
}

// decimalCast returns the type to cast the decimals of f to, which values gives,
// where a bound value needs no cast otherwise, or "" to leave them as they are.
// The driver binds a decimal as text, and a derived table has no column whose
// type would convert it, so "9" would be more than "10".
//
// A column declared as text, such as TEXT on SQLite, holds the text and orders
// by it. Any other declared type is a number's. The cast is not to that type,
// which can round a value or cut it to fit.
func decimalCast(
	to dialect.Dialect,
	d *schema.Dialect,
	f *meta.Field,
	values iter.Seq[any],
) (string, error) {
	valueType, _ := columnValue(f.Type)
	if !valuer.IsDecimal(valueType) || holdsText(columnTypeFor(d, valueType, f.Storage)) {
		return "", nil
	}

	exact := dialect.SyntaxOf(to).DecimalDigits
	whole, fraction := 0, 0

	for v := range values {
		bound, err := driver.DefaultParameterConverter.ConvertValue(dialect.Arg(to, f.Bound(v)))
		if err != nil || bound == nil {
			continue // binding reports the error, and a NULL has no digits
		}

		text, ok := bound.(string)
		if !ok {
			return "", nil // a type with a Value of its own, such as cents
		}

		before, after, ok := valuer.DecimalDigits(text)
		if !ok {
			return "", nil
		}

		if n := valuer.SignificantDigits(text); exact > 0 && n > exact {
			return "", fmt.Errorf(
				"a decimal with %d significant digits is more than %s keeps exactly (%d)",
				n,
				to.Name(),
				exact,
			)
		}

		whole, fraction = max(whole, before), max(fraction, after)
	}

	return valuer.DecimalType(to.Name(), whole, fraction)
}

// holdsText reports whether a column of the declared type keeps a decimal's text
// as it is, in characters or bytes.
func holdsText(columnType string) bool {
	columnType = strings.ToLower(columnType)

	return slices.ContainsFunc(
		[]string{"char", "text", "clob", "blob", "binary"},
		func(name string) bool { return strings.Contains(columnType, name) },
	)
}
