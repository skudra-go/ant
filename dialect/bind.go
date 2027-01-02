package dialect

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

// Bind prepares raw SQL for d. Three forms of argument are accepted:
//
//   - The dialect's own placeholders, such as $1, pass through unchanged.
//   - sql.Named arguments are written @name.
//   - Otherwise ? works as a placeholder, but only when the query uses no
//     numbered placeholders and has exactly one ? per argument. PostgreSQL also
//     has a ? operator on jsonb, and those queries fail one of these tests. With
//     another number of arguments the query is an error where the database has no
//     other use for ?, and is left to the driver where ? is its own placeholder.
//
// With @name or ?, a slice directly inside IN (...) expands to one placeholder
// per element, and an empty slice becomes NULL. Anywhere else a slice is one
// value, so = ANY(@ids) passes an array. Text in strings, quoted identifiers,
// comments, and dollar quotes is left alone, as are operators like @>.
//
// On a database whose columns keep no zone, times among the bound values are put
// in UTC, after lists are expanded, so each element is, and each value is bound
// as Render binds it.
func Bind(d Dialect, query string, args []any) (string, []any, error) {
	text, bound, err := bind(d, query, args)
	if err != nil || len(bound) == 0 {
		return text, bound, err
	}

	out := make([]any, len(bound))

	s := SyntaxOf(d)

	for i, a := range bound {
		out[i] = boundValue(s, a)
	}

	return text, out, nil
}

// coerceInt8Kind rewrites a value whose dynamic kind is int8 to int64 so a
// driver that encodes one-byte ints as unsigned tinyint cannot wrap a negative
// value. Named types with an int8 underlying kind are converted too, as are
// non-nil pointers to them; a nil pointer is left as nil. Values that convert
// themselves through driver.Valuer are left untouched, as are values of every
// other kind.
func coerceInt8Kind(v any) any {
	if v == nil {
		return v
	}

	// Keep a self-converting type's Value() implementation. A value receiver is
	// found on v directly; a pointer receiver is found on a pointer to the named
	// int8 kind because Arg() runs this before addressed() promotes the value.
	if _, ok := v.(driver.Valuer); ok {
		return v
	}

	rv := reflect.ValueOf(v)

	if rv.Kind() == reflect.Int8 && reflect.PointerTo(rv.Type()).Implements(valuerType) {
		return v
	}

	switch rv.Kind() {
	case reflect.Int8:
		return int64(rv.Int())
	case reflect.Ptr:
		if rv.IsNil() || rv.Elem().Kind() != reflect.Int8 {
			return v
		}

		n := rv.Elem().Int()

		return &n
	}

	return v
}

// typedBytes returns a value that holds bytes as SQL Server's column for its type
// takes it: a string for a json.RawMessage, or another type of bytes whose
// ColumnType is not binary, and a binary NULL for a NULL of binary. It looks
// through pointers, an sql.Null and a secret, and returns any other value as it
// is.
func typedBytes(v any) any {
	if secret, ok := v.(qb.Secret); ok {
		return qb.Secret{V: typedBytes(secret.V)}
	}

	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return v
	}

	t := pointee(rv.Type())
	null := t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null[")

	if null {
		f, _ := t.FieldByName("V")
		t = pointee(f.Type)
	}

	// A pointer type with no end holds nothing.
	if t.Kind() == reflect.Pointer {
		return v
	}

	in := columnOf(t)
	if in == otherColumn {
		return v
	}

	binary := in == binaryColumn

	rv = pointedAt(rv)
	if rv.IsValid() && null {
		if rv.FieldByName("Valid").Bool() {
			rv = pointedAt(rv.FieldByName("V"))
		} else {
			rv = reflect.Value{}
		}
	}

	stored := rv.IsValid() && !(rv.Kind() == reflect.Slice && rv.IsNil())

	switch {
	case !stored && binary:
		return []byte(nil)
	case !stored || binary:
		return v
	case rv.Kind() != reflect.Slice || reflect.PointerTo(t).Implements(valuerType):
		return v // it says itself what it stores
	}

	return string(rv.Bytes())
}

// byteColumn is what SQL Server stores a Go type in, as far as typedBytes asks.
type byteColumn int

