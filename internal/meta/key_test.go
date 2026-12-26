package meta

import (
	"database/sql"
	"math"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
)

type wideKeyed struct {
	ID   uint64
	Name string
}

type uintKeyed struct {
	ID uint
}

// A key that fits an int64 is one, whatever integer holds it, so an int64 and a
// uint64 that hold the same number are the same key. A uint past math.MaxInt64
// is its uint64: as an int64 it wrapped to a negative number, which KeyOf gave
// to foreign keys and to conflicts' errors (#206).
func TestUnsignedKeys(t *testing.T) {
	big := uint64(math.MaxInt64) + 7

	for _, c := range []struct {
		value any
		want  any
	}{
		{uint64(7), int64(7)},
		{uint(7), int64(7)},
		{uint32(math.MaxUint32), int64(math.MaxUint32)},
		{uint64(math.MaxInt64), int64(math.MaxInt64)},
		{big, big},
		{uint64(math.MaxUint64), uint64(math.MaxUint64)},
		{uint(math.MaxUint64), uint64(math.MaxUint64)},
		{&big, big},
	} {
		got, ok := (&Field{}).KeyValue(c.value)
		require.True(t, ok)
		require.Equal(t, c.want, got, "%T %v", c.value, c.value)
	}

	model := Of[wideKeyed]()

	for _, c := range []struct {
		id   uint64
		want any
		fast bool
	}{
		{7, int64(7), true},
		{big, big, false},
	} {
		entity := &wideKeyed{ID: c.id}

		key, ok := model.KeyOf(unsafe.Pointer(entity))
		require.True(t, ok)
		require.Equal(t, c.want, key)

		n, ok, fast := model.IntKey(unsafe.Pointer(entity))
		require.Equal(t, c.fast, fast, "IntKey answers only for a key that fits")

		if fast {
			require.True(t, ok)
			require.Equal(t, c.want, n)
		}
	}

	key, ok := Of[uintKeyed]().KeyOf(unsafe.Pointer(&uintKeyed{ID: math.MaxUint64}))
	require.True(t, ok)
	require.Equal(t, uint64(math.MaxUint64), key)
}

// The key of a column declared date is the day a time shows, whatever holds it, so
// a day made in one zone finds a row that was read back in UTC (#765).
func TestDayKeys(t *testing.T) {
	east := time.FixedZone("UTC+3", 3*60*60)
	midnight := time.Date(2026, 1, 2, 0, 0, 0, 0, east)
	want := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)

	day := &Field{Storage: Storage{Type: "DATE"}}
	instant := &Field{}

	for _, v := range []any{midnight, &midnight, sql.NullTime{Time: midnight, Valid: true}, want} {
		got, ok := day.KeyValue(v)
		require.True(t, ok)
		require.Equal(t, want, got, "%T", v)
	}

	got, ok := instant.KeyValue(midnight)
	require.True(t, ok)
	require.Equal(t, midnight.UTC(), got)

	_, ok = day.KeyValue((*time.Time)(nil))
	require.False(t, ok)
}

// Only a timestamp keeps no zone. The other ways to write one say that it does.
func TestWithoutZone(t *testing.T) {
	for declared, want := range map[string]bool{
		"timestamp":                       true,
		" TIMESTAMP ":                     true,
		"timestamp(3)":                    true,
		"timestamp (3)":                   true,
		"timestamp without time zone":     true,
		"Timestamp(6)  without time zone": true,
		"timestamptz":                     false,
		"timestamptz(3)":                  false,
		"timestamp with time zone":        false,
		"timestamp(3) with time zone":     false,
		"timestamp[]":                     false,
		"date":                            false,
		"":                                false,
	} {
		f := &Field{Storage: Storage{Type: declared}}
		require.Equal(t, want, f.WithoutZone(), declared)
	}
}
