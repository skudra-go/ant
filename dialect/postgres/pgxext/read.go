package pgxext

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/valuer"
)

func init() {
	exec.RegisterReader(
		func(d driver.Driver) bool {
			_, ok := d.(*stdlib.Driver)

			return ok
		},
		read,
	)
}

// resultFormats are the formats pgx's database/sql driver asks for, so that each
// column arrives as it would there. Any other type comes as text.
var resultFormats = pgx.QueryResultFormatsByOID{
	pgtype.BoolOID:        pgtype.BinaryFormatCode,
	pgtype.ByteaOID:       pgtype.BinaryFormatCode,
	pgtype.CIDOID:         pgtype.BinaryFormatCode,
	pgtype.DateOID:        pgtype.BinaryFormatCode,
	pgtype.Float4OID:      pgtype.BinaryFormatCode,
	pgtype.Float8OID:      pgtype.BinaryFormatCode,
	pgtype.Int2OID:        pgtype.BinaryFormatCode,
	pgtype.Int4OID:        pgtype.BinaryFormatCode,
	pgtype.Int8OID:        pgtype.BinaryFormatCode,
	pgtype.OIDOID:         pgtype.BinaryFormatCode,
	pgtype.TimestampOID:   pgtype.BinaryFormatCode,
	pgtype.TimestamptzOID: pgtype.BinaryFormatCode,
	pgtype.XIDOID:         pgtype.BinaryFormatCode,
}

// read implements exec.Reader. It runs the query inside one call of conn.Raw,
// which keeps everything else off the connection, a transaction's rollback
// included, and copies the rows as they came. They are decoded once the caller
// scans them, when it is known into what.
func read(
	ctx context.Context,
	conn *sql.Conn,
	inTx bool,
	release func() error,
	query string,
	args []any,
) (exec.Rows, bool, error) {
	// database/sql takes the name off these.
	for _, arg := range args {
		if _, ok := arg.(sql.NamedArg); ok {
			return nil, false, nil
		}
	}

	var (
		out    *rows
		ran    bool
		failed error
	)

	err := conn.Raw(func(raw any) error {
		std, ok := raw.(*stdlib.Conn)
		if !ok || std.Conn().IsClosed() {
			return nil
		}

		c := std.Conn()

		// The transaction is over, as when its context ended while the statement
		// was on its way here. Run now, the query would be outside it.
		if inTx && c.PgConn().TxStatus() == 'I' {
			return nil
		}

		out, failed = collect(ctx, c, query, args)
		ran = !pgconn.SafeToRetry(failed)

		return nil
	})

	switch {
	case err != nil || !ran:
		return nil, false, nil
	case failed != nil:
		return nil, true, failed
	}

	out.conn, out.release = conn, release

	return out, true, nil
}

// collect runs the query and copies its rows. An error before the first row is
// the query's, and a later one is kept for Err, as in database/sql.
func collect(ctx context.Context, c *pgx.Conn, query string, args []any) (*rows, error) {
	all := make([]any, 1+len(args))
	all[0] = resultFormats
	copy(all[1:], args)

	from, err := c.Query(ctx, query, all...)
	if err != nil {
		return nil, err
	}
	defer from.Close()

	more := from.Next()

	if err := from.Err(); err != nil {
		return nil, err
	}

	r := &rows{answered: time.Now()}

	// pgx uses the descriptions again for the next query, so they are copied.
	described := from.FieldDescriptions()
	r.columns = make([]column, len(described))

	for i, d := range described {
		r.columns[i] = column{
			name:   d.Name,
			oid:    d.DataTypeOID,
			format: d.Format,
			text:   isText(d.DataTypeOID, d.Format),
			own:    decodesTime(c.TypeMap(), d.DataTypeOID),
		}
	}

	if !more {
		return r, nil
	}

	r.pooled = buffers.Get().(*[]byte)
	data := (*r.pooled)[:0]

	for ; more; more = from.Next() {
		for _, value := range from.RawValues() {
			if value == nil {
				data = binary.NativeEndian.AppendUint32(data, null)

				continue
			}

			data = binary.NativeEndian.AppendUint32(data, uint32(len(value)))
			data = append(data, value...)
		}

		r.left++
	}

	*r.pooled = data
	r.data = data
	r.late = from.Err()

	return r, nil
}

