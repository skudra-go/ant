package ant

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

// Fields returns a probe for T. A probe holds no data. Its field addresses
// identify columns, so &Users.Age names the age column of User:
//
//	var Users = ant.Fields[User]()
//
// A field pointer into the value of an ant.JSON column, as
// &Users.Meta.V.Address.City, names the value at its json keys inside the
// document, which conditions, ordering and projections read as its Go type.
//
// Declare one probe per model at package level. By convention it is named after
// the model in the plural, as its table is, so the names never clash. Any name
// works.
func Fields[T any]() *T {
	return meta.Probe[T]()
}

// fieldPointer is a pointer to a field of a probe, without its type. What takes one is
// compiled once, where a function that takes a *V is compiled for each V, in every
// package that calls it (decision 366).
type fieldPointer struct{ pointer any }

// pointerTo costs the compiler little, so that what calls it, such as Like, is still
// inlined, and a constant given to it needs no allocation.
func pointerTo[V any](field *V) fieldPointer { return fieldPointer{field} }

// valueType returns the type of the field.
func (p fieldPointer) valueType() reflect.Type { return reflect.TypeOf(p.pointer).Elem() }

func (p fieldPointer) addr() uintptr { return reflect.ValueOf(p.pointer).Pointer() }

// fieldOf resolves a probe field to its metadata. A field inside a JSON
// column's value is refused: what takes a field from here writes, configures
// or names the column, which a value inside it is not.
func fieldOf(field fieldPointer) (*meta.Field, *meta.Model, error) {
	f, model, err := readFieldOf(field)
	if err != nil {
		return nil, nil, err
	}

	if err := notJSONPath(f, model); err != nil {
		return nil, nil, err
	}

	return f, model, nil
}

// notJSONPath refuses f if it is a value inside a JSON column, naming it.
func notJSONPath(f *meta.Field, model *meta.Model) error {
	if f.JSONPath == nil {
		return nil
	}

	return fmt.Errorf(
		"%w: %s.%s is read and compared, not written, configured or named as a column",
		ErrJSONPath,
		model.Type.Name(),
		f.Name,
	)
}

// valueOf is readFieldOf for a field compared with a value, ordered or read
// into Go: a struct, map or slice inside a JSON column is neither, so it is
// refused, naming what works on it.
func valueOf(field fieldPointer) (*meta.Field, *meta.Model, error) {
	f, model, err := readFieldOf(field)
	if err == nil && f.JSONPath != nil && f.JSONPath.As == qb.JSONDocument {
		err = fmt.Errorf(
			"%w: %s.%s holds a JSON object or array: compare the fields inside it, or use JSONContains, JSONHasKey, JSONLength or IsNull",
			ErrJSONPath,
			model.Type.Name(),
			f.Name,
		)
	}

	return f, model, err
}

// readFieldOf resolves a probe field to its metadata, for a read: a field
// inside a JSON column's value resolves to that value, whose ColumnOf reads it
// (decision 217).
func readFieldOf(field fieldPointer) (*meta.Field, *meta.Model, error) {
	ref, ok := meta.ResolveAt(field.addr(), field.valueType())

	switch {
	case !ok:
		return nil, nil, notProbe(field.valueType())
	case ref.Err != nil:
		return nil, nil, fmt.Errorf("%w: %s.%w", ErrJSONPath, ref.Model.Type.Name(), ref.Err)
	case ref.Field == nil:
		// The model and relation are here even though the field is not, so the
		// error names what it is: User.Posts, not just "a relation". A slice is
		// filtered with Has, a pointer to one row with HasOne.
		if advice := ref.Relation.ValueAdvice(); advice != "" {
			return nil, nil, fmt.Errorf(
				"%w: %s.%s: %s",
				ErrNotColumn,
				ref.Model.Type.Name(),
				ref.Relation.Name,
				advice,
			)
		}

		has := "ant.HasOne"

		if field.valueType().Kind() == reflect.Slice {
			has = "ant.Has"
		}

		return nil, nil, fmt.Errorf(
			"%w: %[2]s.%[3]s is a relation%[4]s; use a column of %[2]s, or filter with %[5]s on %[2]s.%[3]s",
			ErrNotColumn,
			ref.Model.Type.Name(),
			ref.Relation.Name,
			callNeeds(calledName(), "a column"),
			has,
		)
	}

	return ref.Field, ref.Model, nil
}

