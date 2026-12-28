package valuer

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
)

// NamedPostgresArray returns a decoder for a named string slice or a slice of
// named strings when a PostgreSQL array has no registered driver type.
func NamedPostgresArray(dest any) *ArrayDecoder {
	v := reflect.ValueOf(dest)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		return nil
	}

	t := v.Type()

	for range 64 {
		if t.Kind() != reflect.Pointer {
			break
		}

		if t.Implements(reflect.TypeFor[sql.Scanner]()) ||
			t.Implements(reflect.TypeFor[interface{ ScanIndex(int) any }]()) {
			return nil
		}

		t = t.Elem()
	}

	if t.Kind() != reflect.Slice || t == reflect.TypeFor[[]string]() ||
		t == reflect.TypeFor[[]*string]() {
		return nil
	}

	elem := t.Elem()
	if elem.Kind() == reflect.Pointer {
		elem = elem.Elem()
	}

	if elem.Kind() != reflect.String {
		return nil
	}

	return &ArrayDecoder{target: v.Type(), slice: t}
}

// ArrayDecoder decodes one PostgreSQL array column into matching destinations.
type ArrayDecoder struct {
	target reflect.Type
	slice  reflect.Type
}

func (d *ArrayDecoder) Matches(dest any) bool {
	return d != nil && reflect.TypeOf(dest) == d.target && !reflect.ValueOf(dest).IsNil()
}

func (d *ArrayDecoder) Decode(dest any, src any) error {
	dst := reflect.ValueOf(dest).Elem()

	if src == nil {
		dst.SetZero()

		return nil
	}

	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("postgres: cannot scan %T into %s", src, d.slice)
	}

	if _, body, ok := strings.Cut(text, "]="); ok && strings.HasPrefix(text, "[") {
		text = body
	}

	var nulls []int

	items, err := parsePostgresArray(text, &nulls)
	if err != nil {
		return err
	}

	out := reflect.MakeSlice(d.slice, len(items), len(items))

	for i, item := range items {
		value := out.Index(i)

		if len(nulls) > 0 && nulls[0] == i {
			if value.Kind() != reflect.Pointer {
				return fmt.Errorf("postgres: cannot scan NULL into %s", value.Type())
			}

			nulls = nulls[1:]

			continue
		}

		if value.Kind() == reflect.Pointer {
			value.Set(reflect.New(value.Type().Elem()))
			value = value.Elem()
		}

		if scanner, ok := value.Addr().Interface().(sql.Scanner); ok {
			if err := scanner.Scan(item); err != nil {
				return err
			}
		} else {
			value.SetString(item)
		}
	}

	setStringArray(dst, out)

	return nil
}

func setStringArray(dst, array reflect.Value) {
	if dst.Kind() == reflect.Pointer {
		ptr := reflect.New(dst.Type().Elem())
		setStringArray(ptr.Elem(), array)
		dst.Set(ptr)

		return
	}

	dst.Set(array)
}

// ParsePostgresArray splits a one-dimensional PostgreSQL array into strings,
// rejecting NULL elements.
func ParsePostgresArray(text string) ([]string, error) {
	return parsePostgresArray(text, nil)
}

func parsePostgresArray(text string, nulls *[]int) ([]string, error) {
	flatten := nulls != nil

	if len(text) < 2 || text[0] != '{' || text[len(text)-1] != '}' {
		return nil, fmt.Errorf("postgres: bad array %q", text)
	}

	body := text[1 : len(text)-1]
	if body == "" {
		return []string{}, nil
	}

	var (
		out     []string
		current strings.Builder
		quoted  bool
		quotes  bool
		depth   int
	)

	end := func() error {
		if !quotes && strings.EqualFold(current.String(), "NULL") {
			if nulls == nil {
				return fmt.Errorf(
					"postgres: array %s has a NULL element, which an Array cannot hold",
					text,
				)
			}

			*nulls = append(*nulls, len(out))
		}

		out = append(out, current.String())
		current.Reset()

		quotes = false

		return nil
	}

	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case c == '\\' && quoted && i+1 < len(body):
			i++
			current.WriteByte(body[i])
		case c == '"':
			quoted, quotes = !quoted, true
		case c == ',' && !quoted:
			if !flatten || current.Len() > 0 || quotes {
				if err := end(); err != nil {
					return nil, err
				}
			}
		case c == '{' && !quoted:
			if !flatten {
				return nil, fmt.Errorf("postgres: nested arrays are not supported: %q", text)
			}

			depth++
		case c == '}' && !quoted && flatten:
			depth--
		default:
			current.WriteByte(c)
		}
	}

	if depth != 0 {
		return nil, fmt.Errorf("postgres: bad array %q", text)
	}

	if err := end(); err != nil {
		return nil, err
	}

	return out, nil
}
