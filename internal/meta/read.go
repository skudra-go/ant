package meta

import (
	"bytes"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

// Dest returns what a row's column is scanned into for this field of the
// entity at entity: the field itself, or a Scanner that converts what
// database/sql cannot (see ReaderFor).
func (f *Field) Dest(entity unsafe.Pointer) any {
	if f.read != nil {
		return f.read(unsafe.Add(entity, f.Offset))
	}

	return f.Addr(entity)
}

// DriverOnly reports whether only the driver converts a column into this field,
// as pgx does netip.Addr or []string: database/sql would refuse it from the
// value a Scanner is given, so a column that may be NULL for want of a row has
// to be scanned into a pointer, not through a Scanner.
func (f *Field) DriverOnly() bool { return f.driverOnly }

// ReaderFor returns the function that makes the Scanner a value of type t at a
// pointer is read through, or nil when database/sql's own conversion is right
// for t. These are the types database/sql cannot fill from what a driver gives:
//
//   - time.Time and its nullable forms, from the text SQLite returns for an
//     aggregate of a time column, as well as from a driver's time.Time;
//   - time.Duration, *time.Duration and sql.Null[time.Duration], from the text of
//     a PostgreSQL interval, as well as from a count of nanoseconds;
//   - net.IP, *net.IP and sql.Null[net.IP], from the text of an inet or cidr, as
//     well as from its bytes;
//   - netip.Addr and netip.Prefix and their pointer and sql.Null forms, from
//     the text a text column holds, as well as from the value itself, so every
//     dialect reads them (#501);
//   - a named byte slice, such as json.RawMessage, a pointer to one and
//     sql.Null of one, from NULL, which leaves the slice nil as it does a
//     []byte, and from text, as SQL Server gives an nvarchar column;
//   - a float64, *float64 or sql.Null[float64], from the text of an interval, as
//     its nanoseconds, as AVG of an interval column gives one;
//   - a map with string keys, from JSON, its numbers in interfaces as
//     json.Number, as ant.JSON reads them;
//   - a named bool, a pointer to one and sql.Null of one, from the int64 MySQL,
//     MariaDB and SQLite return for a boolean column.
func ReaderFor(t reflect.Type) func(unsafe.Pointer) any {
	if read, ok := readers[t]; ok {
		return read
	}

	switch {
	case namedBytes(t):
		return func(p unsafe.Pointer) any { return &bytesDest{t: t, p: p} }
	case t.Kind() == reflect.Pointer && namedBytes(t.Elem()):
		return func(p unsafe.Pointer) any { return &bytesPointerDest{t: t.Elem(), p: p} }
	case nullOf(t, namedBytes):
		return func(p unsafe.Pointer) any { return &bytesNullDest{t: t.Field(0).Type, p: p} }
	case jsonMap(t):
		return func(p unsafe.Pointer) any { return &mapDest{t: t, p: p} }
	case namedBool(t):
		return func(p unsafe.Pointer) any { return (*bool)(p) }
	case t.Kind() == reflect.Pointer && namedBool(t.Elem()):
		return func(p unsafe.Pointer) any { return (**bool)(p) }
	case nullOf(t, namedBool):
		return func(p unsafe.Pointer) any { return (*sql.Null[bool])(p) }
	}

	return nil
}

// nullOf reports whether t is sql.Null of a type that held accepts. One of a
// named bool is laid out as an sql.Null[bool], and one of a named byte slice as
// an sql.Null[[]byte].
func nullOf(t reflect.Type, held func(reflect.Type) bool) bool {
	return t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null[") &&
		held(t.Field(0).Type)
}

// namedBool reports whether t is a named bool, such as type Active bool. It is
// laid out as a bool, so it is read as one: database/sql converts a bool from
// the int64 MySQL, MariaDB and SQLite return for a boolean column, but not a
// named bool. A type that scans itself does what it says.
func namedBool(t reflect.Type) bool {
	return t.Kind() == reflect.Bool && t != boolType &&
		!reflect.PointerTo(t).Implements(scannerType)
}

var readers = map[reflect.Type]func(unsafe.Pointer) any{
	reflect.TypeFor[time.Time](): func(p unsafe.Pointer) any {
		return (*timeDest)(p)
	},
	reflect.TypeFor[*time.Time](): func(p unsafe.Pointer) any {
		return (*timePointerDest)(p)
	},
	reflect.TypeFor[sql.Null[time.Time]](): func(p unsafe.Pointer) any {
		return (*timeNullDest)(p)
	},
	reflect.TypeFor[sql.Null[*time.Time]](): func(p unsafe.Pointer) any {
		return (*timeNullPointerDest)(p)
	},
	reflect.TypeFor[sql.Null[sql.Null[time.Time]]](): func(p unsafe.Pointer) any {
		return (*timeNullNullDest)(p)
	},
	reflect.TypeFor[sql.NullTime](): func(p unsafe.Pointer) any {
		return (*nullTimeDest)(p)
	},
	reflect.TypeFor[sql.Null[sql.NullTime]](): func(p unsafe.Pointer) any {
		return (*nullTimeNullDest)(p)
	},
	reflect.TypeFor[DeletedAt](): func(p unsafe.Pointer) any {
		return (*deletedAtDest)(p)
	},
	reflect.TypeFor[sql.Null[DeletedAt]](): func(p unsafe.Pointer) any {
		return (*deletedAtNullDest)(p)
	},
	reflect.TypeFor[time.Duration](): func(p unsafe.Pointer) any {
		return (*durationDest)(p)
	},
	reflect.TypeFor[*time.Duration](): func(p unsafe.Pointer) any {
		return (*durationPointerDest)(p)
	},
	reflect.TypeFor[sql.Null[time.Duration]](): func(p unsafe.Pointer) any {
		return (*durationNullDest)(p)
	},
	reflect.TypeFor[net.IP](): func(p unsafe.Pointer) any {
		return (*ipDest)(p)
	},
	reflect.TypeFor[*net.IP](): func(p unsafe.Pointer) any {
		return (*ipPointerDest)(p)
	},
	reflect.TypeFor[sql.Null[net.IP]](): func(p unsafe.Pointer) any {
		return (*ipNullDest)(p)
	},
	reflect.TypeFor[netip.Addr](): func(p unsafe.Pointer) any {
		return (*addrDest)(p)
	},
	reflect.TypeFor[*netip.Addr](): func(p unsafe.Pointer) any {
		return (*addrPointerDest)(p)
	},
	reflect.TypeFor[sql.Null[netip.Addr]](): func(p unsafe.Pointer) any {
		return (*addrNullDest)(p)
	},
	reflect.TypeFor[sql.Null[*netip.Addr]](): func(p unsafe.Pointer) any {
		return (*addrNullPointerDest)(p)
	},
	reflect.TypeFor[netip.Prefix](): func(p unsafe.Pointer) any {
		return (*prefixDest)(p)
	},
	reflect.TypeFor[*netip.Prefix](): func(p unsafe.Pointer) any {
		return (*prefixPointerDest)(p)
	},
	reflect.TypeFor[sql.Null[netip.Prefix]](): func(p unsafe.Pointer) any {
		return (*prefixNullDest)(p)
	},
	reflect.TypeFor[sql.Null[*netip.Prefix]](): func(p unsafe.Pointer) any {
		return (*prefixNullPointerDest)(p)
	},
	reflect.TypeFor[float64](): func(p unsafe.Pointer) any {
		return (*floatDest)(p)
	},
	reflect.TypeFor[*float64](): func(p unsafe.Pointer) any {
		return (*floatPointerDest)(p)
	},
	reflect.TypeFor[sql.Null[float64]](): func(p unsafe.Pointer) any {
		return (*floatNullDest)(p)
	},
}

var (
	boolType     = reflect.TypeFor[bool]()
	bytesType    = reflect.TypeFor[[]byte]()
	rawBytesType = reflect.TypeFor[sql.RawBytes]()
	addrType     = reflect.TypeFor[netip.Addr]()
	prefixType   = reflect.TypeFor[netip.Prefix]()
)

// namedBytes reports whether t is a named byte slice that database/sql fills
// with its own conversion, which refuses NULL. sql.RawBytes keeps its meaning,
// and a type that scans itself does what it says.
func namedBytes(t reflect.Type) bool {
	return t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 && t.Name() != "" &&
		t != bytesType && t != rawBytesType && !reflect.PointerTo(t).Implements(scannerType) &&
		readers[t] == nil
}

// convert is database/sql's conversion, for what a reader leaves to it, so that
// its errors say what they always said.
func convert(dest any, src any) error { return sql.ConvertAssign(driver.ScanContext{}, dest, src) }

// textOf returns the text in src, a driver's string or bytes.
func textOf(src any) (string, bool) {
	switch v := src.(type) {
	case string:
		return v, true
	case []byte:
		return string(v), true
	}

	return "", false
}

// SQLite's driver accepts these layouts for a column declared as a time. An
// aggregate has no declared type, so the same text reaches ant as a string.
// The first is time.Time.String, the driver's default when it binds a time.
var timeTextFormats = []string{
	"2006-01-02 15:04:05.999999999 -0700 MST",
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02T15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04",
	"2006-01-02T15:04",
	"2006-01-02",
}

// trimTimeMonotonic removes only a terminal monotonic reading in the exact
// form time.Time.String emits: " m=" then a sign and seconds with nine
// fractional digits. Any other m= text stays untouched and is rejected below.
func trimTimeMonotonic(text string) string {
	i := strings.LastIndex(text, " m=")
	if i < 0 {
		return text
	}

	suffix := text[i+3:]

	dot := strings.IndexByte(suffix, '.')
	if len(suffix) < 2 || (suffix[0] != '+' && suffix[0] != '-') ||
		dot < 2 || len(suffix)-dot-1 != 9 {
		return text
	}

	for j := 1; j < len(suffix); j++ {
		if j == dot {
			continue
		}

		if suffix[j] < '0' || suffix[j] > '9' {
			return text
		}
	}

	return text[:i]
}

// parseTimeText reads the text SQLite gives an aggregate. A non-text source,
// or text that matches none of the driver's layouts, is left to database/sql.
func parseTimeText(src any) (time.Time, bool) {
	text, ok := textOf(src)
	if !ok {
		return time.Time{}, false
	}

	text = trimTimeMonotonic(text)
	text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), "Z"))

	for _, layout := range timeTextFormats {
		value, err := time.Parse(layout, text)
		if err == nil {
			return value.UTC(), true
		}
	}

	return time.Time{}, false
}

