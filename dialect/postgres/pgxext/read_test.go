package pgxext

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/pgfake"
)

type (
	level  int
	status string
	stamp  time.Time
	raw    []byte
)

// shout is a Scanner that keeps what it was given.
type shout struct{ got any }

func (s *shout) Scan(src any) error {
	if src == "refused" {
		return errors.New("shout: refused")
	}

	s.got = src

	return nil
}

func column1(oid uint32, values ...any) *pgfake.Result {
	r := &pgfake.Result{Columns: []pgfake.Column{{Name: "c", OID: oid}}}

	for _, v := range values {
		r.Rows = append(r.Rows, []any{v})
	}

	return r
}

var parityColumns = map[string]*pgfake.Result{
	"int2": column1(pgtype.Int2OID, int16(-7), int16(math.MaxInt16), nil),
	"int4": column1(pgtype.Int4OID, int32(-7), int32(math.MinInt32), int32(200), nil),
	"int8": column1(
		pgtype.Int8OID,
		int64(0),
		int64(1),
		int64(-7),
		int64(math.MaxInt64),
		int64(math.MinInt64),
		nil,
	),
	"bool": column1(pgtype.BoolOID, true, false, nil),
	"float4": column1(
		pgtype.Float4OID,
		float32(0.1),
		float32(3),
		float32(math.Inf(1)),
		nil,
	),
	"float8": column1(
		pgtype.Float8OID,
		0.1,
		3.0,
		math.Inf(-1),
		math.MaxFloat64,
		nil,
	),
	"text":    column1(pgtype.TextOID, "", "ā b", "12", "refused", "true", "2026-01-02", nil),
	"varchar": column1(pgtype.VarcharOID, "x", "", nil),
	"bpchar":  column1(pgtype.BPCharOID, "x  ", nil),
	"numeric": column1(pgtype.NumericOID, "12.50", "7", nil),
	"uuid":    column1(pgtype.UUIDOID, "0190f2a4-0000-7000-8000-000000000001", nil),
	"json":    column1(pgtype.JSONOID, json.RawMessage(`{"a": 1}`), json.RawMessage(`3`), nil),
	"jsonb":   column1(pgtype.JSONBOID, json.RawMessage(`{"a":1}`), json.RawMessage(`null`), nil),
	"bytea":   column1(pgtype.ByteaOID, []byte{}, []byte{0, 1, 255}, []byte("12"), nil),
	"date": column1(
		pgtype.DateOID,
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		pgtype.Date{InfinityModifier: pgtype.Infinity, Valid: true},
		nil,
	),
	"timestamp": column1(
		pgtype.TimestampOID,
		time.Date(2026, 1, 2, 3, 4, 5, 678901000, time.UTC),
		time.Date(1969, 12, 31, 23, 59, 59, 999999000, time.UTC),
		time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC),
		pgtype.Timestamp{InfinityModifier: pgtype.NegativeInfinity, Valid: true},
		nil,
	),
	"timestamptz": column1(
		pgtype.TimestamptzOID,
		time.Date(2026, 1, 2, 3, 4, 5, 678901000, time.UTC),
		time.Date(1999, 12, 31, 23, 59, 59, 1000, time.UTC),
		time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(12026, 1, 1, 0, 0, 0, 0, time.UTC),
		pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true},
		nil,
	),
	"time":     column1(pgtype.TimeOID, "03:04:05", nil),
	"interval": column1(pgtype.IntervalOID, "1 day 02:00:00", nil),
	"inet":     column1(pgtype.InetOID, netip.MustParsePrefix("10.0.0.1/32"), nil),
	"oid":      column1(pgtype.OIDOID, uint32(math.MaxUint32), nil),
	"text[]":   column1(pgtype.TextArrayOID, []string{"a", "b,c"}, []string{}, nil),
	"int8[]":   column1(pgtype.Int8ArrayOID, []int64{1, -2}, nil),
	"unknown":  column1(99_999, "enum", "", nil),
}

