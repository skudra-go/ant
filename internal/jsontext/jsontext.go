// Package jsontext checks a value before encoding/json writes it, and reads
// JSON back without losing digits.
package jsontext

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"
)

// ErrInvalidUTF8 is returned for text that encoding/json would change: it writes
// each byte of invalid UTF-8 as U+FFFD, without an error, so what is stored
// would not be what was written. A text column refuses such text too.
var ErrInvalidUTF8 = errors.New("ant: text that is not valid UTF-8 cannot be stored as JSON")

// maxDepth bounds the walk, as encoding/json bounds its own, so a value that
// holds itself is left to it to report.
const maxDepth = 1000

var (
	marshaler       = reflect.TypeFor[json.Marshaler]()
	textMarshaler   = reflect.TypeFor[encoding.TextMarshaler]()
	unmarshaler     = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
)

// Valid returns ErrInvalidUTF8 if v holds a string, or a map key, that is not
// valid UTF-8 where encoding/json would write it as text. A value that marshals
// itself writes what it writes, and a []byte goes as base64, so neither is
// looked into.
func Valid(v any) error {
	if !valid(reflect.ValueOf(v), 0) {
		return ErrInvalidUTF8
	}

	return nil
}

func valid(v reflect.Value, depth int) bool {
	if !v.IsValid() || depth > maxDepth {
		return true
	}

	p := planOf(v.Type())
	if p.textless {
		return true
	}

	switch v.Kind() {
	case reflect.String:
		return utf8.ValidString(v.String())
	case reflect.Pointer, reflect.Interface:
		return v.IsNil() || valid(v.Elem(), depth+1)
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if !valid(v.Index(i), depth+1) {
				return false
			}
		}
	case reflect.Map:
		for iter := v.MapRange(); iter.Next(); {
			if key := iter.Key(); key.Kind() == reflect.String && !utf8.ValidString(key.String()) {
				return false
			}

			if !valid(iter.Value(), depth+1) {
				return false
			}
		}
	case reflect.Struct:
		for _, i := range p.fields {
			if !valid(v.Field(i), depth+1) {
				return false
			}
		}
	}

	return true
}

// plan is what valid needs to know of a type, worked out once.
type plan struct {
	// textless is true of a type that writes itself, or whose own kind holds no
	// text: a number, a bool, or bytes, which go as base64.
	textless bool
	// fields are the indexes of a struct's fields that JSON writes, without those
	// that are textless.
	fields []int
}

var plans sync.Map // reflect.Type to *plan

func planOf(t reflect.Type) *plan {
	if p, ok := plans.Load(t); ok {
		return p.(*plan)
	}

	p := &plan{textless: textless(t)}

	if t.Kind() == reflect.Struct && !p.textless {
		for i := range t.NumField() {
			field := t.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")

			if !field.IsExported() && !field.Anonymous || name == "-" || textless(field.Type) {
				continue
			}

			p.fields = append(p.fields, i)
		}
	}

	plans.Store(t, p)

	return p
}

func textless(t reflect.Type) bool {
	if t.Implements(marshaler) || t.Implements(textMarshaler) {
		// An interface's own methods say nothing of a nil one, and nothing is
		// what it writes.
		return true
	}

	switch t.Kind() {
	case reflect.String,
		reflect.Pointer,
		reflect.Interface,
		reflect.Array,
		reflect.Map,
		reflect.Struct:
		return false
	case reflect.Slice:
		return t.Elem().Kind() == reflect.Uint8
	}

	return true
}

// Unmarshal is json.Unmarshal, except that a number decoded into an interface,
// as in a map[string]any, becomes a json.Number rather than a float64, which
// holds integers exactly only up to 2^53. A value written back from it then
// keeps every digit. It refuses what json.Unmarshal refuses, text after the
// value included.
func Unmarshal(data []byte, v any) error {
	// A Decoder has a buffer of its own for each value, and only a number in an
	// interface needs one.
	if t := reflect.TypeOf(v); t != nil && !readsInterface(t) {
		return json.Unmarshal(data, v)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	if err := decoder.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}

		return err
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errTrailing
	}

	return nil
}

var interfaceReaders sync.Map // reflect.Type to bool

// readsInterface reports whether JSON read into a t can put a number into an
// interface.
func readsInterface(t reflect.Type) bool {
	if reads, ok := interfaceReaders.Load(t); ok {
		return reads.(bool)
	}

	reads := holdsInterface(t, map[reflect.Type]bool{})
	interfaceReaders.Store(t, reads)

	return reads
}

func holdsInterface(t reflect.Type, seen map[reflect.Type]bool) bool {
	if seen[t] {
		return false
	}

	seen[t] = true

	pointer := t

	if t.Kind() != reflect.Pointer {
		pointer = reflect.PointerTo(t)
	}

	// UnmarshalJSONFrom is encoding/json/v2's, and is given the decoder's options.
	if _, ok := pointer.MethodByName("UnmarshalJSONFrom"); ok {
		return true
	}

	// A type that reads itself is given bytes, whoever calls it.
	if pointer.Implements(unmarshaler) || pointer.Implements(textUnmarshaler) {
		return false
	}

	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return holdsInterface(t.Elem(), seen)
	case reflect.Struct:
		for i := range t.NumField() {
			field := t.Field(i)
			if !field.IsExported() && !field.Anonymous {
				continue
			}

			if holdsInterface(field.Type, seen) {
				return true
			}
		}
	}

	return false
}

var errTrailing = errors.New("ant: JSON holds more after its value")