const (
	otherColumn  byteColumn = iota // a type that is not bytes
	binaryColumn                   // varbinary
	textColumn                     // text, for a type of bytes
)

var byteColumns sync.Map // reflect.Type -> byteColumn

func columnOf(t reflect.Type) byteColumn {
	if known, ok := byteColumns.Load(t); ok {
		return known.(byteColumn)
	}

	in := otherColumn

	switch {
	case t == reflect.TypeFor[json.RawMessage]():
		in = textColumn
	case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8:
		in = binaryColumn
	}

	if typed, ok := reflect.New(t).Interface().(interface{ ColumnType(dialect string) string }); ok {
		binary := strings.Contains(strings.ToLower(typed.ColumnType("sqlserver")), "binary")

		switch {
		case binary:
			in = binaryColumn
		case in == binaryColumn:
			in = textColumn
		}
	}

	byteColumns.Store(t, in)

	return in
}

// bareNull takes a sql.Null apart around a value that pgx encodes and the
// wrapper's Value does not pass on whole: a duration came as an int64, a uint64
// past math.MaxInt64 was refused, and a net.IP had no encoding at all. An invalid
// one is NULL. A secret's value is taken apart the same way.
func bareNull(v any) (any, bool) {
	if secret, ok := v.(qb.Secret); ok {
		inner, ok := bareNull(secret.V)

		return qb.Secret{V: inner}, ok
	}

	t := reflect.TypeOf(v)
	if t == nil || t.Kind() != reflect.Struct || !isNull(t) {
		return v, false
	}

	field, _ := t.FieldByName("V")
	if !encodedBare(pointee(field.Type)) {
		return v, false
	}

	rv := reflect.ValueOf(v)
	if !rv.FieldByName("Valid").Bool() {
		return nil, true
	}

	return rv.FieldByName("V").Interface(), true
}

// encodedBare reports whether pgx encodes a value of t and not an sql.Null of it.
func encodedBare(t reflect.Type) bool {
	if t.Implements(valuerType) || reflect.PointerTo(t).Implements(valuerType) {
		return false
	}

	return t.Kind() == reflect.Uint || t.Kind() == reflect.Uint64 ||
		t == durationType || t == ipType
}

// checkedUint returns a uint past math.MaxInt64 as a uint64, which a driver
// refuses or stores whole. database/sql converts a uint to an int64 without a
// check, so one was stored as a negative number, and read back as an error.
func checkedUint(v any) any {
	if secret, ok := v.(qb.Secret); ok {
		return qb.Secret{V: checkedUint(secret.V)}
	}

	if n, ok := v.(uint); ok {
		if uint64(n) > math.MaxInt64 {
			return uint64(n)
		}

		return v
	}

	if plain(v) {
		return v
	}

	t := reflect.TypeOf(v)
	if k := pointee(t).Kind(); k != reflect.Uint && k != reflect.Uintptr ||
		t.Implements(valuerType) || reflect.PointerTo(pointee(t)).Implements(valuerType) {
		return v
	}

	rv := pointedAt(reflect.ValueOf(v))
	if !rv.IsValid() || rv.Uint() <= math.MaxInt64 {
		return v
	}

	return rv.Uint()
}

// addressed passes v by pointer when only its pointer converts itself, as a
// type does whose Value method has a pointer receiver: database/sql takes v as it
// is, and would not find the method. A secret's value is passed the same way.
func addressed(v any) any {
	if secret, ok := v.(qb.Secret); ok {
		return qb.Secret{V: addressed(secret.V)}
	}

	t := reflect.TypeOf(v)
	if t == nil || !byPointer(t) {
		return v
	}

	p := reflect.New(t)
	p.Elem().Set(reflect.ValueOf(v))

	return p.Interface()
}

// byPointer reports whether only a pointer to a value of t converts itself. The
// answer is kept for each type: finding it compares method sets by reflection,
// which took more time than everything else in rendering a large INSERT.
func byPointer(t reflect.Type) bool {
	if known, ok := pointerValuers.Load(t); ok {
		return known.(bool)
	}

	only := !t.Implements(valuerType) && reflect.PointerTo(t).Implements(valuerType)
	pointerValuers.Store(t, only)

	return only
}

var pointerValuers sync.Map // reflect.Type to bool