// decodesTime reports whether a timestamp column can be decoded here: a program
// can give pgx's codec a location to read timestamps in, which is then its work.
func decodesTime(m *pgtype.Map, oid uint32) bool {
	if oid != pgtype.TimestampOID && oid != pgtype.TimestamptzOID {
		return false
	}

	known, ok := m.TypeForOID(oid)
	if !ok {
		return false
	}

	switch codec := known.Codec.(type) {
	case *pgtype.TimestampCodec:
		return codec.ScanLocation == nil
	case *pgtype.TimestamptzCodec:
		return codec.ScanLocation == nil
	}

	return false
}

// null is the length of a NULL. PostgreSQL's values are at most 1 GB.
const null = math.MaxUint32

// buffers holds the bytes of results already read. One that grew past
// maxPooled goes to the garbage collector, so a big read does not stay in memory.
var buffers = sync.Pool{New: func() any { return new([]byte) }}

const maxPooled = 1 << 20

type column struct {
	array  *valuer.ArrayDecoder
	name   string
	oid    uint32
	format int16
	text   bool // the driver gives a string
	own    bool // a timestamp decoded here
}

// rows is a whole result, as it came from the server. It implements exec.Rows
// with what *sql.Rows does on pgx's driver: each destination gets the same value,
// or the same error.
type rows struct {
	columns  []column
	data     []byte // the rows not yet read: each value's length, then its bytes
	pooled   *[]byte
	left     int
	values   [][]byte // the current row
	current  bool
	closed   bool
	late     error // an error that came after the first row
	ended    bool
	answered time.Time
	conn     *sql.Conn
	release  func() error
}

// AnsweredAt returns when the first row, or the end of an empty result, came.
func (r *rows) AnsweredAt() time.Time { return r.answered }

var errClosed = errors.New("sql: Rows are closed")

func (r *rows) Next() bool {
	if r.closed {
		return false
	}

	if r.left == 0 {
		r.ended = true
		_ = r.Close()

		return false
	}

	if r.values == nil {
		r.values = make([][]byte, len(r.columns))
	}

	r.left--
	r.current = true

	for i := range r.values {
		n := binary.NativeEndian.Uint32(r.data)
		r.data = r.data[4:]

		if n == null {
			r.values[i] = nil

			continue
		}

		r.values[i], r.data = r.data[:n:n], r.data[n:]
	}

	return true
}

// Err returns the error the rows ended with, once they have been read.
func (r *rows) Err() error {
	if r.ended || r.closed {
		return r.late
	}

	return nil
}

// Close gives the connection back, and the buffer, which no scanned value uses.
func (r *rows) Close() error {
	if r.closed {
		return nil
	}

	r.closed = true
	r.values, r.data = nil, nil

	if r.pooled != nil && cap(*r.pooled) <= maxPooled {
		buffers.Put(r.pooled)
	}

	r.pooled = nil

	var err error

	if r.release != nil {
		err = r.release()
	}

	// Reading to the end reports the error through Err, and closing before it
	// through Close.
	if r.late != nil && !r.ended {
		return r.late
	}

	return err
}

func (r *rows) Columns() ([]string, error) {
	if r.closed {
		return nil, r.closedError()
	}

	names := make([]string, len(r.columns))

	for i := range r.columns {
		names[i] = r.columns[i].name
	}

	return names, nil
}

// ColumnTypes is not used on PostgreSQL: ant asks only SQL Server for them, and
// an *sql.ColumnType can be made by database/sql alone.
func (r *rows) ColumnTypes() ([]*sql.ColumnType, error) {
	return nil, errors.New("ant: pgxext's rows have no column types")
}

func (r *rows) closedError() error {
	if r.late != nil {
		return r.late
	}

	return errClosed
}

func (r *rows) Scan(dest ...any) error {
	switch {
	case r.closed:
		return r.closedError()
	case !r.current:
		return errors.New("sql: Scan called without calling Next")
	case len(dest) != len(r.columns):
		return fmt.Errorf(
			"sql: expected %d destination arguments in Scan, not %d",
			len(r.columns),
			len(dest),
		)
	}

	for i, d := range dest {
		c := &r.columns[i]

		if c.scan(r.values[i], d) {
			continue
		}

		if err := r.convert(c, r.values[i], d); err != nil {
			return fmt.Errorf("sql: Scan error on column index %d, name %q: %w", i, c.name, err)
		}
	}

	return nil
}

