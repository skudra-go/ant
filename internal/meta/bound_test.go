package meta

import (
	"database/sql"
	"encoding/json"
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
