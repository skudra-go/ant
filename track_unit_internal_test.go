package ant

import (
	"context"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

type keyDigest []byte

type keyText string

// keyHolder has a field of each Go type a foreign key may have.
type keyHolder struct {
	ID     int64
	Small  int32
	Maybe  *int32
	Bytes  []byte
	Digest keyDigest
	Text   keyText
	Wide   uint64
}

// setKey takes a key in the form meta.Field.Key gives it, whatever the type of the
// field that refers to it, and refuses one the field can't hold (#296, #746).
func TestSetKey(t *testing.T) {
	model := meta.Of[keyHolder]()

	set := func(name string, key any, secret bool) (*keyHolder, error) {
		holder := &keyHolder{}

		for _, f := range model.Fields {
			if f.Name == name {
				return holder, setKey(f, unsafe.Pointer(holder), key, secret)
			}
		}

		t.Fatalf("no field %s", name)

		return nil, nil
	}

	for _, tt := range []struct {
		field string
		key   any
		want  func(*keyHolder) any
		value any
	}{
		{"Small", int64(7), func(h *keyHolder) any { return h.Small }, int32(7)},
		{"Maybe", int64(7), func(h *keyHolder) any { return *h.Maybe }, int32(7)},
		{"Bytes", "\x00\xff", func(h *keyHolder) any { return h.Bytes }, []byte{0, 255}},
		{"Digest", "\x00\xff", func(h *keyHolder) any { return h.Digest }, keyDigest{0, 255}},
		{"Text", "a", func(h *keyHolder) any { return h.Text }, keyText("a")},
		{"Wide", uint64(1 << 63), func(h *keyHolder) any { return h.Wide }, uint64(1 << 63)},
	} {
		holder, err := set(tt.field, tt.key, false)
		require.NoError(t, err, tt.field)
		require.Equal(t, tt.value, tt.want(holder), tt.field)
	}

	for _, tt := range []struct {
		field string
		key   any
	}{
		{"Small", int64(1<<32 + 7)},
		{"Maybe", int64(1<<32 + 7)},
		{"ID", uint64(1 << 63)},
		{"Wide", int64(-7)},
		{"Small", "abc"},
	} {
		_, err := set(tt.field, tt.key, false)
		require.Error(t, err, tt.field)

		_, err = set(tt.field, tt.key, true)
		require.ErrorContains(t, err, "the key [redacted] does not fit", tt.field)
	}
}

// On SQL Server (ParameterLimit 2000, no array parameters), checkChildren must
// split unread child keys by the real rendered parameter count when the model's
// global filters bind many values (#811).
func TestCheckChildrenBatchingOnSQLServerWithWideFilter(t *testing.T) {
	type child struct {
		ID   int64
		Name string
		Kind int
	}

	model := meta.Of[child]()
	kindCol := model.Column("kind")
	require.NotNil(t, kindCol)

	kinds := make([]qb.Expr, 401)
	for i := range kinds {
		kinds[i] = qb.Param{Value: i}
	}

	model.Filters = []meta.Filter{{
		Name: "kinds",
		Build: func(context.Context) (qb.Cond, error) {
			return qb.In{Left: model.ColumnOf(kindCol), Values: kinds}, nil
		},
	}}

	rec := &recordingIncludeExec{}
	u := newUnit(&state{dialect: sqlserver.Dialect, exec: rec})

	for i := range 2000 {
		entity := &child{ID: int64(i + 1), Name: "x"}
		u.order = append(u.order, &node{
			model:   model,
			entity:  unsafe.Pointer(entity),
			writing: &nodeWrite{child: true},
		})
	}

	limit := dialect.SyntaxOf(sqlserver.Dialect).ParameterLimit()

	require.NoError(t, u.checkChildren(t.Context(), rec))
	require.LessOrEqual(t, rec.maxArgs, limit)
	require.Len(t, rec.queries, 2)
}

func TestCheckChildrenSelectsFieldsPerChunk(t *testing.T) {
	type child struct {
		ID      int64
		Name    string
		Details string
	}

	d := &countedSelects{Dialect: sqlserver.Dialect}
	u := newUnit(&state{dialect: d})
	model := meta.Of[child]()

	for i := range loadBatch + 1 {
		row := &child{ID: int64(i + 1), Name: "x"}

		if i == loadBatch {
			row.Details = "extra"
		}

		u.order = append(u.order, &node{
			model:   model,
			entity:  unsafe.Pointer(row),
			writing: &nodeWrite{child: true},
		})
	}

	require.NoError(t, u.checkChildren(t.Context(), &recordingPivotExec{}))
	require.Greater(t, len(d.queries), 1)
	require.NotContains(t, d.queries[0], "[details]")
	require.Contains(t, d.queries[len(d.queries)-1], "[details]")
}
