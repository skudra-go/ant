package meta

import (
	"database/sql"
	"database/sql/driver"
	"encoding"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"unicode"
	"unsafe"

	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

// Probes into JSON columns. A field of type ant.JSON[V] holds a document, and a
// field pointer into its V, as &Users.Meta.V.Address.City, names a value inside
// it: the path of json keys encoding/json writes V's fields under, read as the
// type of the Go field. Resolve finds the path from the pointer's offset and
// type, as it finds a column, and returns a Field whose JSONPath says where the
// value is. Such a field is read, never written (decision 217).

// JSONPath is set on a field that names a value inside a JSON column.
type JSONPath struct {
	// Column is the JSON column.
	Column *Field
	// Keys are the object keys from the document's root to the value.
	Keys []string
	// As is the type the value is read and compared as.
	As qb.JSONType
	// OwnJSON marks a Go type that writes its own JSON, as a decimal or a
	// uuid does: it is read as text, which equals as the value does but does
	// not order as it does.
	OwnJSON bool
}

// JSONKey checks that key reads the same on every database. encoding/json
// writes <, > and & as \u003c, \u003e and \u0026, and U+2028 and U+2029 as
// escapes too, which SQL Server's paths and MariaDB's JSON_CONTAINS_PATH
// compare with undecoded; a control character (below U+0020, or DEL) is an
// error in a MySQL or SQL Server path and a miss on MariaDB; and MariaDB reads
// no key that starts with -. Such a
// key would match on some databases and not on others, so it is refused on all
// (decision 217).
func JSONKey(key string) error {
	if strings.HasPrefix(key, "-") {
		return fmt.Errorf("key %q starts with -, which MariaDB cannot read", key)
	}

	if i := strings.IndexFunc(key, func(r rune) bool { return r < 0x20 || r == 0x7f }); i >= 0 {
		return fmt.Errorf(
			"key %q holds the control character %q, which MySQL and SQL Server reject in a path and MariaDB does not find",
			key,
			key[i],
		)
	}

	if i := strings.IndexAny(key, "<>&\u2028\u2029"); i >= 0 {
		return fmt.Errorf(
			"key %q holds %q, which encoding/json escapes and SQL Server and MariaDB then cannot find",
			key,
			[]rune(key[i:])[0],
		)
	}

	return nil
}

// antJSON is the package of ant.JSON, which this package cannot import.
const antJSON = "github.com/skudra-go/ant"

// jsonDocument returns the type of the value an ant.JSON[V] holds, and whether
// t is one.
func jsonDocument(t reflect.Type) (reflect.Type, bool) {
	if t.Kind() != reflect.Struct || t.PkgPath() != antJSON ||
		!strings.HasPrefix(t.Name(), "JSON[") || t.NumField() != 1 {
		return nil, false
	}

	v := t.Field(0)
	if v.Name != "V" || v.Offset != 0 {
		return nil, false
	}

	return v.Type, true
}

// jsonRange is a struct value inside a JSON column, at a fixed place in a
// probe: the column's V, or a struct a pointer in it points to, which the
// probe allocates so that &Users.Meta.V.Address.City works through a
// pointer. Resolved fields are kept, so that a condition on one allocates no
// new Field.
type jsonRange struct {
	column *Field
	keys   []string
	names  string // the Go path to the value, as Meta.V.Address
	typ    reflect.Type
	// indirect marks a column of type *ant.JSON[V], whose JSON value the
	// probe allocates, as it does a struct behind a pointer.
	indirect bool
	fields   sync.Map // jsonSlot -> jsonResolved
}

type jsonSlot struct {
	off uintptr
	typ reflect.Type
}

type jsonResolved struct {
	field *Field
	err   error
}

// newJSONRange returns the range of column's own value.
func newJSONRange(column *Field, v reflect.Type) *jsonRange {
	return &jsonRange{column: column, names: column.Name + ".V", typ: v}
}

// resolve returns the field at off inside the range, of type t.
func (j *jsonRange) resolve(off uintptr, t reflect.Type) (*Field, error) {
	key := jsonSlot{off, t}

	if got, ok := j.fields.Load(key); ok {
		r := got.(jsonResolved)

		return r.field, r.err
	}

	keys, names, err := jsonWalk(j.typ, off, t, j.keys, j.names)

	var f *Field

	if err == nil {
		f = j.field(keys, names, t)
	}

	got, _ := j.fields.LoadOrStore(key, jsonResolved{f, err})
	r := got.(jsonResolved)

	return r.field, r.err
}

// field is the Field of the value at keys, of type t.
func (j *jsonRange) field(keys []string, names string, t reflect.Type) *Field {
	nullable := true
	short := names[strings.LastIndexByte(names, '.')+1:]

	return &Field{
		// No column of the model's: a Field that is only read leaves every
		// list of columns alone, and index past them all says so.
		index:     math.MaxInt,
		Name:      names,
		Short:     short,
		JSON:      strings.Join(keys, "."),
		Column:    j.column.Column,
		Type:      t,
		Sensitive: j.column.Sensitive,
		Storage:   Storage{Nullable: &nullable},
		JSONPath: &JSONPath{
			Column:  j.column,
			Keys:    keys,
			As:      JSONTypeOf(t),
			OwnJSON: ownJSON(t),
		},
	}
}

// jsonColumn reports whether MySQL stores t as json: a json.RawMessage, a map
// with string keys, or a type whose ColumnType says so, as ant.JSON's does. It
// looks through what makes a column nullable.
func jsonColumn(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		if t = t.Elem(); t.Name() != "" && t.Kind() == reflect.Pointer {
			return false // a pointer type of its own may point to itself
		}
	}

	if t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null[") {
		f, _ := t.FieldByName("V")

		return jsonColumn(f.Type)
	}

	if typed, ok := reflect.New(t).Interface().(interface{ ColumnType(dialect string) string }); ok {
		return strings.EqualFold(typed.ColumnType("mysql"), "json")
	}

	return t == reflect.TypeFor[json.RawMessage]() ||
		t.Kind() == reflect.Map && t.Key().Kind() == reflect.String
}