// relation resolves a probe relation field.
func relation(field fieldPointer) (*meta.Relation, error) {
	ref, ok := meta.ResolveAt(field.addr(), field.valueType())

	switch {
	case !ok:
		return nil, notProbe(field.valueType())
	case ref.Relation == nil && ref.Field == nil:
		return nil, ErrNotRelation
	case ref.Relation == nil:
		// A column used as a relation names itself, as User.Name.
		return nil, fmt.Errorf(
			"%w: %s.%s is a column%s; pass a relation: a field that holds related rows",
			ErrNotRelation,
			ref.Model.Type.Name(),
			ref.Field.Name,
			callNeeds(calledName(), "a relation"),
		)
	}

	return ref.Relation, nil
}

// callNeeds is ", and call needs what", or "" when the function called is not
// known.
func callNeeds(call, what string) string {
	if call == "" {
		return ""
	}

	return ", and " + call + " needs " + what
}

// notProbeError is ErrNotProbe for a pointer that is not a field of a probe. It
// names the function that got it and the pointer's Go type, and says how to
// make a probe. The first query the mistake reaches names its models in the
// fix, through builder.fail, so the fix says ant.Fields[User]() for a query of
// User rather than an example model. It names no field: which one was meant is
// not known.
type notProbeError struct {
	call    string   // the function called, as ant.Gt, or ""
	pointer string   // the pointer's Go type, as *int
	models  []string // the models of the query it reached, or nil
}

func notProbe(t reflect.Type) error {
	return &notProbeError{
		call:    calledName(),
		pointer: reflect.PointerTo(t).String(),
	}
}

func (e *notProbeError) Error() string {
	var b strings.Builder

	b.WriteString(ErrNotProbe.Error())
	b.WriteString(": ")

	if e.call != "" {
		b.WriteString(e.call)
		b.WriteString(" ")
	}

	b.WriteString("got a ")
	b.WriteString(e.pointer)
	b.WriteString("; pass a field of a probe")

	if len(e.models) > 0 {
		b.WriteString(" from ")
		b.WriteString(probesOf(e.models))
	} else {
		b.WriteString(", as &Users.Age with var Users = ant.Fields[User]()")
	}

	b.WriteString(", not a field of a local variable or a copy")

	return b.String()
}

func (e *notProbeError) Unwrap() error { return ErrNotProbe }

// joinType is the type errors.Join returns, the only error with several
// wrapped errors whose text inQuery can rebuild.
var joinType = reflect.TypeOf(errors.Join(ErrNotProbe))

// inQuery returns err with models, the models of the query it reached, named
// in the fix of each ErrNotProbe in it that names none yet, or nil when there
// is none to name. An error that passes through a subquery and then its outer
// query keeps the subquery's models. What it changes it copies, since a
// condition can be shared by queries of different models.
func inQuery(err error, models []string) error {
	switch e := err.(type) {
	case *notProbeError:
		if e.models != nil || len(models) == 0 {
			return nil
		}

		named := *e
		named.models = models

		return &named
	case interface{ Unwrap() []error }:
		if reflect.TypeOf(err) != joinType {
			return nil
		}

		errs := e.Unwrap()
		out := make([]error, len(errs))
		changed := false

		for i, inner := range errs {
			out[i] = inner

			if named := inQuery(inner, models); named != nil {
				out[i] = named
				changed = true
			}
		}

		if !changed {
			return nil
		}

		return errors.Join(out...)
	}

	return nil
}

// probesOf names the probes of models, as ant.Fields[User]() or
// ant.Fields[Post]() or ant.Fields[User]().
func probesOf(models []string) string {
	if len(models) == 0 {
		return "a probe of a model the query reads"
	}

	probes := make([]string, len(models))

	for i, m := range models {
		probes[i] = "ant.Fields[" + m + "]()"
	}

	last := len(probes) - 1
	if last == 0 {
		return probes[0]
	}

	return strings.Join(probes[:last], ", ") + " or " + probes[last]
}

// antPackage is this package's import path, which the names of its functions
// in a stack start with.
var antPackage = reflect.TypeFor[Cond]().PkgPath()

