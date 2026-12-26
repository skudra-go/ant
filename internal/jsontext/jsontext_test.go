package jsontext

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"
	"time"
)

type upper string

func (u upper) MarshalText() ([]byte, error) { return []byte("x"), nil }

type doc struct {
	Name   string
	Hidden string `json:"-"`
	secret string
	Raw    []byte
	Inner  *doc
	Any    any
	Text   upper
}

func TestValid(t *testing.T) {
	bad := "a\xffb"

	for name, tt := range map[string]struct {
		v     any
		valid bool
	}{
		"nil":                  {nil, true},
		"text":                 {"日本 ok", true},
		"invalid text":         {bad, false},
		"a map key":            {map[string]int{bad: 1}, false},
		"a map value":          {map[string]any{"k": []any{"ok", bad}}, false},
		"a struct field":       {doc{Name: bad}, false},
		"a field json leaves":  {doc{Hidden: bad}, true},
		"an unexported field":  {doc{secret: bad}, true},
		"bytes, as base64":     {doc{Raw: []byte(bad)}, true},
		"behind a pointer":     {doc{Inner: &doc{Name: bad}}, false},
		"inside an any":        {doc{Any: map[string]any{"x": bad}}, false},
		"a type that marshals": {doc{Text: upper(bad)}, true},
		"a raw message":        {json.RawMessage(`"ok"`), true},
		"an array of text":     {[2]string{"ok", bad}, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := Valid(tt.v)
			if tt.valid != (err == nil) || err != nil && !errors.Is(err, ErrInvalidUTF8) {
				t.Errorf("Valid = %v, want valid %v", err, tt.valid)
			}
		})
	}

	self := map[string]any{}
	self["me"] = self

	if err := Valid(self); err != nil {
		t.Errorf("a value that holds itself is left to encoding/json: %v", err)
	}
}

type (
	textish  interface{ MarshalText() ([]byte, error) }
	embedded struct{ Name string }

	// tree refers to itself, with no interface in it, and forest to one that has.
	tree struct {
		Name string
		Kids []tree
		Up   *tree
	}

	forest struct {
		Trees map[string]*forest
		Extra any
	}

	// own reads itself, and what it holds is its own business.
	own struct{ Any any }

	fields struct {
		embedded
		Text  textish
		Texts []textish
		Lists [][]string
		Keys  map[string]int
		When  time.Time
		Func  func() `json:"-"`
	}
)

func (o *own) UnmarshalJSON(data []byte) error { return json.Unmarshal(data, &o.Any) }

// What Valid keeps of a type gives the same answer for each value of it, and
// leaves out no field that holds text.
func TestValidOfEachField(t *testing.T) {
	bad := "a\xffb"

	for name, tt := range map[string]struct {
		v     fields
		valid bool
	}{
		"empty":             {fields{}, true},
		"an embedded field": {fields{embedded: embedded{Name: bad}}, false},
		"an interface":      {fields{Text: upper(bad), Texts: []textish{upper(bad)}}, true},
		"text two deep":     {fields{Lists: [][]string{{"ok"}, {"ok", bad}}}, false},
		"a map's key":       {fields{Keys: map[string]int{bad: 1}}, false},
		"all of it valid": {
			fields{
				embedded: embedded{Name: "ok"},
				Lists:    [][]string{{"ok"}},
				Keys:     map[string]int{"ok": 1},
				When:     time.Now(),
			},
			true,
		},
	} {
		for range 2 {
			if err := Valid(tt.v); tt.valid != (err == nil) {
				t.Errorf("%s: Valid = %v, want valid %v", name, err, tt.valid)
			}

			if err := Valid(&tt.v); tt.valid != (err == nil) {
				t.Errorf("%s, by pointer: Valid = %v, want valid %v", name, err, tt.valid)
			}
		}
	}
}

// byDecoder reads data as Unmarshal says it does, with a Decoder for every type.
func byDecoder(data []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	if err := decoder.Decode(v); err != nil {
		return err
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errTrailing
	}

	return nil
}

// Unmarshal takes a shorter way for a type that holds no interface, and gives the
// same value and refuses the same text as the longer one.
func TestUnmarshalIsTheSameEitherWay(t *testing.T) {
	const big = "9007199254740993" // 2^53 + 1, which a float64 can't hold

	types := map[string]reflect.Type{
		"int64":            reflect.TypeFor[int64](),
		"a string":         reflect.TypeFor[string](),
		"a struct":         reflect.TypeFor[embedded](),
		"a pointer":        reflect.TypeFor[*embedded](),
		"a list":           reflect.TypeFor[[]int64](),
		"an array":         reflect.TypeFor[[2]int64](),
		"a map":            reflect.TypeFor[map[string]int64](),
		"any":              reflect.TypeFor[any](),
		"a map of any":     reflect.TypeFor[map[string]any](),
		"a list of any":    reflect.TypeFor[[]any](),
		"any in a struct":  reflect.TypeFor[doc](),
		"any in a list":    reflect.TypeFor[[]doc](),
		"any in a pointer": reflect.TypeFor[**doc](),
		"any in an array":  reflect.TypeFor[[1]map[string]doc](),
		"recursive":        reflect.TypeFor[tree](),
		"recursive, any":   reflect.TypeFor[forest](),
		"reads itself":     reflect.TypeFor[own](),
		"raw":              reflect.TypeFor[json.RawMessage](),
		"json.Number":      reflect.TypeFor[json.Number](),
		"a time":           reflect.TypeFor[time.Time](),
	}

	texts := []string{
		``,
		` `,
		`null`,
		`1`,
		big,
		`1.5`,
		`"a"`,
		`"2026-12-25T10:00:00Z"`,
		`true`,
		`[1, 2]`,
		`[` + big + `]`,
		`{}`,
		`{"a":` + big + `}`,
		`{"Name":"a","Any":` + big + `}`,
		`[{"Any":[` + big + `]}]`,
		`{"Name":"a","Kids":[{"Name":"b","Up":{"Name":"c"}}]}`,
		`{"Trees":{"a":{"Extra":` + big + `}},"Extra":{"b":` + big + `}}`,
		`1 2`,
		`{} x`,
		`{}{}`,
		`{`,
		`[1,`,
		`nul`,
		" {} \n",
	}

	for name, typ := range types {
		for _, text := range texts {
			got, want := reflect.New(typ), reflect.New(typ)

			err := Unmarshal([]byte(text), got.Interface())

			if wanted := byDecoder(
				[]byte(text),
				want.Interface(),
			); (err == nil) != (wanted == nil) {
				t.Errorf("%s from %q: error %v, want %v", name, text, err, wanted)

				continue
			} else if wanted != nil {
				continue
			}

			if !reflect.DeepEqual(got.Interface(), want.Interface()) {
				t.Errorf("%s from %q: got %#v, want %#v", name, text, got.Elem(), want.Elem())
			}
		}
	}

	// The types that need the longer way take it.
	for name, needs := range map[string]bool{
		"a struct":         false,
		"recursive":        false,
		"reads itself":     false,
		"a map":            false,
		"any":              true,
		"any in a pointer": true,
		"any in an array":  true,
		"recursive, any":   true,
	} {
		if got := readsInterface(reflect.PointerTo(types[name])); got != needs {
			t.Errorf("%s: readsInterface = %v, want %v", name, got, needs)
		}
	}
}
