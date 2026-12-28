package valuer

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
)

// NamedPostgresArray returns a scanner for a named string slice or a slice of
// named strings when a PostgreSQL array has no registered driver type.
func NamedPostgresArray(dest any) sql.Scanner {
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

	if t.Kind() != reflect.Slice || t.Elem().Kind() != reflect.String ||
		t == reflect.TypeFor[[]string]() {
		return nil
	}

	return &namedArrayDest{dst: v.Elem(), slice: t}
}

type namedArrayDest struct {
	dst   reflect.Value
	slice reflect.Type
}

func (d *namedArrayDest) Scan(src any) error {
	if src == nil {
		d.dst.SetZero()

		return nil
	}

	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("postgres: cannot scan %T into %s", src, d.slice)
	}

	if _, body, ok := strings.Cut(text, "]="); ok && strings.HasPrefix(text, "[") {
		text = body
	}

	items, err := parsePostgresArray(text, true)
	if err != nil {
		return err
	}

	out := reflect.MakeSlice(d.slice, len(items), len(items))

	for i, item := range items {
		value := out.Index(i)
		if scanner, ok := value.Addr().Interface().(sql.Scanner); ok {
			if err := scanner.Scan(item); err != nil {
				return err
			}
		} else {
			value.SetString(item)
		}
	}

	setStringArray(d.dst, out)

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
	return parsePostgresArray(text, false)
}

func parsePostgresArray(text string, flatten bool) ([]string, error) {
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
			return fmt.Errorf(
				"postgres: array %s has a NULL element, which an Array cannot hold",
				text,
			)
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