func bind(d Dialect, query string, args []any) (string, []any, error) {
	named := map[string]any{}

	for _, a := range args {
		if n, ok := a.(sql.NamedArg); ok {
			named[n.Name] = n.Value
		}
	}

	switch {
	case len(named) > 0 && len(named) != len(args):
		return "", nil, errors.New("ant: raw query mixes named and positional arguments")
	case len(named) > 0:
		return bindNamed(d, query, named)
	case len(args) == 0:
		return query, args, nil
	}

	switch marks := questionMarks(d, query); {
	case marks == len(args):
		return bindMarks(d, query, args)
	case marks > 0 && numbered(d) && !strings.Contains(query, d.Placeholder(1)):
		// The arguments have no place, and the database would call it a syntax error
		// near the word after a ?.
		err := fmt.Errorf("ant: raw query has %d ? marks and %d arguments", marks, len(args))

		if d.Name() == "postgres" {
			err = fmt.Errorf("%w; if a ? is the jsonb operator, write the placeholders as $1", err)
		}

		return "", nil, err
	}

	return query, args, nil
}

// utc returns v with its time in UTC, for a database whose columns drop the
// zone, wherever the time is held: directly, behind a pointer, in sql.NullTime
// or an sql.Null that holds one, or a type built on either, such as
// ant.DeletedAt, in a slice, which is an array on PostgreSQL, or in a qb.Secret,
// which stays one. Anything else, and NULL, comes back as it was. to puts one time
// in UTC: time.Time.UTC, or valuer.DayOf for a day.
func utc(v any, to func(time.Time) time.Time) any { return utcAt(v, to, 0) }

// unmarked returns v without the mark of a value for a date column, which may
// be inside a secret, and whether it had one.
func unmarked(v any) (any, bool) {
	switch t := v.(type) {
	case valuer.Day:
		return t.V, true
	case qb.Secret:
		if day, ok := t.V.(valuer.Day); ok {
			return qb.Secret{V: day.V}, true
		}
	}

	return v, false
}

// maxDepth bounds how deep utc follows secrets in secrets, which could hold
// themselves.
const maxDepth = 64

func utcAt(v any, to func(time.Time) time.Time, depth int) any {
	if depth > maxDepth {
		return failed{fmt.Errorf("ant: %T holds itself", v)}
	}

	switch t := v.(type) {
	case time.Time:
		// A time that is in UTC already goes on as it is, not as a copy.
		if at := to(t); at != t {
			return at
		}

		return v
	case *time.Time:
		if t != nil {
			return to(*t)
		}
	case []time.Time:
		return eachTime(t, func(at *time.Time) { *at = to(*at) })
	case []*time.Time:
		return eachTime(t, func(at **time.Time) {
			if *at != nil {
				*at = new(to(**at))
			}
		})
	case []sql.NullTime:
		return eachTime(t, func(at *sql.NullTime) { at.Time = to(at.Time) })
	case []sql.Null[time.Time]:
		return eachTime(t, func(at *sql.Null[time.Time]) { at.V = to(at.V) })
	case qb.Secret:
		return qb.Secret{V: utcAt(t.V, to, depth+1)}
	case *qb.Secret:
		if t != nil {
			return &qb.Secret{V: utcAt(t.V, to, depth+1)}
		}
	case driver.Valuer:
		// database/sql treats a nil pointer as NULL without calling Value.
		rv := reflect.ValueOf(t)
		if rv.Kind() == reflect.Pointer && rv.IsNil() || !givesTime(rv, &trail{}) {
			return v
		}

		// A secret inside stays one: what Value gives goes on in a qb.Secret,
		// so that logged values still hide it. That is settled first, as Value
		// may change what the Valuer holds.
		secret := hidesSecret(rv, &trail{})

		// Value runs once: its result goes on in place of v, so that a type
		// that overrides Value is not asked twice.
		value, err := t.Value()

		switch at, ok := value.(time.Time); {
		case err != nil:
			return failed{err}
		case ok:
			value = to(at)
		}

		if secret {
			return qb.Secret{V: value}
		}

		return value
	default:
		// database/sql follows pointers, however many, to the first Valuer or
		// value, so ant does too, and a time found there goes on in place of
		// the chain.
		rv := reflect.ValueOf(v)

		if rv.Kind() == reflect.Slice {
			if times, ok := timeSlice(rv); ok {
				return utcAt(times, to, depth+1)
			}
		}

		if rv.Kind() != reflect.Pointer {
			return v
		}

		// An interface on the way is followed too, as database/sql does when it
		// takes the value a pointer points at.
		onward := func(rv reflect.Value) bool {
			return rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface
		}

		var seen []uintptr

		for onward(rv) && !rv.IsNil() {
			// A chain that comes back to a pointer on it never ends, and
			// database/sql would follow it until its stack ran out.
			if rv.Kind() == reflect.Pointer {
				if slices.Contains(seen, rv.Pointer()) {
					return failed{fmt.Errorf("ant: %T points back at itself", v)}
				}

				seen = append(seen, rv.Pointer())
			}

			rv = rv.Elem()

			if _, ok := rv.Interface().(driver.Valuer); ok {
				break
			}
		}

		// A nil pointer is NULL to database/sql, Valuer or not.
		if onward(rv) && rv.IsNil() {
			return v
		}

		elem := rv.Interface()

		// A Valuer at the end that utc asks gives what goes on, NULL and errors
		// included, rather than having it asked again. Whether it is asked is
		// settled first, since Value may change what the Valuer holds, and the
		// chain may end in an interface, so the Valuer's own type is judged.
		_, valuer := elem.(driver.Valuer)
		asked := valuer && givesTime(reflect.ValueOf(elem), &trail{})

		out := utcAt(elem, to, depth+1)

		if asked {
			return out
		}

		switch out.(type) {
		case time.Time, qb.Secret, *qb.Secret,
			[]time.Time, []*time.Time, []sql.NullTime, []sql.Null[time.Time]:
			return out
		}
	}

	return v
}