// scan sets dest without putting the value in an interface, for the types most
// columns are, and reports whether it did. It must do only what convert would.
func (c *column) scan(src []byte, dest any) bool {
	if outer, ok := dest.(outerColumn); ok {
		dst, seen := outer.Outer()

		switch {
		case src == nil:
			return true
		case !c.scan(src, dst):
			return false
		}

		*seen = true

		return true
	}

	if src == nil {
		return setNil(dest)
	}

	switch d := dest.(type) {
	case *string:
		return c.string(src, d)
	case **string:
		return alloc(d, func(v *string) bool { return c.string(src, v) })
	case *int64:
		return c.int64(src, d)
	case **int64:
		return alloc(d, func(v *int64) bool { return c.int64(src, v) })
	case *int:
		return integer(c, src, d)
	case **int:
		return alloc(d, func(v *int) bool { return integer(c, src, v) })
	case *int32:
		return integer(c, src, d)
	case **int32:
		return alloc(d, func(v *int32) bool { return integer(c, src, v) })
	case *int16:
		return integer(c, src, d)
	case *bool:
		return c.bool(src, d)
	case **bool:
		return alloc(d, func(v *bool) bool { return c.bool(src, v) })
	case *float64:
		return c.float64(src, d)
	case **float64:
		return alloc(d, func(v *float64) bool { return c.float64(src, v) })
	case *[]byte:
		if d == nil || !c.text && !c.bytes() {
			return false
		}

		*d = bytes.Clone(src)

		return true
	case *time.Time:
		value, ok := c.time(src)
		if !ok || d == nil {
			return false
		}

		*d = value

		return true
	case timeScanner:
		value, ok := c.time(src)
		if ok {
			d.ScanTime(value)
		}

		return ok
	}

	return false
}

// timeScanner is what ant reads a time.Time or *time.Time field through.
type timeScanner interface{ ScanTime(value time.Time) }

// outerColumn is what ant reads a column of an outer join through, which leaves
// dst alone when the column is NULL and sets seen when it is not.
type outerColumn interface{ Outer() (dst any, seen *bool) }

func setNil(dest any) bool {
	switch d := dest.(type) {
	case **string:
		return clearPointer(d)
	case **int64:
		return clearPointer(d)
	case **int:
		return clearPointer(d)
	case **int32:
		return clearPointer(d)
	case **bool:
		return clearPointer(d)
	case **float64:
		return clearPointer(d)
	case **time.Time:
		return clearPointer(d)
	}

	return false
}

func clearPointer[T any](d **T) bool {
	if d == nil {
		return false
	}

	*d = nil

	return true
}

func alloc[T any](d **T, set func(*T) bool) bool {
	if d == nil {
		return false
	}

	v := new(T)
	if !set(v) {
		return false
	}

	*d = v

	return true
}

// isText reports whether the driver gives a column as a string: one of any type
// it has no Go type for, such as a numeric or a uuid, as well as text.
func isText(oid uint32, format int16) bool {
	if format != pgtype.TextFormatCode {
		return false
	}

	switch oid {
	case pgtype.JSONOID, pgtype.JSONBOID, pgtype.XMLOID:
		return false
	}

	_, binary := resultFormats[oid]

	return !binary
}

// bytes reports whether the driver gives the column as the bytes it came as.
func (c *column) bytes() bool {
	switch c.oid {
	case pgtype.JSONOID, pgtype.JSONBOID, pgtype.XMLOID:
		return c.format == pgtype.TextFormatCode
	case pgtype.ByteaOID:
		return c.format == pgtype.BinaryFormatCode
	}

	return false
}

func (c *column) string(src []byte, d *string) bool {
	if d == nil || !c.text && !c.bytes() {
		return false
	}

	*d = string(src)

	return true
}

// integer64 returns the value of an integer column.
func (c *column) integer64(src []byte) (int64, bool) {
	if c.format != pgtype.BinaryFormatCode {
		return 0, false
	}

	switch {
	case c.oid == pgtype.Int8OID && len(src) == 8:
		return int64(binary.BigEndian.Uint64(src)), true
	case c.oid == pgtype.Int4OID && len(src) == 4:
		return int64(int32(binary.BigEndian.Uint32(src))), true
	case c.oid == pgtype.Int2OID && len(src) == 2:
		return int64(int16(binary.BigEndian.Uint16(src))), true
	}

	return 0, false
}