// timeDest reads a time.Time without adding an allocation to database/sql's
// usual time.Time path; only text parsing needs ant's scanner.
type timeDest time.Time

// Scan implements sql.Scanner.
func (d *timeDest) Scan(src any) error {
	if value, ok := parseTimeText(src); ok {
		*d = timeDest(value)

		return nil
	}

	return convert((*time.Time)(d), src)
}

// ScanTime is Scan for a value that is a time already, which a reader that
// decodes one itself calls to keep it out of an interface.
func (d *timeDest) ScanTime(value time.Time) { *d = timeDest(value) }

type timePointerDest struct{ v *time.Time }

// ScanTime is timeDest's.
func (d *timePointerDest) ScanTime(value time.Time) { d.v = &value }

// Scan implements sql.Scanner.
func (d *timePointerDest) Scan(src any) error {
	if value, ok := parseTimeText(src); ok {
		d.v = new(time.Time)
		*d.v = value

		return nil
	}

	return convert((**time.Time)(unsafe.Pointer(d)), src)
}

type timeNullDest sql.Null[time.Time]

// Scan implements sql.Scanner.
func (d *timeNullDest) Scan(src any) error {
	if value, ok := parseTimeText(src); ok {
		d.V = value
		d.Valid = true

		return nil
	}

	return convert((*sql.Null[time.Time])(d), src)
}