// Bound returns v as it is to be bound to f. Maps and UUID slices carry their
// column types into binding (see containerParam). A json.RawMessage in a
// column whose type f names as binary is plain bytes there. SQL Server keeps one
// in text otherwise, as migrations declare it, and takes no text in a binary
// column. A nil slice is NULL, also one of a named type, which binding makes a
// slice of the basic type, and so an empty array.
func (f *Field) Bound(v any) any {
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Slice && rv.IsNil() &&
		rv.Type().Elem().Kind() != reflect.Uint8 {
		if _, stores := v.(driver.Valuer); !stores {
			return nil
		}
	}

	if f.Type != nil {
		switch f.Type.Kind() {
		case reflect.Map, reflect.Slice, reflect.Pointer:
			v = f.containerParam(v)
		}
	}

	if f.Storage.Type == "" {
		return v
	}

	var raw json.RawMessage

	switch v := v.(type) {
	case json.RawMessage:
		raw = v
	case *json.RawMessage:
		if v != nil {
			raw = *v
		}
	case sql.Null[json.RawMessage]:
		if v.Valid {
			raw = v.V
		}
	default:
		return v
	}

	declared := strings.ToLower(f.Storage.Type)

	for _, name := range []string{"binary", "blob", "bytea"} {
		if strings.Contains(declared, name) {
			return []byte(raw)
		}
	}

	return v
}

// IsDate reports whether f is declared a date, or an array of them: a day with
// no clock and no zone.
func (f *Field) IsDate() bool { return f.TimeType() == valuer.Date }

// TimeType returns what f is declared as, where that says how its times are bound.
func (f *Field) TimeType() valuer.TimeType {
	if f.Storage.Type == "" {
		return valuer.AnyTime
	}

	declared := strings.TrimSpace(f.Storage.Type)

	switch {
	case strings.EqualFold(declared, "date"), strings.EqualFold(declared, "date[]"):
		return valuer.Date
	case strings.EqualFold(declared, "datetime"):
		return valuer.DateTime
	}

	return valuer.AnyTime
}

// WithoutZone reports whether f is declared a timestamp, which keeps no zone on a
// database that has timestamptz too. Precision, as in timestamp(3), changes nothing.
func (f *Field) WithoutZone() bool {
	declared := strings.ToLower(strings.TrimSpace(f.Storage.Type))

	rest, ok := strings.CutPrefix(declared, "timestamp")
	if !ok {
		return false
	}

	rest = strings.TrimSpace(rest)

	if strings.HasPrefix(rest, "(") {
		_, rest, _ = strings.Cut(rest, ")")
	}

	rest = strings.Join(strings.Fields(rest), " ")

	return rest == "" || rest == "without time zone"
}

