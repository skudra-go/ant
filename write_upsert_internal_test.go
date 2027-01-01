package ant

import (
	"database/sql"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/qb"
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

// An assignment to a column the guard reads goes last where that is enough, which
// keeps the statement free of user variables.
func TestGuardLast(t *testing.T) {
	excluded := func(name string) qb.Assignment {
		return qb.Assignment{Column: name, Value: qb.Column{Alias: "excluded", Name: name}}
	}

	sum := qb.Assignment{
		Column: "Tenant",
		Value:  qb.Binary{Left: qb.Column{Name: "title"}, Op: "+", Right: one},
	}

	tenant := []qb.Cond{qb.CompareValue(qb.Column{Name: "tenant"}, qb.OpEq, 7)}

	tests := map[string]struct {
		set   []qb.Assignment
		where []qb.Cond
		want  []string // the columns in order, or nil when order is not enough
	}{
		"one read column": {
			[]qb.Assignment{excluded("Tenant"), excluded("title"), excluded("body")},
			tenant,
			[]string{"title", "body", "Tenant"},
		},
		"no read column": {
			[]qb.Assignment{excluded("title"), excluded("body")},
			tenant,
			[]string{"title", "body"},
		},
		"already last, whatever its value": {
			[]qb.Assignment{excluded("title"), sum},
			tenant,
			[]string{"title", "Tenant"},
		},
		"moved, its value would read a new title": {
			[]qb.Assignment{sum, excluded("title")},
			tenant,
			nil,
		},
		"two read columns": {
			[]qb.Assignment{excluded("tenant"), excluded("title"), excluded("status")},
			[]qb.Cond{qb.Or{
				Children: []qb.Cond{
					tenant[0],
					qb.Not{
						Child: qb.In{
							Left:   qb.Column{Name: "status"},
							Values: []qb.Expr{qb.Param{Value: "closed"}},
						},
					},
				},
			}},
			nil,
		},
		"raw SQL": {
			[]qb.Assignment{excluded("title"), excluded("body")},
			[]qb.Cond{qb.And{Children: []qb.Cond{qb.Fragment{SQL: "tenant = 7"}}}},
			nil,
		},
		"a single assignment": {
			[]qb.Assignment{excluded("tenant")},
			[]qb.Cond{qb.Fragment{SQL: "tenant = 7"}},
			[]string{"tenant"},
		},
		"a filter that is no condition": {
			[]qb.Assignment{excluded("title"), excluded("body")},
			[]qb.Cond{nil},
			[]string{"title", "body"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			read, known := map[string]bool{}, true

			for _, c := range tt.where {
				known = guardColumns(c, read) && known
			}

			require.Equal(t, tt.want != nil, guardLast(tt.set, read, known))

			if tt.want != nil {
				require.Equal(t, tt.want, assignedColumns(tt.set))
			}
		})
	}
}

// Foreigner and Native are two models, one of which a write of the other names.
type (
	Foreigner struct {
		ID   int64
		Name string
	}
	Native struct {
		ID   int64
		Name string
	}
)

// A conflict and a merge keep the column of a field, and WithNaming can rename it
// after they are made. The error that the field is of another model looked the column up
// again, and panicked when it was gone.
func TestAFieldOfAnotherModelWithARenamedColumn(t *testing.T) {
	foreigner, native := configure[Foreigner](), configure[Native]()

	conflict := (&Conflict{}).add(FieldRef{field: foreigner.Fields[1], model: foreigner})
	conflict.first.column = "old_name"

	err := conflict.foreign(native)
	require.ErrorIs(t, err, ErrWrongModel)
	require.ErrorContains(t, err, "Foreigner.old_name is not a field of Native")

	set := Set(&Fields[Foreigner]().Name, "x")
	set.node.Column = "old_name"

	_, err = (&Merger[Native]{model: native}).assignments([]Assignment{set})
	require.ErrorIs(t, err, ErrWrongModel)
	require.ErrorContains(t, err, "Foreigner.old_name is not a field of Native")
}
