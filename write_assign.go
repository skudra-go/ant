package ant

import (
	"math"
	"reflect"
	"regexp"
	"slices"
	"unsafe"

	"fmt"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

// Assignment sets a column in a bulk update.
type Assignment struct {
	node  qb.Assignment
	model *meta.Model
	refs  []*meta.Model
	err   error
}

// Set assigns v to field. Zero values are written like any other value.
func Set[V any](field *V, v V) Assignment { return setValue(pointerTo(field), v) }

func setValue(field fieldPointer, v any) Assignment {
	f, model, err := fieldOf(field)
	if err != nil {
		return Assignment{err: err}
	}

	// A bulk Update has no entity to run model rules on, so check the value
	// against the declared integer width here as well (#473).
	if verr := integerRangeError(model, f, reflect.ValueOf(v)); verr != nil {
		return Assignment{err: verr}
	}

	return Assignment{node: qb.Assignment{Column: f.Column, Value: fieldParam(f, v)}, model: model}
}

// fieldParam binds a value of a column, hidden from logs if it is sensitive.
func fieldParam(f *meta.Field, v any) qb.Param {
	v = asDay(f, f.Bound(v))

	if f.Sensitive {
		return qb.Param{Value: qb.Secret{V: v}}
	}

	return qb.Param{Value: v}
}

// asDay marks v as a day if f, whose value it is, is declared a date, so that
// binding keeps the day it shows and not the one it is in UTC.
func asDay(f *meta.Field, v any) any {
	if !f.IsDate() {
		return v
	}

	return markDay(v)
}

// markDay is asDay for a value of a date column.
func markDay(v any) any {
	if v == nil {
		return v
	}

	if _, marked := v.(valuer.Day); marked {
		return v
	}

	return valuer.Day{V: v}
}

// given returns the value the application gave, from one that was made to be
// bound: without the marks of a secret and of a day.
func given(v any) any {
	if secret, ok := v.(qb.Secret); ok {
		v = secret.V
	}

	if day, ok := v.(valuer.Day); ok {
		v = day.V
	}

	return v
}

// rowBlock makes the VALUES rows of one INSERT from two blocks, one of cells and
// one of the values bound in them, in place of a slice per row and an
// allocation per value. A cell holds a pointer to its qb.Param, which, unlike
// the qb.Param itself, goes into a qb.Expr with no allocation.
type rowBlock struct {
	cells  []qb.Expr
	params []qb.Param
	width  int
}

func newRowBlock(rows, width int) *rowBlock {
	return &rowBlock{
		cells:  make([]qb.Expr, rows*width),
		params: make([]qb.Param, rows*width),
		width:  width,
	}
}

// row fills in and returns row i: the entity's value of each column, or DEFAULT
// for a zero value of a column that has a default.
func (b *rowBlock) row(i int, columns []*meta.Field, entity unsafe.Pointer) []qb.Expr {
	start := i * b.width
	row := b.cells[start : start+b.width : start+b.width]

	for j, f := range columns {
		value := f.Value(entity)
		if f.Default && value.IsZero() {
			row[j] = qb.Default{}

			continue
		}

		p := &b.params[start+j]
		*p = fieldParam(f, value.Interface())
		row[j] = p
	}

	return row
}

// put sets column j of row i to v, a value of f.
func (b *rowBlock) put(i, j int, f *meta.Field, v any) {
	p := &b.params[i*b.width+j]
	*p = fieldParam(f, v)
	b.cells[i*b.width+j] = p
}

// cellsOf returns row i.
func (b *rowBlock) cellsOf(i int) []qb.Expr {
	return b.cells[i*b.width : (i+1)*b.width : (i+1)*b.width]
}

// SetExpr assigns an expression to field, such as another column.
func SetExpr[V any](field *V, value Expr[V]) Assignment {
	return setExpr(pointerTo(field), value.core)
}

func setExpr(field fieldPointer, value expression) Assignment {
	f, model, err := fieldOf(field)

	switch {
	case err != nil:
		return Assignment{err: err}
	case value.err != nil:
		return Assignment{err: value.err}
	}

	return Assignment{
		node: qb.Assignment{
			Column: f.Column,
			Value:  caseInto(f, value.node),
			Whole:  isInteger(heldType(field.valueType())) && fractional(value.node),
		},
		model: model,
		refs:  value.refs,
	}
}

// fractional reports whether node, an expression of an integer type, can have a
// fraction: whether it computes with a number of another type, as an integer
// column divided by a decimal one does.
func fractional(node qb.Expr) bool {
	switch n := node.(type) {
	case qb.Binary:
		return !n.Integer || fractional(n.Left) || fractional(n.Right)
	case qb.Func:
		return slices.ContainsFunc(n.Args, fractional)
	case qb.Case:
		return fractional(n.Else) ||
			slices.ContainsFunc(n.Whens, func(w qb.When) bool { return fractional(w.Then) })
	case qb.Subquery:
		return n.Select != nil &&
			slices.ContainsFunc(n.Select.Columns, func(c qb.Selected) bool {
				return fractional(c.Value)
			})
	}

	return false
}

// caseInto returns node as it is written to f, with the bound values of a CASE
// marked and cast as the type of f needs. A cast to the type of the value would
// convert it once more on the way in: a timestamptz goes into a timestamp or a
// date by the session's time zone, so the row got another time (#768).
func caseInto(f *meta.Field, node qb.Expr) qb.Expr {
	return castCase(daysInCase(node, f), f.Storage.Enum, plainType(f.Storage.Type))
}

// precision is the length or precision of a type, as in numeric(10,2).
var precision = regexp.MustCompile(`\s*\([^)]*\)`)

// caseBeside is caseInto for a CASE that is compared with f. The cast leaves the
// precision of the type out, as PostgreSQL does for a lone value beside a column:
// a value rounded to it could match a row it does not equal.
func caseBeside(f *meta.Field, node qb.Expr) qb.Expr {
	if _, ok := node.(qb.Case); !ok {
		return node
	}

	return castCase(
		daysInCase(node, f),
		f.Storage.Enum,
		precision.ReplaceAllString(plainType(f.Storage.Type), ""),
	)
}

// castCase casts the bound values of a CASE to an enum, or else to typ, unless
// that is empty.
func castCase(node qb.Expr, enum *meta.Enum, typ string) qb.Expr {
	if enum != nil {
		return castCaseIntoEnum(node, enum)
	}

	c, ok := node.(qb.Case)
	if !ok || typ == "" {
		return node
	}

	untyped := valuer.OnlyParams(c)

	cast := func(e qb.Expr) qb.Expr {
		if _, isParam := qb.ParamOf(e); isParam && untyped {
			return qb.Cast{Value: e, Type: typ, Untyped: true}
		}

		return castCase(e, nil, typ)
	}

	out := qb.Case{Whens: make([]qb.When, len(c.Whens)), Else: cast(c.Else)}

	for i, w := range c.Whens {
		out.Whens[i] = qb.When{If: w.If, Then: cast(w.Then)}
	}

	return out
}

// castCaseIntoEnum casts the parameters of a CASE to the enum type the column
// declares. PostgreSQL resolves an unknown parameter inside a CASE to text, and
// text does not assign to an enum column, so the caller would otherwise have to
// write the cast on every value. A database with no enum types renders none.
func castCaseIntoEnum(node qb.Expr, enum *meta.Enum) qb.Expr {
	if enum == nil || enum.Name == "" {
		return node
	}

	c, ok := node.(qb.Case)
	if !ok {
		return node
	}

	cast := func(e qb.Expr) qb.Expr {
		if _, isParam := e.(qb.Param); !isParam {
			return e
		}

		return qb.Cast{Value: e, Type: enum.Name, Enum: true}
	}

	out := qb.Case{Else: cast(c.Else)}

	if len(c.Whens) > 0 {
		out.Whens = make([]qb.When, len(c.Whens))

		for i, w := range c.Whens {
			out.Whens[i] = qb.When{If: w.If, Then: cast(w.Then)}
		}
	}

	return out
}

// daysInCase marks the values of a CASE that sets f as days, if f is a date.
func daysInCase(node qb.Expr, f *meta.Field) qb.Expr {
	c, ok := node.(qb.Case)
	if !ok || !f.IsDate() {
		return node
	}

	mark := func(e qb.Expr) qb.Expr {
		p, ok := qb.ParamOf(e)
		if !ok {
			return daysInCase(e, f)
		}

		if secret, ok := p.Value.(qb.Secret); ok {
			return qb.Param{Value: qb.Secret{V: asDay(f, secret.V)}}
		}

		return qb.Param{Value: asDay(f, p.Value)}
	}

	out := qb.Case{Whens: slices.Clone(c.Whens), Else: mark(c.Else)}

	for i, w := range out.Whens {
		out.Whens[i].Then = mark(w.Then)
	}

	return out
}

// Inc adds n to a column, in the database. The field is of any type the
// database adds to, such as a number, a decimal, or a pointer or sql.Null of
// one, and n is a value of the type it holds: Inc(&Posts.Votes, 1) for a Votes
// *int. A column that can hold NULL counts from zero, so Inc on a NULL sets n.
// An integer field takes a whole step, an integer or a float such as 2.0, and
// refuses one with a fraction, which the database would round.
func Inc[V, N any](field *V, n N) Assignment { return step(pointerTo(field), "+", n) }

// Dec subtracts n from a column, in the database, as Inc adds it: a NULL
// counts from zero.
func Dec[V, N any](field *V, n N) Assignment { return step(pointerTo(field), "-", n) }

// step is Inc and Dec: column op n, with COALESCE(column, 0) for a column that
// can hold NULL, which would otherwise stay NULL.
func step(field fieldPointer, op string, n any) Assignment {
	f, model, err := readFieldOf(field)
	if err == nil {
		err = notJSONPath(f, model)
	}

	if err != nil {
		return Assignment{err: err}
	}

	// An integer column would round a fraction away, where Inc[V Number] did
	// not compile. It took a whole constant such as 2.0, which is a float64 here.
	if held := heldType(field.valueType()); isInteger(held) && !whole(n) {
		return Assignment{
			err: fmt.Errorf(
				"ant: %s holds %s, so a step must be an integer or a whole float, not %v of type %T",
				f.Name,
				held,
				n,
				n,
			),
		}
	}

	col := model.ColumnOf(f)
	left := col

	if canBeNull(f) {
		left = qb.Func{Name: "COALESCE", Args: []qb.Expr{col, qb.Fragment{SQL: "0"}}}
	}

	refs := model.Self()

	return setExpr(field, expression{
		node: qb.Binary{Left: left, Op: op, Right: hidden(n, readsSensitive(col, refs))},
		refs: refs,
	})
}

// heldType is the value a field of type t holds: a pointer's element, or the
// value of an sql.Null and the other nullable structs with a Valid flag.
func heldType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t.Kind() == reflect.Struct && t.NumField() == 2 {
		if valid, ok := t.FieldByName("Valid"); ok && valid.Type.Kind() == reflect.Bool &&
			valid.Index[0] == 1 {
			return t.Field(0).Type
		}
	}

	return t
}