// timeSlice returns v, a slice of a type of its own, as the plain slice of times
// it is, or false if it holds something else.
func timeSlice(v reflect.Value) (any, bool) {
	for _, plain := range timeSlices {
		if v.Type() != plain && v.Type().Elem() == plain.Elem() {
			return v.Convert(plain).Interface(), true
		}
	}

	return nil, false
}

var timeSlices = []reflect.Type{
	reflect.TypeFor[[]time.Time](),
	reflect.TypeFor[[]*time.Time](),
	reflect.TypeFor[[]sql.NullTime](),
	reflect.TypeFor[[]sql.Null[time.Time]](),
}

// eachTime returns a copy of times, an array, with put applied to each: the
// application's own slice stays as it is.
func eachTime[T any](times []T, put func(*T)) any {
	if times == nil {
		return times
	}

	out := slices.Clone(times)
	for i := range out {
		put(&out[i])
	}

	return out
}

// failed is a Valuer that gives the error another Valuer gave, so that the
// error reaches database/sql as it would have.
type failed struct{ err error }

func (f failed) Value() (driver.Value, error) { return nil, f.err }

var (
	timeType   = reflect.TypeFor[time.Time]()
	nullTime   = reflect.TypeFor[sql.NullTime]()
	secretType = reflect.TypeFor[qb.Secret]()
	valuerType = reflect.TypeFor[driver.Valuer]()
	// durationType is time.Duration, which pgx writes as an interval.
	durationType = reflect.TypeFor[time.Duration]()
	ipType       = reflect.TypeFor[net.IP]()
)

// maxSteps bounds the parts of a value one walk looks at. Parts that share
// pointers are each walked, so a value whose parts keep sharing what follows
// them could take a walk that doubles at every level; no Valuer that gives a
// time comes near this.
const maxSteps = 1 << 12

// trail is what one walk of a value is on: the pointers followed on the way to
// the part it looks at now, and how many parts it has looked at. A value can
// hold itself only through a pointer, as sql.Null[any]{V: &itself} does, so a
// walk that comes back to a pointer on its way stops there. A pointer that two
// parts share, as two embedded fields may, is on neither's way to the other, and
// is followed from each.
type trail struct {
	pointers []uintptr
	steps    int
}

// enter starts on a part of the value, and returns where the way stood, for
// leave to go back to once the part is done. ok is false once the walk has
// looked at maxSteps parts.
func (tr *trail) enter() (at int, ok bool) {
	tr.steps++

	return len(tr.pointers), tr.steps <= maxSteps
}

