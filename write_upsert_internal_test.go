package ant

import (
	"database/sql"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Two keys a database can take for one row must never pass for two.
func TestRowKeyTellsRowsApart(t *testing.T) {
	type code string

	id := uuid.MustParse("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11")

	key := func(v any) (any, bool) { return rowKey(reflect.ValueOf(v)) }

	for _, pair := range [][2]any{
		{int64(7), int64(7)},
		{"abc", "ABC"},
		{"abc", "abc  "},
		{code("a-b"), code("A B")},
		{id.String(), "{A0EEBC999C0B4EF8BB6D6BB9BD380A11}"},
		{id, id},
		{&id, id},
		{sql.Null[int64]{V: 3, Valid: true}, int64(3)},
	} {
		a, known := key(pair[0])
		require.True(t, known, "%v", pair[0])

		b, known := key(pair[1])
		require.True(t, known, "%v", pair[1])
		require.Equal(t, a, b, "%v and %v", pair[0], pair[1])
	}

	for _, pair := range [][2]any{
		{int64(7), int64(8)},
		{uint32(7), uint32(8)},
		{"abc", "abd"},
		{id, uuid.MustParse("b0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11")},
		{[16]byte{1}, [16]byte{2}},
	} {
		a, known := key(pair[0])
		require.True(t, known, "%v", pair[0])

		b, known := key(pair[1])
		require.True(t, known, "%v", pair[1])
		require.NotEqual(t, a, b)
	}

	for _, v := range []any{
		"é",               // a collation can take it for e
		time.Unix(0, 1),   // a column can hold fewer digits
		1.5,               // and so for a number with a fraction
		[]byte("abc"),     // compared by nothing known here
		(*int64)(nil),     // NULL names no row
		sql.Null[int64]{}, // nor does this one
		(*uuid.UUID)(nil), // nor a nil pointer to a type with a Value method
	} {
		_, known := key(v)
		require.False(t, known, "%#v", v)
	}
}