// timeNullPointerDest is the wrapper a related aggregate uses around a
// *time.Time field.
type timeNullPointerDest sql.Null[*time.Time]

// Scan implements sql.Scanner.
func (d *timeNullPointerDest) Scan(src any) error {
	if value, ok := parseTimeText(src); ok {
		d.V = new(time.Time)
		*d.V = value
		d.Valid = true

		return nil
	}

	return convert((*sql.Null[*time.Time])(d), src)
}

// timeNullNullDest is the wrapper a related aggregate uses around an
// sql.Null[time.Time] field.
type timeNullNullDest sql.Null[sql.Null[time.Time]]

// Scan implements sql.Scanner.
func (d *timeNullNullDest) Scan(src any) error {
	if value, ok := parseTimeText(src); ok {
		d.V.V = value
		d.V.Valid = true
		d.Valid = true

		return nil
	}

	return convert((*sql.Null[sql.Null[time.Time]])(d), src)
}

type nullTimeDest sql.NullTime

// Scan implements sql.Scanner.
func (d *nullTimeDest) Scan(src any) error {
	if value, ok := parseTimeText(src); ok {
		d.Time = value
		d.Valid = true

		return nil
	}

	return convert((*sql.NullTime)(d), src)
}

// nullTimeNullDest is the scalar aggregate's nullable wrapper for NullTime.
type nullTimeNullDest sql.Null[sql.NullTime]