// leave goes back along the way to where it stood at enter.
func (tr *trail) leave(at int) { tr.pointers = tr.pointers[:at] }

// passed reports whether the pointer v is on the way here already, and puts it
// on the way if not.
func (tr *trail) passed(v reflect.Value) bool {
	if slices.Contains(tr.pointers, v.Pointer()) {
		return true
	}

	tr.pointers = append(tr.pointers, v.Pointer())

	return false
}

// follow takes v past pointers and interfaces, and reports false for nil or a
// pointer on the way here already.
func (tr *trail) follow(v reflect.Value) (reflect.Value, bool) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() || v.Kind() == reflect.Pointer && tr.passed(v) {
			return v, false
		}

		v = v.Elem()
	}

	return v, true
}

// isNull reports whether t is an instantiation of sql.Null.
func isNull(t reflect.Type) bool {
	return t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null[")
}

// hidesSecret reports whether the Valuer v gives a qb.Secret's value: it is
// one, or an sql.Null or a struct built on one holds one.
func hidesSecret(v reflect.Value, tr *trail) bool {
	at, ok := tr.enter()
	defer tr.leave(at)

	if !ok {
		return false
	}

	v, ok = tr.follow(v)
	if !ok {
		return false
	}

	switch t := v.Type(); {
	case t == secretType:
		return true
	case isNull(t):
		return hidesSecret(v.FieldByName("V"), tr)
	case t.Kind() != reflect.Struct:
		return false
	}

	for i := range v.NumField() {
		if v.Type().Field(i).Anonymous && hidesSecret(v.Field(i), tr) {
			return true
		}
	}

	return false
}

// givesTime reports whether the Valuer v gives a time: sql.NullTime, an sql.Null
// of a time or of a pointer to one, an sql.Null of an interface that holds a
// time now, or a struct built on one of these, such as ant.DeletedAt. Other
// Valuers, such as JSON or an encrypted value, are left to database/sql, so
// their Value runs once.
func givesTime(v reflect.Value, tr *trail) bool {
	at, ok := tr.enter()
	defer tr.leave(at)

	if !ok {
		return false
	}

	v, ok = tr.follow(v)
	if !ok {
		return false
	}

	t := v.Type()

	switch {
	case t == nullTime:
		return true
	case t == secretType:
		// A secret gives what it holds, as database/sql converts it.
		return holdsTime(v.FieldByName("V"), tr)
	case isNull(t):
		// sql.Null gives what it holds once Valid, as database/sql converts it,
		// following pointers and asking a Valuer it holds. A time, or a pointer
		// to one, is known by its type. An interface, or a Valuer, is known by
		// what it holds now, which matters only once Valid.
		held := v.FieldByName("V")
		if pointsToTime(held.Type()) {
			return true
		}

		return v.FieldByName("Valid").Bool() && holdsTime(held, tr)
	case t.Kind() != reflect.Struct:
		return false
	}

	// A type that embeds a pointer to itself comes back to a pointer it
	// followed, or to nil, so this ends.
	for i := range t.NumField() {
		if t.Field(i).Anonymous && givesTime(v.Field(i), tr) {
			return true
		}
	}

	return false
}

// holdsTime reports whether v, past pointers and interfaces, is a time or a
// Valuer that gives one, as database/sql asks the first Valuer it meets.
func holdsTime(v reflect.Value, tr *trail) bool {
	at, ok := tr.enter()
	defer tr.leave(at)

	if !ok {
		return false
	}

	for {
		// Judged by its type, which a value read through an unexported field
		// can still give.
		if v.Kind() != reflect.Interface && v.Type().Implements(valuerType) {
			return givesTime(v, tr)
		}

		if v.Kind() != reflect.Pointer && v.Kind() != reflect.Interface {
			return v.Type() == timeType
		}

		if v.IsNil() || v.Kind() == reflect.Pointer && tr.passed(v) {
			return false // nil, or a chain that comes back to itself, holds no time
		}

		v = v.Elem()
	}
}

// pointsToTime reports whether t is a time or a pointer, however deep, to one.
func pointsToTime(t reflect.Type) bool { return pointee(t) == timeType }

// pointee returns the type at the end of a pointer type, however deep, and t
// itself when it is none. A pointer type may point to itself, as type loop *loop
// does, and has no end: it gives a pointer type.
func pointee(t reflect.Type) reflect.Type {
	var seen []reflect.Type

	for t.Kind() == reflect.Pointer && !slices.Contains(seen, t) {
		seen = append(seen, t)
		t = t.Elem()
	}

	return t
}

func bindNamed(d Dialect, query string, named map[string]any) (string, []any, error) {
	b := &binder{d: d}
	esc := lexis(d)
	used := map[use]string{}

	for i := 0; i < len(query); {
		if end := skipQuoted(query, i, esc); end > i {
			b.out.WriteString(query[i:end])
			i = end

			continue
		}

		name := nameAt(query, i)
		if name == "" {
			b.out.WriteByte(query[i])
			i++

			continue
		}

		value, ok := named[name]
		if !ok {
			return "", nil, fmt.Errorf("ant: raw query has no argument named %q", name)
		}

		i += len(name) + 1

		values, list := b.values(value, query[i:])
		as := use{name: name, list: list}

		// A numbered placeholder can be written again for the same value, but
		// each ? takes its own, so the value is bound again at each use.
		if text, seen := used[as]; seen && numbered(d) {
			b.out.WriteString(text)

			continue
		}

		used[as] = b.write(values)
	}

	for name := range named {
		_, value := used[use{name: name}]
		_, list := used[use{name: name, list: true}]

		if !value && !list {
			return "", nil, fmt.Errorf("ant: raw query does not use argument %q", name)
		}
	}

	return b.out.String(), b.args, nil
}

// use is how a query uses a named argument: as one value, or as the list of an
// IN. A slice is bound apart for each, as one array and as its elements.
type use struct {
	name string
	list bool
}

// numbered reports whether d's placeholders name their position, as $1 and @p1
// do, rather than taking the next argument, as ? does.
func numbered(d Dialect) bool { return d.Placeholder(1) != d.Placeholder(2) }

func bindMarks(d Dialect, query string, args []any) (string, []any, error) {
	b := &binder{d: d}
	esc := lexis(d)

	for i := 0; i < len(query); {
		if end := skipQuoted(query, i, esc); end > i {
			b.out.WriteString(query[i:end])
			i = end

			continue
		}

		if query[i] != '?' {
			b.out.WriteByte(query[i])
			i++

			continue
		}

		i++
		values, _ := b.values(args[0], query[i:])
		b.write(values)

		args = args[1:]
	}

	return b.out.String(), b.args, nil
}

// questionMarks returns how many ? marks the query has that can be placeholders, which
// is none in one with a $1.
func questionMarks(d Dialect, query string) int {
	esc := lexis(d)
	marks := 0

	for i := 0; i < len(query); {
		if end := skipQuoted(query, i, esc); end > i {
			i = end

			continue
		}

		switch {
		case query[i] == '?':
			marks++
		case query[i] == '$' && i+1 < len(query) && '0' <= query[i+1] && query[i+1] <= '9':
			return 0
		}

		i++
	}

	return marks
}

// nameAt returns the parameter name of an @name starting at i, if there is one.
func nameAt(query string, i int) string {
	if query[i] != '@' {
		return ""
	}

	end := i + 1
	for end < len(query) && isNameByte(query[end], end == i+1) {
		end++
	}

	return query[i+1 : end]
}

// binder collects arguments and writes their placeholders.
type binder struct {
	d    Dialect
	out  strings.Builder
	args []any
}

// values returns what v is bound as, given the query text after it: its elements
// if it is a list inside IN, which list reports, and v itself otherwise.
func (b *binder) values(v any, rest string) (values []any, list bool) {
	if values, ok := expandable(v); ok && insideIn(b.out.String(), rest) {
		return values, true
	}

	return []any{v}, false
}

// write writes the placeholders for values, and returns what it wrote.
func (b *binder) write(values []any) string {
	if len(values) == 0 {
		b.out.WriteString("NULL")

		return "NULL"
	}

	placeholders := make([]string, len(values))

	for i, value := range values {
		b.args = append(b.args, value)
		placeholders[i] = b.d.Placeholder(len(b.args))
	}

	text := strings.Join(placeholders, ", ")
	b.out.WriteString(text)

	return text
}

// basicType returns the unnamed type of a basic kind, or nil for a kind that
// has no plain form the driver could encode.
func basicType(k reflect.Kind) reflect.Type {
	switch k {
	case reflect.Bool:
		return reflect.TypeOf(false)
	case reflect.Int:
		return reflect.TypeFor[int]()
	case reflect.Int8:
		return reflect.TypeFor[int8]()
	case reflect.Int16:
		return reflect.TypeFor[int16]()
	case reflect.Int32:
		return reflect.TypeFor[int32]()
	case reflect.Int64:
		return reflect.TypeFor[int64]()
	case reflect.Uint:
		return reflect.TypeFor[uint]()
	case reflect.Uint16:
		return reflect.TypeFor[uint16]()
	case reflect.Uint32:
		return reflect.TypeFor[uint32]()
	case reflect.Uint64:
		return reflect.TypeFor[uint64]()
	case reflect.Float32:
		return reflect.TypeFor[float32]()
	case reflect.Float64:
		return reflect.TypeFor[float64]()
	case reflect.String:
		return reflect.TypeFor[string]()
	}

	return nil
}

// unnameSlice converts a slice of a named basic type to a slice of that
// underlying type, which is what the driver can encode as one array value.
// A slice whose element type already matches its underlying kind, a []byte, a
// driver.Valuer, also one only through a pointer, a slice of elements that convert
// themselves, and anything that is not a slice are returned unchanged. A secret's value
// is converted the same way, and stays a secret.
func unnameSlice(v any) any {
	if secret, ok := v.(qb.Secret); ok {
		return qb.Secret{V: unnameSlice(secret.V)}
	}

	if _, ok := v.(driver.Valuer); ok {
		return v
	}

	rv := reflect.ValueOf(v)
	if !rv.IsValid() || rv.Kind() != reflect.Slice || byPointer(rv.Type()) {
		return v
	}

	elem := rv.Type().Elem()
	if elem.Kind() == reflect.Uint8 {
		// A []byte is one value, not a list.
		return v
	}

	base := basicType(elem.Kind())

	if elem.Kind() == reflect.Pointer && elem.Elem().Kind() == reflect.String {
		base = reflect.TypeFor[*string]()
	}

	if base == nil {
		return v
	}

	// An element that converts itself may store something other than its
	// underlying value, so it is left for the driver to convert. So is a
	// time.Duration, which pgx writes to an interval as one, and to an integer
	// as its nanoseconds.
	if elem.Implements(valuerType) || reflect.PointerTo(elem).Implements(valuerType) ||
		elem == durationType {
		return v
	}

	// A named element type, as in `type Status string; []Status`, and a named
	// slice type are both rewritten to the plain form the driver encodes. Any
	// other slice is already the shape the driver expects.
	if elem == base && rv.Type().Name() == "" {
		return v
	}

	// A nil list is an empty one here, as an argument of <> ALL(?) in raw SQL. One
	// that a column takes is NULL before it comes this far: see meta.Field.Bound.
	out := reflect.MakeSlice(reflect.SliceOf(base), rv.Len(), rv.Len())

	for i := range rv.Len() {
		item := rv.Index(i)

		if elem.Kind() == reflect.Pointer && elem.Name() != "" {
			item = item.Convert(reflect.PointerTo(elem.Elem()))
		}

		out.Index(i).Set(item.Convert(base))
	}

	return out.Interface()
}

// expandable returns the elements of a slice that stands for a list of values.
// []byte is one value, as is any type that converts itself.
func expandable(v any) ([]any, bool) {
	if _, ok := v.(driver.Valuer); ok {
		return nil, false
	}

	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Slice || rv.Type().Elem().Kind() == reflect.Uint8 ||
		byPointer(rv.Type()) {
		return nil, false
	}

	list := make([]any, rv.Len())
	for i := range list {
		list[i] = rv.Index(i).Interface()
	}

	return list, true
}

// insideIn reports whether a placeholder between before and after is the whole
// of an IN (...) list.
func insideIn(before, after string) bool {
	before = strings.TrimSpace(before)
	if !strings.HasPrefix(strings.TrimSpace(after), ")") || !strings.HasSuffix(before, "(") {
		return false
	}

	before = strings.TrimSpace(strings.TrimSuffix(before, "("))

	return len(before) >= 2 && strings.EqualFold(before[len(before)-2:], "IN") &&
		(len(before) == 2 || !isNameByte(before[len(before)-3], true))
}

func isNameByte(c byte, first bool) bool {
	letter := c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'

	return letter || !first && '0' <= c && c <= '9'
}

// lexis says how a database reads raw SQL's quotes and comments.
func lexis(d Dialect) *Syntax {
	if d == nil {
		return &Syntax{}
	}

	return SyntaxOf(d)
}

// skipQuoted returns the end of the quoted region or comment that starts at i,
// or i if none does. One that never ends goes to the end of q.
//
// A backslash escapes the next character as Syntax says. Under MySQL's
// NO_BACKSLASH_ESCAPES, SELECT 'C:\', @a fails with does not use argument "a",
// which is a documented limit.
func skipQuoted(q string, i int, s *Syntax) int {
	rest := q[i:]

	switch c := rest[0]; {
	case c == '\'':
		return i + quotedEnd(rest, c, s.BackslashEscapes ||
			s.EStringBackslashEscapes && eStringPrefix(q, i))
	case c == '"':
		return i + quotedEnd(rest, c, s.BackslashEscapes)
	case c == '`' && s.BacktickNames:
		return i + quotedEnd(rest, c, false)
	case c == '[' && s.BracketNames:
		return i + quotedEnd(rest, ']', false)
	case lineComment(rest, s):
		if end := strings.IndexByte(rest, '\n'); end >= 0 {
			return i + end
		}

		return len(q)
	case strings.HasPrefix(rest, "/*"):
		return i + commentEnd(rest, s.NestedComments)
	case strings.HasPrefix(rest, "@@"):
		// An operator, or a variable of the server's, as @@ROWCOUNT is.
		end := 2
		for end < len(rest) && isNameByte(rest[end], end == 2) {
			end++
		}

		return i + end
	case c == '$' && !s.NoDollarQuotes && (i == 0 || !nameEnds(q[i-1])):
		tag := 1
		for tag < len(rest) && (isNameByte(rest[tag], tag == 1) || rest[tag] >= 0x80) {
			tag++
		}

		if tag == len(rest) || rest[tag] != '$' {
			return i
		}

		delimiter := rest[:tag+1]
		if end := strings.Index(rest[tag+1:], delimiter); end >= 0 {
			return i + tag + 1 + end + len(delimiter)
		}

		return len(q)
	}

	return i
}

func lineComment(q string, s *Syntax) bool {
	return q[0] == '#' && s.HashComments ||
		strings.HasPrefix(q, "--") && (!s.HashComments || len(q) == 2 || q[2] <= ' ')
}

// quotedEnd returns where a region that starts q ends: past its closing quote,
// which written twice stands for itself.
func quotedEnd(q string, closing byte, backslash bool) int {
	for j := 1; j < len(q); j++ {
		switch {
		case backslash && q[j] == '\\':
			j++
		case q[j] != closing:
		case j+1 < len(q) && q[j+1] == closing:
			j++
		default:
			return j + 1
		}
	}

	return len(q)
}

// commentEnd returns where the comment that starts q ends.
func commentEnd(q string, nested bool) int {
	depth := 1

	for j := 2; j < len(q)-1; j++ {
		switch {
		case q[j] == '*' && q[j+1] == '/':
			depth--
			j++

			if depth == 0 {
				return j + 1
			}
		case nested && q[j] == '/' && q[j+1] == '*':
			depth++
			j++
		}
	}

	return len(q)
}

// nameEnds reports whether a $ after c goes on with a name rather than starting
// a dollar quote, as in a$b$c.
func nameEnds(c byte) bool { return isNameByte(c, false) || c >= 0x80 || c == '$' }

// eStringPrefix reports whether the quote at i follows a standalone E or e.
// The byte before the E must be ASCII, not a dollar sign and not a name byte,
// so a longer identifier or a dollar-quote tag does not read as an E-string.
func eStringPrefix(q string, i int) bool {
	if i == 0 || q[i-1] != 'E' && q[i-1] != 'e' {
		return false
	}

	if i == 1 {
		return true
	}

	c := q[i-2]

	return c < 0x80 && c != '$' && !isNameByte(c, false)
}