var (
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

// marshals reports whether t writes its own JSON, as a time or a uuid does, so
// its fields are not keys of the document.
func marshals(t reflect.Type) bool {
	p := reflect.PointerTo(t)

	return t.Implements(jsonMarshaler) || p.Implements(jsonMarshaler) ||
		t.Implements(textMarshaler) || p.Implements(textMarshaler)
}

// ownJSON reports whether t, or what it points to, writes its own JSON, other
// than a time, which is read as one.
func ownJSON(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t != timeType && marshals(t)
}

// JSONTypeOf is how a value of Go type t inside a JSON document is read and
// compared: a time as a time, a number as a number, a bool as a bool, a struct,
// map or slice as a document, and everything else, as a string, a []byte or a
// type that writes itself as JSON, as text.
func JSONTypeOf(t reflect.Type) qb.JSONType {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	switch {
	case t == timeType:
		return qb.JSONTime
	case marshals(t):
		return qb.JSONText
	}

	switch t.Kind() {
	case reflect.Bool:
		return qb.JSONBool
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint8, reflect.Uint16, reflect.Uint32:
		return qb.JSONInteger
	case reflect.Uint, reflect.Uint64, reflect.Uintptr:
		// Past the largest int64, which a cast to a signed integer
		// overflows or reads wrong.
		return qb.JSONUnsigned
	case reflect.Float32, reflect.Float64:
		return qb.JSONFloat
	case reflect.Struct, reflect.Map, reflect.Array:
		return qb.JSONDocument
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return qb.JSONText // base64
		}

		return qb.JSONDocument
	}

	return qb.JSONText
}

// descends reports whether the fields of struct type t are keys of the
// document.
func descends(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && t != timeType && !marshals(t)
}

// jsonMember is how encoding/json writes sf: its key, whether its fields are
// promoted into the parent as an untagged embedded struct's are, and whether
// it is written at all.
func jsonMember(sf reflect.StructField) (key string, promoted, written bool, err error) {
	t := sf.Type
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	switch {
	case sf.Anonymous && !sf.IsExported() && t.Kind() != reflect.Struct,
		!sf.Anonymous && !sf.IsExported(),
		sf.Tag.Get("json") == "-":
		return "", false, false, nil
	}

	name, _, _ := strings.Cut(sf.Tag.Get("json"), ",")

	switch {
	case name != "" && !validJSONName(name):
		// encoding/json has read such a name in more than one way: as the
		// field's own name, and up to the quote.
		return "", false, false, fmt.Errorf(
			"%s is tagged json:%q, a name with a character encoding/json reserves",
			sf.Name,
			name,
		)
	case name != "" && JSONKey(name) != nil:
		return "", false, false, fmt.Errorf(
			"%s is tagged json:%q: %w; rename the json tag",
			sf.Name,
			name,
			JSONKey(name),
		)
	case name != "":
		return name, false, true, nil
	case sf.Anonymous && t.Kind() == reflect.Struct:
		return "", true, true, nil
	}

	return sf.Name, false, true, nil
}

// validJSONName is encoding/json's isValidTag: letters, digits, and
// punctuation other than quotes and a backslash.
func validJSONName(s string) bool {
	if s == "" {
		return false
	}

	for _, c := range s {
		switch {
		case strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", c):
		case !unicode.IsLetter(c) && !unicode.IsDigit(c):
			return false
		}
	}

	return true
}

// stringOption reports whether sf is tagged ,string, which writes a number or a
// bool as a JSON string.
func stringOption(sf reflect.StructField) bool {
	_, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")

	for opt := range strings.SplitSeq(opts, ",") {
		if opt == "string" {
			return true
		}
	}

	return false
}

// jsonWalk finds the value at off inside a value of type t, of type want, and
// returns its keys and Go path, after those given.
func jsonWalk(
	t reflect.Type,
	off uintptr,
	want reflect.Type,
	keys []string,
	names string,
) ([]string, string, error) {
	if off == 0 && t == want {
		return keys, names, nil
	}

	if !descends(t) {
		return nil, "", fmt.Errorf(
			"%s is %s, and a value inside it has no key: read one with ant.JSONText",
			names,
			t,
		)
	}

	for sf := range t.Fields() {
		size := sf.Type.Size()
		if off < sf.Offset || off >= sf.Offset+size || size == 0 {
			continue
		}

		key, promoted, written, err := jsonMember(sf)

		name := names + "." + sf.Name

		switch {
		case err != nil:
			return nil, "", fmt.Errorf("%s.%w", names, err)
		case !written:
			return nil, "", fmt.Errorf(
				"%s is not in the JSON document: encoding/json leaves it out (json:\"-\" or unexported)",
				name,
			)
		case stringOption(sf) && JSONTypeOf(sf.Type) != qb.JSONDocument:
			return nil, "", fmt.Errorf(
				"%s is tagged json:\",string\", which stores it as text, not as its type",
				name,
			)
		case sf.Type.Kind() == reflect.Pointer && (off != sf.Offset || sf.Type != want):
			// The probe allocates the struct it points to, whose fields
			// resolve as a range of their own; this is the pointer itself.
			return nil, "", fmt.Errorf(
				"%s is a pointer the probe could not follow, as one to its own type is",
				name,
			)
		}

		next := keys

		if !promoted {
			next = append(append([]string(nil), keys...), key)
		}

		return jsonWalk(sf.Type, off-sf.Offset, want, next, name)
	}

	return nil, "", fmt.Errorf("no field of %s is at that place", names)
}