// Scan implements sql.Scanner.
func (d *nullTimeNullDest) Scan(src any) error {
	if value, ok := parseTimeText(src); ok {
		d.V.Time = value
		d.V.Valid = true
		d.Valid = true

		return nil
	}

	return convert((*sql.Null[sql.NullTime])(d), src)
}

type deletedAtDest DeletedAt

// Scan implements sql.Scanner.
func (d *deletedAtDest) Scan(src any) error {
	if value, ok := parseTimeText(src); ok {
		d.V = value
		d.Valid = true

		return nil
	}

	return convert((*DeletedAt)(d), src)
}

// deletedAtNullDest is the scalar aggregate's nullable wrapper for DeletedAt.
type deletedAtNullDest sql.Null[DeletedAt]

// Scan implements sql.Scanner.
func (d *deletedAtNullDest) Scan(src any) error {
	if value, ok := parseTimeText(src); ok {
		d.V.V = value
		d.V.Valid = true
		d.Valid = true

		return nil
	}

	return convert((*sql.Null[DeletedAt])(d), src)
}

// durationDest reads a time.Duration. A whole number is nanoseconds, as ant
// wrote a duration to an integer column, and other text is an interval.
type durationDest time.Duration

// Scan implements sql.Scanner.
func (d *durationDest) Scan(src any) error {
	text, ok := textOf(src)
	if !ok {
		return convert((*time.Duration)(d), src)
	}

	if _, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil {
		return convert((*time.Duration)(d), src)
	}

	out, err := ParseDuration(text)
	if err != nil {
		return err
	}

	*d = durationDest(out)

	return nil
}

type durationPointerDest struct{ v *time.Duration }

// Scan implements sql.Scanner.
func (d *durationPointerDest) Scan(src any) error {
	if src == nil {
		d.v = nil

		return nil
	}

	v := new(time.Duration)
	if err := (*durationDest)(v).Scan(src); err != nil {
		return err
	}

	d.v = v

	return nil
}

type durationNullDest sql.Null[time.Duration]

// Scan implements sql.Scanner.
func (d *durationNullDest) Scan(src any) error {
	if src == nil {
		*d = durationNullDest{}

		return nil
	}

	var v time.Duration
	if err := (*durationDest)(&v).Scan(src); err != nil {
		return err
	}

	*d = durationNullDest{V: v, Valid: true}

	return nil
}

// ipDest reads a net.IP: bytes as they are, as a bytea holds them, and text as
// an inet or cidr writes it, which must be a single address. NULL leaves it nil.
type ipDest net.IP

// Scan implements sql.Scanner.
func (d *ipDest) Scan(src any) error {
	text, ok := src.(string)

	switch {
	case src == nil:
		*d = nil

		return nil
	case !ok:
		return convert((*net.IP)(d), src)
	}

	addr, err := netip.ParseAddr(text)
	if err != nil {
		// A cidr writes its mask even when it covers every bit.
		prefix, err := netip.ParsePrefix(text)
		if err != nil || prefix.Bits() != prefix.Addr().BitLen() {
			return fmt.Errorf(
				"ant: %q is not one address, so a net.IP cannot hold it: read it into a netip.Prefix",
				text,
			)
		}

		addr = prefix.Addr()
	}

	*d = ipDest(addr.AsSlice())

	return nil
}