// calledName returns the exported function of this package that the
// application called, as ant.Gt or Query.OrderBy, for an error to name it, or
// "" when there is none. It walks the stack outward from its caller while the
// frames are in this package, so the name is that of the outermost exported
// function below the application's own code: Table.Include, not the helpers
// it calls. runtime.CallersFrames gives inlined calls their own frames.
//
// The name comes from the stack because a probe mistake is found deep in
// helpers that some 25 functions share; passing the name down each of them
// would put it on every call. A stack walk costs microseconds and allocates,
// so only code that is building an error calls this.
func calledName() string {
	var pcs [64]uintptr

	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	name := ""

	for {
		frame, more := frames.Next()

		// A test in this package calls ant as an application does, so its
		// frame ends the walk as one from outside would.
		public, ours := publicName(frame.Function)
		if !ours || strings.HasSuffix(frame.File, "_test.go") {
			break
		}

		if public != "" {
			name = public
		}

		if !more {
			break
		}
	}

	return name
}

// publicName turns the name of a function in a stack into the name the
// application calls it by: github.com/skudra-go/ant.Gt[...] is ant.Gt, and
// github.com/skudra-go/ant.(*Query[go.shape.struct { ID int64 }]).OrderBy is
// Query.OrderBy. ours reports whether the function is in this package, not in
// a subpackage or another module. name is "" for one the application cannot
// call: an unexported function, a method of an unexported type, a closure
// (F.func1) or the body of a range-over-func loop (F-range1).
func publicName(function string) (name string, ours bool) {
	rest, ok := strings.CutPrefix(function, antPackage+".")
	if !ok {
		return "", false
	}

	// A generic instantiation is in brackets, which nest and hold shape names
	// with spaces, dots and parentheses of their own, as
	// [go.shape.struct { F func() }], so it goes before anything else is read.
	var plain strings.Builder

	depth := 0

	for _, r := range rest {
		switch {
		case r == '[':
			depth++
		case r == ']' && depth > 0:
			depth--
		case depth == 0 && r != '(' && r != ')' && r != '*':
			plain.WriteRune(r)
		}
	}

	rest = plain.String()

	if strings.Contains(rest, "-") {
		return "", true
	}

	parts := strings.Split(rest, ".")
	if len(parts) > 2 {
		return "", true
	}

	for _, part := range parts {
		first, _ := utf8.DecodeRuneInString(part)
		if !unicode.IsUpper(first) {
			return "", true
		}
	}

	if len(parts) == 1 {
		return "ant." + rest, true
	}

	return rest, true
}

// wrongRelation is the error for a relation used with a model that does not own
// it. It names the relation, as Post.User, the model it was used with, and the
// function that used it.
func wrongRelation(r *meta.Relation, with *meta.Model) error {
	return fmt.Errorf(
		"%w: %s.%s is not a relation of %s%s; use a relation of %s",
		ErrWrongModel,
		r.Owner.Type.Name(),
		r.Name,
		with.Type.Name(),
		usedBy(calledName()),
		probesOf([]string{with.Type.Name()}),
	)
}

// wrongField is the error for a field used with a model it does not belong to.
// It names the field, as Post.Rank, the model it was used with, and the
// function that used it.
func wrongField(f *meta.Field, owner, with *meta.Model) error {
	return fmt.Errorf(
		"%w: %s.%s is not a field of %s%s; use a field of %s",
		ErrWrongModel,
		owner.Type.Name(),
		f.Name,
		with.Type.Name(),
		usedBy(calledName()),
		probesOf([]string{with.Type.Name()}),
	)
}

// columnOf returns the field of model for a column, for an error that names it. A field
// named before Open has the column it had then, which WithNaming may have renamed, so
// the column stands for a field that is not found.
func columnOf(model *meta.Model, column string) *meta.Field {
	if f := model.Column(column); f != nil {
		return f
	}

	return &meta.Field{Name: column, Column: column}
}

// usedBy is ", so call cannot use it", or "" when the function called is not
// known.
func usedBy(call string) string {
	if call == "" {
		return ""
	}

	return ", so " + call + " cannot use it"
}

// linkOf resolves a relation to R.
func linkOf(field fieldPointer) (*meta.Relation, meta.Link, error) {
	r, err := relation(field)
	if err != nil {
		return nil, meta.Link{}, err
	}

	link, err := linkFor(r)

	return r, link, err
}

// linkFor resolves a relation after configuring the models it connects.
func linkFor(r *meta.Relation) (meta.Link, error) {
	configureModel(r.Owner)
	configureModel(meta.OfType(r.Target))

	if r.Pivot != nil && r.Pivot.Middle != nil {
		configureModel(r.Pivot.Middle)
	}

	return r.Link()
}
