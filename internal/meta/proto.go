package meta

import (
	"fmt"
	"reflect"
	"strings"
)

// IsMessage reports whether t is a struct protoc-gen-go generated. Only its
// method is looked for, so ant needs no protobuf module.
func IsMessage(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}

	_, ok := reflect.PointerTo(t).MethodByName("ProtoReflect")

	return ok
}

// messageAdvice says what to declare a field as instead of the protobuf message
// t. A generated type cannot be given methods, so a Valuer is no way out.
func messageAdvice(t reflect.Type) string {
	const wellKnown = "google.golang.org/protobuf/types/known/"

	pkg, ok := strings.CutPrefix(t.PkgPath(), wellKnown)
	if !ok {
		return adviceFor("", t.Name())
	}

	return adviceFor(pkg, t.Name())
}

// adviceFor is messageAdvice for a type of the well-known package pkg, or of
// another one if pkg is empty.
func adviceFor(pkg, name string) string {
	switch pkg {
	case "timestamppb":
		return "declare it as time.Time, or *time.Time if it can be NULL, " +
			"and convert with AsTime and timestamppb.New"
	case "durationpb":
		return "declare it as time.Duration, and convert with AsDuration and durationpb.New"
	case "wrapperspb":
		return fmt.Sprintf("declare it as %s, which holds NULL as the wrapper does", wrapped(name))
	}

	return "keep a model of your own and convert between the two, " +
		"or store the message as JSON with ant.JSON"
}

// wrapped is the pointer type a wrapper message such as StringValue stands for.
func wrapped(name string) string {
	switch kind := strings.TrimSuffix(name, "Value"); kind {
	case "Bytes":
		return "[]byte"
	case "Double":
		return "*float64"
	case "Float":
		return "*float32"
	case "UInt32", "UInt64", "Int32", "Int64", "Bool", "String":
		return "*" + strings.ToLower(kind)
	}

	return "a pointer to its Go type"
}

// ValueAdvice returns what to do with a relation field whose target is no row,
// or "" if it may well be one: what to declare in place of a protobuf message.
func (r *Relation) ValueAdvice() string {
	if !IsMessage(r.Target) {
		return ""
	}

	return fmt.Sprintf(
		"%s is a protobuf message, which is neither a column nor a model: %s",
		r.Target,
		messageAdvice(r.Target),
	)
}

// oneofTag is the tag protoc-gen-go puts on a oneof's field, an interface.
const oneofTag = "protobuf_oneof"

// Oneof returns the Go path of a oneof in the value an ant.JSON[V] field holds,
// or "". encoding/json writes one and cannot read it, as it has no way to choose
// the type of an interface, so a row that holds one could not be read again.
func (f *Field) Oneof() string {
	t := f.Type
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	v, ok := jsonDocument(t)
	if !ok {
		return ""
	}

	return oneofIn(v, "", map[reflect.Type]bool{})
}

func oneofIn(t reflect.Type, path string, seen map[reflect.Type]bool) string {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		if readsItself(t) {
			return ""
		}

		return oneofIn(t.Elem(), path, seen)
	case reflect.Struct:
	default:
		return ""
	}

	if seen[t] || readsItself(t) {
		return ""
	}

	seen[t] = true

	for sf := range t.Fields() {
		if !sf.IsExported() || sf.Tag.Get("json") == "-" {
			continue
		}

		name := strings.TrimPrefix(path+"."+sf.Name, ".")

		if sf.Tag.Get(oneofTag) != "" {
			return name
		}

		if found := oneofIn(sf.Type, name, seen); found != "" {
			return found
		}
	}

	return ""
}

// readsItself reports whether encoding/json leaves reading t to its own method,
// as plugins that generate UnmarshalJSON for messages have it do.
func readsItself(t reflect.Type) bool {
	return reflect.PointerTo(t).Implements(jsonReader) || t.Implements(jsonReader)
}
