package sqlserver

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/qb"
)

type (
	// blob is bytes in a varbinary column, as ant gives a named byte slice.
	blob []byte
	// note is bytes in a text column, as its ColumnType says.
	note []byte
	loop *loop
)

func (note) ColumnType(string) string { return "nvarchar(max)" }

// A value of bytes binds as what its column holds: text as a string, or SQL
// Server reads its bytes as UTF-16, and a NULL of binary as a binary one (#546).
func TestBytesBindAsTheirColumnHolds(t *testing.T) {
	var self loop

	self = &self

	raw := json.RawMessage(`{}`)
	null := []byte(nil)

	for _, c := range []struct{ in, want any }{
		{raw, "{}"},
		{&raw, "{}"},
		{new(&raw), "{}"},
		{sql.Null[json.RawMessage]{V: raw, Valid: true}, "{}"},
		{qb.Secret{V: raw}, qb.Secret{V: "{}"}},
		{note("x"), "x"},
		{(*json.RawMessage)(nil), (*json.RawMessage)(nil)},
		{[]byte{1}, []byte{1}},
		{blob{1}, blob{1}},
		{blob(nil), null},
		{(*[]byte)(nil), null},
		{(**blob)(nil), null},
		{new((*[]byte)(nil)), null},
		{sql.Null[[]byte]{}, null},
		{sql.Null[*blob]{Valid: true}, null},
		{qb.Secret{V: (*[]byte)(nil)}, qb.Secret{V: null}},
		{(*string)(nil), (*string)(nil)},
		{sql.Null[string]{}, sql.Null[string]{}},
		{[]string{"a"}, []string{"a"}},
	} {
		if got := dialect.Arg(Dialect, c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%T %v bound as %T %v, want %T %v", c.in, c.in, got, got, c.want, c.want)
		}
	}

	dialect.Arg(Dialect, self) // ends
}