type ipPointerDest struct{ v *net.IP }

// Scan implements sql.Scanner.
func (d *ipPointerDest) Scan(src any) error {
	if src == nil {
		d.v = nil

		return nil
	}

	v := new(net.IP)
	if err := (*ipDest)(v).Scan(src); err != nil {
		return err
	}

	d.v = v

	return nil
}

type ipNullDest sql.Null[net.IP]

// Scan implements sql.Scanner.
func (d *ipNullDest) Scan(src any) error {
	if src == nil {
		*d = ipNullDest{}

		return nil
	}

	var v net.IP
	if err := (*ipDest)(&v).Scan(src); err != nil {
		return err
	}

	*d = ipNullDest{V: v, Valid: true}

	return nil
}

// addrDest reads a netip.Addr from the text a text column holds, as well as
// from an address a driver hands back itself. NULL is the zero address, as
// pgx writes it (#501).
type addrDest netip.Addr

// Scan implements sql.Scanner.
func (d *addrDest) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*d = addrDest{}

		return nil
	case netip.Addr:
		*d = addrDest(v)

		return nil
	}

	text, ok := textOf(src)
	if !ok {
		return convert((*netip.Addr)(d), src)
	}

	if addr, err := netip.ParseAddr(strings.TrimSpace(text)); err == nil {
		*d = addrDest(addr)

		return nil
	}

	if raw, isBytes := src.([]byte); isBytes && (len(raw) == 4 || len(raw) == 16) {
		if addr, ok := netip.AddrFromSlice(raw); ok {
			*d = addrDest(addr)

			return nil
		}
	}

	return fmt.Errorf(
		"ant: %q is not an address, so a netip.Addr cannot hold it: read it into a netip.Prefix",
		text,
	)
}

type addrPointerDest struct{ v *netip.Addr }

// Scan implements sql.Scanner.
func (d *addrPointerDest) Scan(src any) error {
	if src == nil {
		d.v = nil

		return nil
	}

	v := new(netip.Addr)
	if err := (*addrDest)(v).Scan(src); err != nil {
		return err
	}

	d.v = v

	return nil
}

type addrNullDest sql.Null[netip.Addr]

// Scan implements sql.Scanner.
func (d *addrNullDest) Scan(src any) error {
	if src == nil {
		*d = addrNullDest{}

		return nil
	}

	var v netip.Addr
	if err := (*addrDest)(&v).Scan(src); err != nil {
		return err
	}

	*d = addrNullDest{V: v, Valid: true}

	return nil
}

// addrNullPointerDest is the wrapper a related aggregate uses around a
// *netip.Addr field.
type addrNullPointerDest sql.Null[*netip.Addr]

// Scan implements sql.Scanner.
func (d *addrNullPointerDest) Scan(src any) error {
	if src == nil {
		*d = addrNullPointerDest{}

		return nil
	}

	v := new(netip.Addr)
	if err := (*addrDest)(v).Scan(src); err != nil {
		return err
	}

	*d = addrNullPointerDest{V: v, Valid: true}

	return nil
}

// prefixDest reads a netip.Prefix from the text a text column holds, as well
// as from a prefix a driver hands back itself. NULL is the zero prefix, as
// pgx writes it (#501).
type prefixDest netip.Prefix

// Scan implements sql.Scanner.
func (d *prefixDest) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*d = prefixDest{}

		return nil
	case netip.Prefix:
		*d = prefixDest(v)

		return nil
	}

	text, ok := textOf(src)
	if !ok {
		return convert((*netip.Prefix)(d), src)
	}

	prefix, err := netip.ParsePrefix(strings.TrimSpace(text))
	if err != nil {
		return fmt.Errorf(
			"ant: %q is not a prefix, an address with its mask such as 10.0.0.0/8, so a netip.Prefix cannot hold it",
			text,
		)
	}

	*d = prefixDest(prefix)

	return nil
}

type prefixPointerDest struct{ v *netip.Prefix }