func dests() []reflect.Type {
	types := []reflect.Type{
		reflect.TypeFor[string](),
		reflect.TypeFor[int](),
		reflect.TypeFor[int8](),
		reflect.TypeFor[int16](),
		reflect.TypeFor[int32](),
		reflect.TypeFor[int64](),
		reflect.TypeFor[uint](),
		reflect.TypeFor[uint8](),
		reflect.TypeFor[uint32](),
		reflect.TypeFor[uint64](),
		reflect.TypeFor[bool](),
		reflect.TypeFor[float32](),
		reflect.TypeFor[float64](),
		reflect.TypeFor[[]byte](),
		reflect.TypeFor[time.Time](),
		reflect.TypeFor[level](),
		reflect.TypeFor[status](),
		reflect.TypeFor[stamp](),
		reflect.TypeFor[raw](),
		reflect.TypeFor[json.RawMessage](),
		reflect.TypeFor[any](),
		reflect.TypeFor[shout](),
		reflect.TypeFor[sql.NullString](),
		reflect.TypeFor[sql.Null[int64]](),
		reflect.TypeFor[sql.Null[time.Time]](),
		reflect.TypeFor[uuid.UUID](),
		reflect.TypeFor[netip.Addr](),
		reflect.TypeFor[netip.Prefix](),
		reflect.TypeFor[[]string](),
		reflect.TypeFor[[]int64](),
		reflect.TypeFor[map[string]any](),
		reflect.TypeFor[pgtype.Numeric](),
		reflect.TypeFor[pgtype.Range[pgtype.Int8]](),
		reflect.TypeFor[struct{ A int }](),
	}

	for _, t := range types {
		types = append(types, reflect.PointerTo(t))
	}

	return append(types, reflect.TypeFor[**string](), reflect.TypeFor[**int64]())
}

// outer is a column of an outer join, as ant reads one.
type outer struct {
	dst  any
	seen *bool
}

func (o *outer) Outer() (dst any, seen *bool) { return o.dst, o.seen }

func (o *outer) Scan(src any) error {
	if src == nil {
		return nil
	}

	*o.seen = true

	return sql.ConvertAssign(driver.ScanContext{}, o.dst, src)
}

// outerOutcome is outcome for a column of an outer join, which NULL leaves as it
// was.
func outerOutcome(rows exec.Rows, t reflect.Type) []string {
	defer rows.Close()

	var out []string

	for rows.Next() {
		v := reflect.New(t)
		seen := false
		err := rows.Scan(&outer{dst: v.Interface(), seen: &seen})
		out = append(out, fmt.Sprint(describe(v.Elem(), err), " seen: ", seen))
	}

	return append(out, fmt.Sprint("end: ", rows.Err(), rows.Close()))
}

// outcome reads every row into a new value of t, and describes what it got.
func outcome(rows exec.Rows, t reflect.Type) []string {
	defer rows.Close()

	var out []string

	for rows.Next() {
		v := reflect.New(t)
		err := rows.Scan(v.Interface())
		out = append(out, describe(v.Elem(), err))

		// pgx reads NULL into a struct it has no plan for as an error or as the
		// zero value, at random: it plans by walking a map.
		if t.Kind() == reflect.Struct && !scansValue(reflect.PointerTo(t)) &&
			(v.Elem().IsZero() || strings.Contains(out[len(out)-1], "scan NULL")) {
			out[len(out)-1] = "NULL into a struct"
		}
	}

	return append(out, fmt.Sprint("end: ", rows.Err(), rows.Close()))
}

func describe(v reflect.Value, err error) string {
	if err != nil {
		return "error: " + err.Error()
	}

	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return "nil " + v.Type().String()
		}

		v = v.Elem()
	}

	return fmt.Sprintf("%#v", v.Interface())
}