// whole reports whether n is a whole number: an integer, or a float with no
// fraction, or a pointer to one.
func whole(n any) bool {
	v := reflect.ValueOf(n)

	for v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}

	switch v.Kind() {
	case reflect.Float32, reflect.Float64:
		f := v.Float()

		return f == math.Trunc(f) && !math.IsInf(f, 0)
	case reflect.Invalid:
		return false
	}

	return isInteger(v.Type())
}

// isInteger reports whether t is an integer type.
func isInteger(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	}

	return false
}

// assignedTwice refuses a write that gives one column two values. PostgreSQL and
// SQL Server refuse it, and MySQL keeps the last, so ant refuses it everywhere,
// with the column's name. What names the column, such as an assignment or a
// mapping, says what the write does with it.
func assignedTwice(model *meta.Model, what string, columns []string) error {
	seen := make(map[string]bool, len(columns))

	for _, column := range columns {
		if !seen[column] {
			seen[column] = true

			continue
		}

		name := column

		if f := model.Column(column); f != nil {
			name = f.Name
		}

		return fmt.Errorf("ant: %s.%s has two %s; give it one", model.Type.Name(), name, what)
	}

	return nil
}

// assignedColumns returns the columns set assigns, in order.
func assignedColumns(set []qb.Assignment) []string {
	out := make([]string, len(set))

	for i, a := range set {
		out[i] = a.Column
	}

	return out
}