// jsonPointers allocates what the pointers to structs inside a JSON column's
// value point to, in a new probe at base, so that a field pointer can go
// through them, and returns a probe for each. A type that holds itself is
// followed jsonRecursion levels down, then left nil, so a recursive type ends.
func jsonPointers(model *Model, base unsafe.Pointer) []probe {
	var out []probe

	for _, f := range model.Fields {
		if f.json == nil {
			continue
		}

		at := unsafe.Add(base, f.Offset)
		t := f.json.typ

		if f.json.indirect {
			// *ant.JSON[V]: V is the only field of what the pointer points to.
			target := reflect.New(f.Type.Elem()).UnsafePointer()
			pinner.Pin(target)
			*(*unsafe.Pointer)(at) = target

			out = append(out, probe{
				ptr:   target,
				base:  uintptr(target),
				end:   uintptr(target) + f.Type.Elem().Size(),
				model: model,
				json:  f.json,
			})

			at = target
		}

		if t.Kind() == reflect.Pointer && descends(t.Elem()) {
			// ant.JSON[*T]: the value itself is behind a pointer.
			out = jsonFollow(out, model, f.json, at, t.Elem(), nil, f.json.names, nil)

			continue
		}

		out = jsonPointersIn(out, model, f.json, at, t, nil, f.json.names, []reflect.Type{t})
	}

	return out
}

// jsonFollow allocates the struct of type elem the pointer at slot points to,
// registers it as a probe of its own, and follows the pointers inside it.
func jsonFollow(
	out []probe,
	model *Model,
	root *jsonRange,
	slot unsafe.Pointer,
	elem reflect.Type,
	keys []string,
	names string,
	seen []reflect.Type,
) []probe {
	if elem.Size() == 0 || countType(seen, elem) >= jsonRecursion || len(out) >= jsonPointerLimit {
		return out
	}

	target := reflect.New(elem).UnsafePointer()
	pinner.Pin(target)
	*(*unsafe.Pointer)(slot) = target

	out = append(out, probe{
		ptr:   target,
		base:  uintptr(target),
		end:   uintptr(target) + elem.Size(),
		model: model,
		json: &jsonRange{
			column: root.column,
			keys:   keys,
			names:  names,
			typ:    elem,
		},
	})

	return jsonPointersIn(
		out,
		model,
		root,
		target,
		elem,
		keys,
		names,
		append(seen[:len(seen):len(seen)], elem),
	)
}

func jsonPointersIn(
	out []probe,
	model *Model,
	root *jsonRange,
	at unsafe.Pointer,
	t reflect.Type,
	keys []string,
	names string,
	seen []reflect.Type,
) []probe {
	if !descends(t) {
		return out
	}

	for sf := range t.Fields() {
		key, promoted, written, err := jsonMember(sf)
		if !written || err != nil {
			continue
		}

		next := keys

		if !promoted {
			next = append(append([]string(nil), keys...), key)
		}

		name := names + "." + sf.Name
		field := unsafe.Add(at, sf.Offset)

		switch {
		case descends(sf.Type):
			out = jsonPointersIn(out, model, root, field, sf.Type, next, name, seen)
		case sf.Type.Kind() == reflect.Pointer && descends(sf.Type.Elem()):
			out = jsonFollow(out, model, root, field, sf.Type.Elem(), next, name, seen)
		}
	}

	return out
}

// jsonRecursion is how many times a type may hold itself through pointers on
// the way down, as a Person's Boss is a Person, before the probe leaves the
// pointer nil; jsonPointerLimit caps what one probe allocates, for a type with
// many pointers to itself.
const (
	jsonRecursion    = 4
	jsonPointerLimit = 1024
)

// countType is how many times t is in list.
func countType(list []reflect.Type, t reflect.Type) int {
	n := 0

	for _, x := range list {
		if x == t {
			n++
		}
	}

	return n
}

// jsonIn resolves off inside one of model's JSON columns, of type t.
func (m *Model) jsonIn(off uintptr, t reflect.Type) (*Field, bool, error) {
	for _, f := range m.Fields {
		if f.json != nil && !f.json.indirect && off >= f.Offset && off < f.Offset+f.Type.Size() {
			field, err := f.json.resolve(off-f.Offset, t)

			return field, true, err
		}
	}

	return nil, false, nil
}
