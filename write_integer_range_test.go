package ant

import (
	"database/sql"
	"database/sql/driver"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/internal/meta"
)

type rangeTestModel struct {
	Credit int
}

func rangeTestField(columnType string) (*meta.Model, *meta.Field) {
	m := &meta.Model{Type: reflect.TypeFor[rangeTestModel]()}
	f := &meta.Field{JSON: "credit", Storage: meta.Storage{Type: columnType}}

	return m, f
}

// rangeValuerInt is a named integer that transforms what the driver binds.
type rangeValuerInt int

func (v rangeValuerInt) Value() (driver.Value, error) { return int64(v), nil }

// rangeTransformingNull is a Null-shaped struct that also implements Valuer by
// transforming the raw value, like a custom nullable wrapper might.
type rangeTransformingNull struct {
	V     int
	Valid bool
}

func (n rangeTransformingNull) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}

	return int64(1), nil // a raw 100000 binds as 1
}

func TestIntegerRangeErrorValueKinds(t *testing.T) {
	cases := []struct {
		name       string
		columnType string
		value      any
		wantErr    bool
	}{
		{"plain overflow", "smallint", 100000, true},
		{"plain boundary high", "smallint", 32767, false},
		{"plain boundary low", "smallint", -32768, false},
		{"pointer overflow", "smallint", ptr(100000), true},
		{"nil pointer is null", "smallint", (*int)(nil), false},
		{"null int64 valid overflow", "smallint", sql.NullInt64{Int64: 100000, Valid: true}, true},
		{"null int64 invalid", "smallint", sql.NullInt64{Int64: 100000, Valid: false}, false},
		{"generic null valid overflow", "smallint", sql.Null[int]{V: 100000, Valid: true}, true},
		{"generic null invalid", "smallint", sql.Null[int]{V: 100000, Valid: false}, false},
		{"signed column rejects large uint", "smallint", uint64(40000), true},
		{"unsigned overflow", "smallint unsigned", uint64(70000), true},
		{"unsigned boundary", "smallint unsigned", uint64(65535), false},
		{"valuer deferred to driver", "smallint", rangeValuerInt(100000), false},
		{
			"transforming null valuer deferred",
			"smallint",
			rangeTransformingNull{V: 100000, Valid: true},
			false,
		},
		{"non integer struct", "smallint", struct{ X int }{X: 1}, false},
		{"string", "smallint", "100000", false},
		{"nil", "smallint", nil, false},
		// Bare tinyint is dialect-ambiguous: signed on MySQL, unsigned on SQL
		// Server, so the shared pre-check leaves it to the driver/classification.
		{"bare tinyint sqlserver 200 accepted", "tinyint", 200, false},
		{"bare tinyint negative not pre-rejected", "tinyint", -1, false},
		{"bare int1 ambiguous", "int1", 200, false},
		// Explicit unsigned tinyint is unambiguous 0..255.
		{"tinyint unsigned boundary", "tinyint unsigned", 255, false},
		{"tinyint unsigned overflow", "tinyint unsigned", 256, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, f := rangeTestField(tc.columnType)

			err := integerRangeError(m, f, reflect.ValueOf(tc.value))

			if tc.wantErr {
				require.NotNil(t, err)
				require.Equal(t, "rangeTestModel", err.Model)
				require.Equal(t, "credit", err.Field)
			} else {
				require.Nil(t, err)
			}
		})
	}
}

func TestIntegerRangeErrorSkipsUnknownType(t *testing.T) {
	m, f := rangeTestField("")
	require.Nil(t, integerRangeError(m, f, reflect.ValueOf(1<<62)))

	m, f = rangeTestField("varchar(32)")
	require.Nil(t, integerRangeError(m, f, reflect.ValueOf(100000)))
}

func ptr[T any](v T) *T { return &v }

func TestIntegerColumnWidth(t *testing.T) {
	cases := []struct {
		sql      string
		bits     int
		unsigned bool
		ok       bool
	}{
		{"smallint", 16, false, true},
		{"SMALLINT", 16, false, true},
		{"int2", 16, false, true},
		{"integer", 32, false, true},
		{"int", 32, false, true},
		{"int4", 32, false, true},
		{"bigint", 64, false, true},
		{"int8", 64, false, true},
		{"tinyint", 8, false, true},
		{"mediumint", 24, false, true},
		{"int(11)", 32, false, true},
		{"bigint(20)", 64, false, true},
		{"smallint unsigned", 16, true, true},
		{"BIGINT UNSIGNED", 64, true, true},
		{"", 0, false, false},
		{"varchar(32)", 0, false, false},
		{"numeric(5,2)", 0, false, false},
		{"decimal(10,2)", 0, false, false},
		{"boolean", 0, false, false},
	}

	for _, tc := range cases {
		bits, unsigned, ok := integerColumnWidth(tc.sql)
		require.Equal(t, tc.ok, ok, "sql=%q ok", tc.sql)

		if ok {
			require.Equal(t, tc.bits, bits, "sql=%q bits", tc.sql)
			require.Equal(t, tc.unsigned, unsigned, "sql=%q unsigned", tc.sql)
		}
	}
}

func TestIntOverflowsColumn(t *testing.T) {
	// 100000 into a signed smallint is the reproduction (#473).
	require.True(t, intOverflowsColumn(100000, 16, false))
	require.True(t, intOverflowsColumn(-32769, 16, false))
	require.False(t, intOverflowsColumn(32767, 16, false))
	require.False(t, intOverflowsColumn(-32768, 16, false))

	// integer is 32-bit.
	require.True(t, intOverflowsColumn(1<<31, 32, false))
	require.False(t, intOverflowsColumn(1<<31-1, 32, false))

	// bigint holds every int64.
	require.False(t, intOverflowsColumn(1<<62, 64, false))

	// unsigned columns reject negatives and use the unsigned top.
	require.True(t, intOverflowsColumn(-1, 16, true))
	require.False(t, intOverflowsColumn(65535, 16, true))
	require.True(t, intOverflowsColumn(65536, 16, true))
}

func TestUintOverflowsColumn(t *testing.T) {
	require.True(t, uintOverflowsColumn(40000, 16, false)) // above signed smallint max
	require.False(t, uintOverflowsColumn(32767, 16, false))
	require.False(t, uintOverflowsColumn(65535, 16, true)) // unsigned smallint
	require.True(t, uintOverflowsColumn(65536, 16, true))
	require.False(t, uintOverflowsColumn(^uint64(0), 64, true))
	require.True(t, uintOverflowsColumn(^uint64(0), 64, false)) // above signed bigint max
}
