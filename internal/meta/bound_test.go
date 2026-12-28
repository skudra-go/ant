package meta

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

// A json.RawMessage goes to a column declared binary as bytes, in each shape it
// comes in, and anywhere else as it is (#546).
func TestBoundFollowsTheDeclaredType(t *testing.T) {
	raw := json.RawMessage(`{}`)
	none := []byte(nil)

	for _, declared := range []string{"VARBINARY(max)", "bytea", "LONGBLOB"} {
		f := &Field{Storage: Storage{Type: declared}}

		for _, c := range []struct{ given, want any }{
			{raw, []byte(raw)},
			{&raw, []byte(raw)},
			{sql.Null[json.RawMessage]{V: raw, Valid: true}, []byte(raw)},
			{json.RawMessage(nil), none},
			{(*json.RawMessage)(nil), none},
			{sql.Null[json.RawMessage]{}, none},
			{"text", "text"},
			{nil, nil},
		} {
			require.Equal(t, c.want, f.Bound(c.given), "%s: %#v", declared, c.given)
		}
	}

	require.Equal(t, raw, (&Field{}).Bound(raw))
	require.Equal(t, raw, (&Field{Storage: Storage{Type: "nvarchar(max)"}}).Bound(raw))
}

type storedMap map[string]string

func (storedMap) Value() (driver.Value, error) { return "stored", nil }

type customMap map[string]string

func (customMap) ColumnType(string) string { return "hstore" }

func TestBoundLeavesOtherColumnsAlone(t *testing.T) {
	for _, c := range []struct {
		declared string
		value    any
	}{
		{"hstore", map[string]string{"a": "b"}},
		{"", storedMap{"a": "b"}},
		{"", customMap{"a": "b"}},
		{"", map[string]any(nil)},
		{"", (*map[string]any)(nil)},
	} {
		f := &Field{Type: reflect.TypeOf(c.value), Storage: Storage{Type: c.declared}}
		require.Equal(t, c.value, f.Bound(c.value), "%s: %T", c.declared, c.value)
	}
}
