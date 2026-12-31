package ant

import (
	"bytes"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"reflect"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

// cursorText is a cursor before base64. Values are the ordering columns' values of
// a page's last row. A value is in the JSON of its Go type, or, where that JSON
// does not give the value back, in its database form, as a storedValue.
//
// A cursor from before Order was added is the array of values alone.
type cursorText struct {
	Order  string            `json:"order"`
	Values []json.RawMessage `json:"values"`
}

// orderSum returns a short sum of an ordering: its columns, their directions and
// where their NULLs go. The values of one ordering mark no place in another.
func orderSum(columns []sortColumn) string {
	sum := fnv.New32a()

	for _, c := range columns {
		fmt.Fprintf(sum, "%q %t %d,", c.field.Column, c.desc, c.nulls)
	}

	return fmt.Sprintf("%08x", sum.Sum32())
}

func encodeCursor(columns []sortColumn, entity unsafe.Pointer) (string, error) {
	values := make([]json.RawMessage, len(columns))

	for i, c := range columns {
		value := c.field.Value(entity)
		if c.nulls == qb.NullsDefault && value.Kind() == reflect.Pointer && value.IsNil() {
			return "", fmt.Errorf("%w: %s is NULL", ErrCursor, c.field.Short)
		}

		text, err := cursorValue(c.field, value.Interface())
		if err != nil {
			return "", err
		}

		values[i] = text
	}

	text, err := json.Marshal(cursorText{orderSum(columns), values})
	if err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(text), nil
}

func decodeCursor(cursor string, columns []sortColumn) ([]any, error) {
	text, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCursor, err)
	}

	var raw []json.RawMessage

	if bytes.HasPrefix(text, []byte("[")) {
		err = json.Unmarshal(text, &raw)
	} else {
		var parsed cursorText

		err = json.Unmarshal(text, &parsed)
		if err == nil && parsed.Order != orderSum(columns) {
			err = errors.New("it is from a query with another ordering")
		}

		raw = parsed.Values
	}

	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCursor, err)
	}

	if len(raw) != len(columns) {
		return nil, fmt.Errorf("%w: wrong number of values", ErrCursor)
	}

	values := make([]any, len(raw))

	for i, c := range columns {
		value, err := parseCursorValue(c.field, raw[i])
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrCursor, err)
		}

		values[i] = value
	}

	return values, nil
}

// cursorValue returns the text of a value of f in a cursor. A type with a
// database form may have no JSON form of its own: a struct of unexported fields is
// {} in JSON, and a cursor of that would start every page at the zero value.
func cursorValue(f *meta.Field, v any) (json.RawMessage, error) {
	text, err := json.Marshal(v)
	if err == nil {
		if back, err := parseCursorValue(f, text); err == nil && sameStored(f, v, back) {
			return text, nil
		}
	}

	stored, ok := storedForm(f, v)
	if !ok {
		if err != nil {
			return nil, err
		}

		return text, nil
	}

	for _, form := range storedForms(stored) {
		text, err := json.Marshal(form)
		if err != nil {
			return nil, err
		}

		if back, err := parseCursorValue(f, text); err == nil && sameStored(f, v, back) {
			return text, nil
		}
	}

	return nil, fmt.Errorf(
		"%w: %s is a %s, and neither its JSON nor its Scan gives back the value it stores",
		ErrCursor,
		f.Short,
		f.Type,
	)
}

// parseCursorValue returns the value of f that text holds.
func parseCursorValue(f *meta.Field, text json.RawMessage) (any, error) {
	value := reflect.New(f.Type)
	target := value

	if f.Type.Kind() == reflect.Pointer {
		target = reflect.New(f.Type.Elem())
	}

	if scanner, ok := target.Interface().(sql.Scanner); ok {
		var form storedValue

		if json.Unmarshal(text, &form) == nil && form.count() == 1 {
			if err := scanner.Scan(form.value()); err != nil {
				return nil, err
			}

			if target != value {
				value.Elem().Set(target)
			}

			return value.Elem().Interface(), nil
		}
	}

	if err := json.Unmarshal(text, value.Interface()); err != nil {
		return nil, err
	}

	return value.Elem().Interface(), nil
}

// storedForm returns the value the database is given for v, a value of f, if v's
// type says what that is.
func storedForm(f *meta.Field, v any) (driver.Value, bool) {
	stores := valuer.Through(reflect.ValueOf(f.Bound(v)))
	if stores == nil || isNull(v) {
		return nil, false
	}

	stored, err := driver.DefaultParameterConverter.ConvertValue(stores)

	return stored, err == nil && stored != nil
}

// sameStored reports whether two values of f are the same row value. Types that
// don't say what they store have only their JSON, which is taken as it is.
func sameStored(f *meta.Field, a, b any) bool {
	x, ok := storedForm(f, a)
	if !ok {
		return true
	}

	y, ok := storedForm(f, b)
	if !ok {
		return false
	}

	switch x := x.(type) {
	case []byte:
		y, ok := y.([]byte)

		return ok && bytes.Equal(x, y)
	case time.Time:
		y, ok := y.(time.Time)

		return ok && x.Equal(y)
	}

	return reflect.DeepEqual(x, y)
}

// storedValue is a value in its database form. One field is set, which says what
// the type's Scan is given.
type storedValue struct {
	Int   *int64     `json:"ant_int,omitempty"`
	Float *float64   `json:"ant_float,omitempty"`
	Bool  *bool      `json:"ant_bool,omitempty"`
	Text  *string    `json:"ant_text,omitempty"`
	Bytes *[]byte    `json:"ant_bytes,omitempty"`
	Time  *time.Time `json:"ant_time,omitempty"`
}

// storedForms returns the forms to try for a driver value: as it is, and text and
// bytes as each other, as drivers differ in which of the two they scan.
func storedForms(v driver.Value) []storedValue {
	switch v := v.(type) {
	case int64:
		return []storedValue{{Int: &v}}
	case float64:
		return []storedValue{{Float: &v}}
	case bool:
		return []storedValue{{Bool: &v}}
	case time.Time:
		return []storedValue{{Time: &v}}
	case string:
		raw := []byte(v)

		return []storedValue{{Text: &v}, {Bytes: &raw}}
	case []byte:
		text := string(v)

		return []storedValue{{Bytes: &v}, {Text: &text}}
	}

	return nil
}

func (s storedValue) count() int {
	n := 0

	for _, set := range []bool{
		s.Int != nil,
		s.Float != nil,
		s.Bool != nil,
		s.Text != nil,
		s.Bytes != nil,
		s.Time != nil,
	} {
		if set {
			n++
		}
	}

	return n
}

func (s storedValue) value() driver.Value {
	switch {
	case s.Int != nil:
		return *s.Int
	case s.Float != nil:
		return *s.Float
	case s.Bool != nil:
		return *s.Bool
	case s.Text != nil:
		return *s.Text
	case s.Bytes != nil:
		return *s.Bytes
	}

	return *s.Time
}