func (c *column) int64(src []byte, d *int64) bool {
	value, ok := c.integer64(src)
	if !ok || d == nil {
		return false
	}

	*d = value

	return true
}

// integer sets a narrower integer. A value that does not fit is left to convert,
// which refuses it.
func integer[T int | int32 | int16](c *column, src []byte, d *T) bool {
	value, ok := c.integer64(src)
	if !ok || d == nil || int64(T(value)) != value {
		return false
	}

	*d = T(value)

	return true
}

func (c *column) bool(src []byte, d *bool) bool {
	if d == nil || c.oid != pgtype.BoolOID ||
		c.format != pgtype.BinaryFormatCode || len(src) != 1 {
		return false
	}

	*d = src[0] == 1

	return true
}

func (c *column) float64(src []byte, d *float64) bool {
	if d == nil || c.format != pgtype.BinaryFormatCode {
		return false
	}

	switch {
	case c.oid == pgtype.Float8OID && len(src) == 8:
		*d = math.Float64frombits(binary.BigEndian.Uint64(src))
	case c.oid == pgtype.Float4OID && len(src) == 4:
		*d = float64(math.Float32frombits(binary.BigEndian.Uint32(src)))
	default:
		return false
	}

	return true
}

const (
	// epoch is 2000-01-01, which PostgreSQL counts microseconds from, in Unix
	// seconds.
	epoch = 946_684_800
	// farthest is about 1900 years in microseconds. Infinity and a time pgx might
	// refuse are farther from 2000, and are left to it.
	farthest = 1900 * 365 * 24 * 3600 * 1_000_000
)

func (c *column) time(src []byte) (time.Time, bool) {
	if !c.own || c.format != pgtype.BinaryFormatCode || len(src) != 8 {
		return time.Time{}, false
	}

	since := int64(binary.BigEndian.Uint64(src))
	if since < -farthest || since > farthest {
		return time.Time{}, false
	}

	value := time.Unix(epoch+since/1_000_000, since%1_000_000*1_000)

	if c.oid == pgtype.TimestampOID {
		value = value.UTC()
	}

	return value, true
}

// convert sets dest as pgx's database/sql driver does: a type database/sql knows
// from the driver.Value of the column, and any other, such as a []string, with
// pgx's own plan. Neither dest's Scan method nor a conversion runs while the
// connection is locked.
func (r *rows) convert(c *column, src []byte, dest any) error {
	if dest == nil {
		return errors.New("destination not a pointer")
	}

	v := reflect.ValueOf(dest)
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return errors.New("destination pointer is nil")
	}

	if !scansValue(v.Type()) {
		if c.array.Matches(dest) {
			return decodeArray(c.array, dest, src)
		}

		var decoder *valuer.ArrayDecoder

		err := r.locked(func(m *pgtype.Map) error {
			if c.format == pgtype.TextFormatCode && needsArrayDecoder(m, c.oid, dest) {
				decoder = valuer.NamedPostgresArray(dest)
				if decoder != nil {
					return nil
				}
			}

			return m.Scan(c.oid, c.format, src, dest)
		})
		if err != nil || decoder == nil {
			return err
		}

		c.array = decoder

		return decodeArray(decoder, dest, src)
	}

	value, err := r.value(c, src)
	if err != nil {
		return err
	}

	return sql.ConvertAssign(driver.ScanContext{}, dest, value)
}

func decodeArray(decoder *valuer.ArrayDecoder, dest any, src []byte) error {
	if src == nil {
		return decoder.Decode(dest, nil)
	}

	return decoder.Decode(dest, string(src))
}

func needsArrayDecoder(m *pgtype.Map, oid uint32, dest any) bool {
	if _, known := m.TypeForOID(oid); known {
		return false
	}

	for range 64 {
		if _, ok := dest.(pgtype.TextScanner); ok {
			return false
		}

		if _, registered := m.TypeForValue(dest); registered {
			return false
		}

		t := reflect.TypeOf(dest)
		if t.Kind() != reflect.Pointer || t.Elem().Kind() != reflect.Pointer {
			return true
		}

		dest = reflect.Zero(t.Elem()).Interface()
	}

	return false
}