// Scan implements sql.Scanner.
func (d *prefixPointerDest) Scan(src any) error {
	if src == nil {
		d.v = nil

		return nil
	}

	v := new(netip.Prefix)
	if err := (*prefixDest)(v).Scan(src); err != nil {
		return err
	}

	d.v = v

	return nil
}

type prefixNullDest sql.Null[netip.Prefix]

// Scan implements sql.Scanner.
func (d *prefixNullDest) Scan(src any) error {
	if src == nil {
		*d = prefixNullDest{}

		return nil
	}

	var v netip.Prefix
	if err := (*prefixDest)(&v).Scan(src); err != nil {
		return err
	}

	*d = prefixNullDest{V: v, Valid: true}

	return nil
}

// prefixNullPointerDest is the wrapper a related aggregate uses around a
// *netip.Prefix field.
type prefixNullPointerDest sql.Null[*netip.Prefix]

// Scan implements sql.Scanner.
func (d *prefixNullPointerDest) Scan(src any) error {
	if src == nil {
		*d = prefixNullPointerDest{}

		return nil
	}

	v := new(netip.Prefix)
	if err := (*prefixDest)(v).Scan(src); err != nil {
		return err
	}

	*d = prefixNullPointerDest{V: v, Valid: true}

	return nil
}

// bytesDest reads a named byte slice of type t at p: NULL as nil, text and
// bytes as a copy, and anything else as database/sql would.
type bytesDest struct {
	t reflect.Type
	p unsafe.Pointer
}

// Scan implements sql.Scanner.
func (d *bytesDest) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*(*[]byte)(d.p) = nil
	case []byte:
		*(*[]byte)(d.p) = bytes.Clone(v)
	case string:
		*(*[]byte)(d.p) = []byte(v)
	default:
		return convert(reflect.NewAt(d.t, d.p).Interface(), src)
	}

	return nil
}

// bytesPointerDest reads a pointer at p to a named byte slice of type t.
type bytesPointerDest struct {
	t reflect.Type
	p unsafe.Pointer
}

// Scan implements sql.Scanner.
func (d *bytesPointerDest) Scan(src any) error {
	if src == nil {
		*(*unsafe.Pointer)(d.p) = nil

		return nil
	}

	v := reflect.New(d.t)
	if err := (&bytesDest{t: d.t, p: v.UnsafePointer()}).Scan(src); err != nil {
		return err
	}

	*(*unsafe.Pointer)(d.p) = v.UnsafePointer()

	return nil
}

// bytesNullDest reads an sql.Null at p of a named byte slice of type t.
type bytesNullDest struct {
	t reflect.Type
	p unsafe.Pointer
}

// Scan implements sql.Scanner.
func (d *bytesNullDest) Scan(src any) error {
	dst := (*sql.Null[[]byte])(d.p)
	*dst = sql.Null[[]byte]{}

	if err := (&bytesDest{t: d.t, p: unsafe.Pointer(&dst.V)}).Scan(src); err != nil {
		return err
	}

	dst.Valid = src != nil

	return nil
}

// floatDest reads a float64, and an interval as its nanoseconds, as an average
// of a time.Duration is from an interval column. Text that is neither is
// database/sql's error.
type floatDest float64

// Scan implements sql.Scanner.
func (d *floatDest) Scan(src any) error {
	if text, ok := textOf(src); ok {
		if _, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err != nil {
			if out, err := ParseDuration(text); err == nil {
				*d = floatDest(out)

				return nil
			}
		}
	}

	return convert((*float64)(d), src)
}

type floatPointerDest struct{ v *float64 }

// Scan implements sql.Scanner.
func (d *floatPointerDest) Scan(src any) error {
	if src == nil {
		d.v = nil

		return nil
	}

	v := new(float64)
	if err := (*floatDest)(v).Scan(src); err != nil {
		return err
	}

	d.v = v

	return nil
}

type floatNullDest sql.Null[float64]

// Scan implements sql.Scanner.
func (d *floatNullDest) Scan(src any) error {
	if src == nil {
		*d = floatNullDest{}

		return nil
	}

	var v float64
	if err := (*floatDest)(&v).Scan(src); err != nil {
		return err
	}

	*d = floatNullDest{V: v, Valid: true}

	return nil
}

