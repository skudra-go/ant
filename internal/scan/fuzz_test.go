package scan_test

import (
	"database/sql"
	"database/sql/driver"
	"reflect"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/internal/scan"
)

type (
	level   int8
	label   string
	flag    bool
	payload []byte
)

// everyField has a field of each kind of type ant reads a column into.
type everyField struct {
	Int      int
	Int8     int8
	Int16    int16
	Int32    int32
	Int64    int64
	Uint     uint
	Uint8    uint8
	Uint16   uint16
	Uint32   uint32
	Uint64   uint64
	Float32  float32
	Float64  float64
	Text     string
	Bool     bool
	Bytes    []byte
	Time     time.Time
	Level    level
	Label    label
	Flag     flag
	Payload  payload
	Duration time.Duration
	PtrInt   *int16
	PtrText  *string
	PtrTime  *time.Time
	NullInt  sql.Null[int8]
	NullText sql.Null[string]
	NullTime sql.NullTime
}

// row is one row of one column, converted as database/sql converts it.
type row struct {
	column string
	value  driver.Value
}

func (r row) Columns() ([]string, error) { return []string{r.column}, nil }

func (r row) Scan(dest ...any) error {
	return sql.ConvertAssign(driver.ScanContext{}, dest[0], r.value)
}

// Any value a driver gives goes into a field whole, or is refused: it never
// panics, and a number or a text is never cut without an error. go test runs the
// seeds; go test -fuzz FuzzScan searches further.
func FuzzScan(f *testing.F) {
	columns := make([]string, 0, reflect.TypeFor[everyField]().NumField())

	for _, field := range reflect.VisibleFields(reflect.TypeFor[everyField]()) {
		columns = append(columns, snake(field.Name))
	}

	for _, text := range []string{
		"",
		"0",
		"-1",
		"128",
		"-129",
		"256",
		"65536",
		"4294967296",
		"18446744073709551615",
		"1.5",
		"1e3",
		"NaN",
		"true",
		"2026-01-02 03:04:05",
		"2026-01-02T03:04:05Z",
		"é",
		"\xff",
		"- 0",
		"1 day 02:03:04",
		"P1DT2H", // an interval, and what looks like one
	} {
		f.Add(int64(len(text)), 1.5, text)
	}

	for _, n := range []int64{0, 127, 128, 255, 256, -1, 1 << 31, 1 << 53, -1 << 63, 1<<63 - 1} {
		f.Add(n, float64(n), strconv.FormatInt(n, 10))
	}

	f.Fuzz(func(t *testing.T, n int64, x float64, text string) {
		for _, value := range []driver.Value{
			nil, n, x, text, []byte(text), n%2 == 0, time.Unix(n%(1<<33), n&0xffff),
		} {
			for i, column := range columns {
				read, err := scan.For(row{column, value}, reflect.TypeFor[everyField](), nil)
				if err != nil {
					t.Fatal(err)
				}

				var into everyField

				if read(unsafe.Pointer(&into)) != nil {
					continue
				}

				got := reflect.ValueOf(into).Field(i)

				if !kept(got, value) {
					t.Fatalf("%#v into %s gave %#v", value, column, got.Interface())
				}
			}
		}
	})
}

// kept reports whether got holds what value says, for the numbers and texts that
// a conversion could cut.
func kept(got reflect.Value, value driver.Value) bool {
	if valid := got; valid.Kind() == reflect.Struct && valid.FieldByName("V").IsValid() {
		if !valid.FieldByName("Valid").Bool() {
			return value == nil
		}

		got = valid.FieldByName("V")
	}

	if got.Kind() == reflect.Pointer {
		if got.IsNil() {
			return value == nil
		}

		got = got.Elem()
	}

	var text string

	switch v := value.(type) {
	case int64:
		text = strconv.FormatInt(v, 10)
	case string:
		text = v
	case []byte:
		text = string(v)
	case float64:
		if got.CanInt() || got.CanUint() {
			n, err := strconv.ParseFloat(reflectText(got), 64)

			return err == nil && n == v
		}

		return true
	default:
		return true
	}

	switch {
	case got.CanInt():
		// A duration can be text, as an interval is.
		if got.Type() == reflect.TypeFor[time.Duration]() {
			return true
		}

		n, err := strconv.ParseInt(text, 10, 64)

		return err == nil && n == got.Int()
	case got.CanUint():
		n, err := strconv.ParseUint(text, 10, 64)

		return err == nil && n == got.Uint()
	case got.Kind() == reflect.String:
		return got.String() == text
	case got.Kind() == reflect.Slice:
		return string(got.Bytes()) == text
	}

	return true
}

func reflectText(v reflect.Value) string {
	if v.CanInt() {
		return strconv.FormatInt(v.Int(), 10)
	}

	return strconv.FormatUint(v.Uint(), 10)
}

// snake names a field's column.
func snake(name string) string {
	var out []byte

	for i, c := range []byte(name) {
		if c >= 'A' && c <= 'Z' {
			if i > 0 {
				out = append(out, '_')
			}

			c += 'a' - 'A'
		}

		out = append(out, c)
	}

	return string(out)
}