// locked runs use with the connection's type map, which its other users change.
func (r *rows) locked(use func(*pgtype.Map) error) error {
	var failed error

	err := r.conn.Raw(func(raw any) error {
		failed = use(raw.(*stdlib.Conn).Conn().TypeMap())

		return nil
	})
	if err != nil {
		return err
	}

	return failed
}

// value returns what pgx's driver gives database/sql for the column.
func (r *rows) value(c *column, src []byte) (driver.Value, error) {
	if src == nil {
		return nil, nil
	}

	if c.text {
		return string(src), nil
	}

	if c.bytes() {
		return bytes.Clone(src), nil
	}

	if n, ok := c.integer64(src); ok {
		return n, nil
	}

	if t, ok := c.time(src); ok {
		return t, nil
	}

	var (
		b bool
		f float64
	)

	if c.bool(src, &b) {
		return b, nil
	}

	if c.float64(src, &f) {
		return f, nil
	}

	var value driver.Value

	err := r.locked(func(m *pgtype.Map) error {
		var err error

		value, err = decode(m, c, src)

		return err
	})

	return value, err
}

// decode is value for what is left: a date, an object id, a time out of the
// ordinary, or a column that came as text, as in the simple protocol.
func decode(m *pgtype.Map, c *column, src []byte) (driver.Value, error) {
	switch c.oid {
	case pgtype.BoolOID:
		return plain[bool](m, c, src)
	case pgtype.ByteaOID:
		return plain[[]byte](m, c, src)
	case pgtype.Float8OID:
		return plain[float64](m, c, src)
	case pgtype.Float4OID:
		var v float32

		err := m.Scan(c.oid, c.format, src, &v)

		return float64(v), err
	case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID:
		return plain[int64](m, c, src)
	case pgtype.CIDOID, pgtype.OIDOID, pgtype.XIDOID:
		return valued[pgtype.Uint32](m, c, src)
	case pgtype.DateOID:
		return valued[pgtype.Date](m, c, src)
	case pgtype.TimestampOID:
		return valued[pgtype.Timestamp](m, c, src)
	case pgtype.TimestamptzOID:
		return valued[pgtype.Timestamptz](m, c, src)
	}

	return nil, errors.New("ant: unexpected format " + strconv.Itoa(int(c.format)))
}

func plain[T any](m *pgtype.Map, c *column, src []byte) (driver.Value, error) {
	var v T

	if err := m.Scan(c.oid, c.format, src, &v); err != nil {
		return nil, err
	}

	return v, nil
}

func valued[T driver.Valuer](m *pgtype.Map, c *column, src []byte) (driver.Value, error) {
	var v T

	if err := m.Scan(c.oid, c.format, src, &v); err != nil {
		return nil, err
	}

	return v.Value()
}

var scansValues sync.Map // reflect.Type -> bool

// scansValue reports whether pgx's driver leaves a destination of type t to
// database/sql: an sql.Scanner, or a scalar, a []byte, a time or an interface,
// under any name and behind any number of pointers.
func scansValue(t reflect.Type) bool {
	if known, ok := scansValues.Load(t); ok {
		return known.(bool)
	}

	scans := findScansValue(t)
	scansValues.Store(t, scans)

	return scans
}

func findScansValue(t reflect.Type) bool {
	var named []reflect.Type

	for {
		if t.Implements(reflect.TypeFor[sql.Scanner]()) {
			return true
		}

		if t.Implements(reflect.TypeFor[pgtype.ArraySetter]()) ||
			t.Implements(reflect.TypeFor[pgtype.BytesScanner]()) {
			return false
		}

		if t.Kind() != reflect.Pointer {
			break
		}

		// A named pointer type can point to itself.
		if t.Name() != "" {
			if slices.Contains(named, t) {
				return false
			}

			named = append(named, t)
		}

		t = t.Elem()
	}

	switch t.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64, reflect.String, reflect.Interface:
		return true
	case reflect.Slice:
		return t.Elem().Kind() == reflect.Uint8
	case reflect.Struct:
		return t.ConvertibleTo(reflect.TypeFor[time.Time]())
	}

	return false
}