// jsonMap reports whether t is a map ant reads from JSON: string keys, and no
// conversion of its own.
func jsonMap(t reflect.Type) bool {
	return t.Kind() == reflect.Map && t.Key().Kind() == reflect.String &&
		!reflect.PointerTo(t).Implements(scannerType)
}

// mapDest reads a map of type t at p from JSON with UseNumber, so a large
// integer in an interface keeps its digits (decision 109). NULL is nil.
type mapDest struct {
	t reflect.Type
	p unsafe.Pointer
}

// Scan implements sql.Scanner.
func (d *mapDest) Scan(src any) error {
	v := reflect.NewAt(d.t, d.p)
	text, ok := textOf(src)

	switch {
	case src == nil:
		v.Elem().SetZero()

		return nil
	case !ok:
		return convert(v.Interface(), src)
	}

	fresh := reflect.New(d.t)
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()

	if err := decoder.Decode(fresh.Interface()); err != nil {
		return fmt.Errorf("ant: read %s from JSON: %w", d.t, err)
	}

	v.Elem().Set(fresh.Elem())

	return nil
}

// sqlConverts reports whether database/sql converts a driver's value into a t
// by itself, as it does what pgx's stdlib driver leaves to it: a Scanner, a
// scalar, bytes, a time, an interface, or a pointer to one of these.
// Plain reports whether database/sql alone writes the field, and whether it or
// ant's own readers read it: what a driver that converts nothing of its own,
// unlike pgx, takes and gives.
func (f *Field) Plain() (writes, reads bool) {
	return sqlWrites(f.Type) && sqlWrites(nullValue(f.Type)), !f.driverOnly
}

// NullList reports whether f is an sql.Null of a slice or a map that converts
// nothing of its own. No driver writes or reads one, not even pgx, which takes
// the slice or the map itself.
func (f *Field) NullList() bool {
	t := nullValue(f.Type)
	if t == f.Type || t.Implements(valuerType) || reflect.PointerTo(t).Implements(scannerType) {
		return false
	}

	return t.Kind() == reflect.Map ||
		t.Kind() == reflect.Slice && t.Elem().Kind() != reflect.Uint8
}

// nullValue returns the type an sql.Null holds, whose Value passes on whatever
// is in it, for a driver to refuse, or t if it is none.
func nullValue(t reflect.Type) reflect.Type {
	inner := t
	for inner.Kind() == reflect.Pointer {
		inner = inner.Elem()
	}

	if inner.PkgPath() != "database/sql" || !strings.HasPrefix(inner.Name(), "Null[") {
		return t
	}

	field, _ := inner.FieldByName("V")

	return field.Type
}

// sqlWrites reports whether database/sql passes a value of type t to any
// driver: a driver.Valuer, or a kind its default converter takes, behind any
// number of pointers.
func sqlWrites(t reflect.Type) bool {
	for range 64 {
		if t.Implements(valuerType) || reflect.PointerTo(t).Implements(valuerType) {
			return true
		}

		if t.Kind() != reflect.Pointer {
			break
		}

		t = t.Elem()
	}

	switch t.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64, reflect.String, reflect.Interface:
		return true
	case reflect.Slice:
		return t.Elem().Kind() == reflect.Uint8
	case reflect.Struct:
		// database/sql takes time.Time itself, not a type defined on it. A
		// netip value binds as its text where the dialect binds plain values
		// (dialect.boundValue), and pgx writes it itself where it does not.
		return t == timeType || t == addrType || t == prefixType
	}

	return false
}

func sqlConverts(t reflect.Type) bool {
	for range 64 {
		if reflect.PointerTo(t).Implements(scannerType) {
			return true
		}

		if t.Kind() != reflect.Pointer {
			break
		}

		t = t.Elem()
	}

	switch t.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64, reflect.String, reflect.Interface:
		return true
	case reflect.Slice:
		return t.Elem().Kind() == reflect.Uint8
	case reflect.Struct:
		return t.ConvertibleTo(timeType)
	}

	return false
}