// Whatever a column is read into, a query on pgx itself gives the value, or the
// error, that database/sql gives.
func TestReadsWhatDatabaseSQLReads(t *testing.T) {
	server := &pgfake.Server{
		Answer: func(query string) *pgfake.Result {
			return parityColumns[query]
		},
	}

	modes := map[string]pgx.QueryExecMode{
		"prepared": pgx.QueryExecModeCacheStatement,
		"simple":   pgx.QueryExecModeSimpleProtocol,
	}

	for mode, m := range modes {
		pool := server.Open(t, func(c *pgx.ConnConfig) { c.DefaultQueryExecMode = m })
		native := exec.DB(pool)

		for name := range parityColumns {
			t.Run(mode+"/"+name, func(t *testing.T) {
				reads := []func(exec.Rows, reflect.Type) []string{outcome, outerOutcome}

				for _, dest := range dests() {
					for _, read := range reads {
						want, err := pool.QueryContext(t.Context(), name)
						require.NoError(t, err)

						expected := read(want, dest)

						got, err := native.QueryContext(t.Context(), name)
						require.NoError(t, err)
						require.IsType(t, &rows{}, got)
						require.Equal(t, expected, read(got, dest), "%s", dest)
					}
				}
			})
		}
	}
}

// A location that the program gives pgx's codec is the one its times are read in.
func TestReadsTimesAsTheProgramsCodecDoes(t *testing.T) {
	server := &pgfake.Server{
		Answer: func(query string) *pgfake.Result {
			return parityColumns[query]
		},
	}

	pool := server.Open(t)
	native := exec.DB(pool)

	pool.SetMaxOpenConns(1)

	conn, err := pool.Conn(t.Context())
	require.NoError(t, err)

	r := &rows{conn: conn}

	require.NoError(t, r.locked(func(m *pgtype.Map) error {
		zone := time.FixedZone("there", 3*3600)

		m.RegisterType(&pgtype.Type{
			Name:  "timestamp",
			OID:   pgtype.TimestampOID,
			Codec: &pgtype.TimestampCodec{ScanLocation: zone},
		})

		m.RegisterType(&pgtype.Type{
			Name:  "timestamptz",
			OID:   pgtype.TimestamptzOID,
			Codec: &pgtype.TimestamptzCodec{ScanLocation: zone},
		})

		return nil
	}))

	require.NoError(t, conn.Close())

	for _, name := range []string{"timestamp", "timestamptz"} {
		want, err := pool.QueryContext(t.Context(), name)
		require.NoError(t, err)

		expected := outcome(want, reflect.TypeFor[time.Time]())
		require.Contains(t, expected[0], "there")

		got, err := native.QueryContext(t.Context(), name)
		require.NoError(t, err)
		require.Equal(t, expected, outcome(got, reflect.TypeFor[time.Time]()))
	}
}

func TestReadErrors(t *testing.T) {
	failure := &pgproto3.ErrorResponse{
		Severity: "ERROR",
		Code:     "22012",
		Message:  "division by zero",
	}

	late := column1(pgtype.Int8OID, int64(1))
	late.Err = failure

	server := &pgfake.Server{
		Answer: func(query string) *pgfake.Result {
			switch query {
			case "early":
				return &pgfake.Result{Columns: late.Columns, Err: failure}
			case "late":
				return late
			case "none":
				return &pgfake.Result{Columns: late.Columns}
			}

			return nil
		},
	}

	pool := server.Open(t)
	pool.SetMaxOpenConns(1)

	native := exec.DB(pool)
	ctx := t.Context()

	_, err := native.QueryContext(ctx, "early")

	var pgErr *pgconn.PgError

	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "22012", pgErr.Code)

	// Read to the end, the error is Err's, and closed before it, Close's.
	for _, toEnd := range []bool{true, false} {
		var messages []string

		for _, e := range []exec.Executor{native, sqlOnly{pool}} {
			rows, err := e.QueryContext(ctx, "late")
			require.NoError(t, err)
			require.True(t, rows.Next())
			require.NoError(t, rows.Err())

			for toEnd && rows.Next() {
			}

			messages = append(messages, fmt.Sprint(rows.Close(), "; ", rows.Err() != nil))
		}

		require.Equal(t, messages[1], messages[0], "to the end: %v", toEnd)
	}

	rows, err := native.QueryContext(ctx, "none")
	require.NoError(t, err)
	require.ErrorContains(t, rows.Scan(new(int64)), "without calling Next")

	columns, err := rows.Columns()
	require.NoError(t, err)
	require.Equal(t, []string{"c"}, columns)
	require.False(t, rows.Next())
	require.NoError(t, rows.Err())
	require.ErrorContains(t, rows.Scan(new(int64)), "Rows are closed")

	_, err = rows.Columns()
	require.ErrorContains(t, err, "Rows are closed")

	// Every one of them gave the only connection back.
	require.Zero(t, pool.Stats().InUse)

	ended, cancel := context.WithCancel(ctx)
	cancel()

	_, err = native.QueryContext(ended, "none")
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, pool.Stats().InUse)

	require.NoError(t, pool.Close())

	_, err = native.QueryContext(ctx, "none")
	require.ErrorContains(t, err, "database is closed")
}

// sqlOnly is the pool with no Reader.
type sqlOnly struct{ db *sql.DB }

func (s sqlOnly) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return s.db.ExecContext(ctx, query, args...)
}

func (s sqlOnly) QueryContext(ctx context.Context, query string, args ...any) (exec.Rows, error) {
	return s.db.QueryContext(ctx, query, args...)
}

// Connections the server closed while they were idle are replaced, as in
// database/sql, and the query runs once.
func TestReadsOnANewConnectionWhenTheOldOneIsGone(t *testing.T) {
	server := &pgfake.Server{
		Answer: func(query string) *pgfake.Result {
			return parityColumns[query]
		},
	}

	native := exec.DB(server.Open(t))

	for range 5 {
		rows, err := native.QueryContext(t.Context(), "int8")
		require.NoError(t, err)
		require.NoError(t, rows.Close())

		server.Drop()
		time.Sleep(10 * time.Millisecond)
		server.Log()
	}

	rows, err := native.QueryContext(t.Context(), "int8")
	require.NoError(t, err)
	require.NoError(t, rows.Close())
	require.Equal(t, []string{"int8"}, server.Log())
}

// A query in a transaction that has ended is not run on its connection, where it
// would be outside the transaction.
func TestDoesNotReadOutsideAnEndedTransaction(t *testing.T) {
	server := &pgfake.Server{
		Answer: func(query string) *pgfake.Result {
			return parityColumns[query]
		},
	}

	pool := server.Open(t)

	conn, err := pool.Conn(t.Context())
	require.NoError(t, err)

	defer conn.Close()

	tx, err := conn.BeginTx(t.Context(), nil)
	require.NoError(t, err)

	reader := exec.ReaderOf(pool)

	rows, ok, err := reader.InTx(t.Context(), conn, "int8", nil)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, rows.Close())

	_, ok, _ = reader.InTx(exec.Streaming(t.Context()), conn, "int8", nil)
	require.False(t, ok, "Each reads through database/sql")

	require.NoError(t, tx.Rollback())
	server.Log()

	_, ok, err = reader.InTx(t.Context(), conn, "int8", nil)
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, server.Log())
}

// What was scanned stays as it was when its buffer is used for another result.
func TestScannedValuesOutliveTheirRows(t *testing.T) {
	first, second := strings.Repeat("a", 100), strings.Repeat("b", 100)

	server := &pgfake.Server{
		Answer: func(query string) *pgfake.Result {
			return &pgfake.Result{
				Columns: []pgfake.Column{
					{Name: "t", OID: pgtype.TextOID},
					{Name: "j", OID: pgtype.JSONOID},
					{Name: "b", OID: pgtype.ByteaOID},
					{Name: "s", OID: pgtype.JSONOID},
					{Name: "a", OID: pgtype.ByteaOID},
				},
				Rows: [][]any{{
					query,
					json.RawMessage(query),
					[]byte(query),
					json.RawMessage(query),
					[]byte(query),
				}},
			}
		},
	}

	native := exec.DB(server.Open(t))

	read := func(query string) (s string, j, b []byte, kept shout, a any) {
		rows, err := native.QueryContext(t.Context(), query)
		require.NoError(t, err)

		defer rows.Close()

		require.True(t, rows.Next())
		require.NoError(t, rows.Scan(&s, &j, &b, &kept, &a))

		return s, j, b, kept, a
	}

	s, j, b, kept, a := read(first)

	for range 10 {
		read(second)
	}

	require.Equal(t, first, s)
	require.Equal(t, first, string(j))
	require.Equal(t, first, string(b))
	require.Equal(t, first, string(kept.got.([]byte)))
	require.Equal(t, first, string(a.([]byte)))
}
