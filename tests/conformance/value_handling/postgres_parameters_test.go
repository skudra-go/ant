package value_handling

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type properties map[string]any
type references []uuid.UUID

type Packet struct {
	ID    int64
	Meta  map[string]any
	Extra *properties
	IDs   []uuid.UUID
	Refs  references
}

type PacketDB struct {
	ant.Context
	Packets ant.Table[Packet]
}

// In exec and simple_protocol pgx has no statement description to tell it
// which parameters are jsonb and which are uuid[].
func TestPostgresParameters(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		for _, mode := range []string{"cache_statement", "exec", "simple_protocol"} {
			t.Run(mode, func(t *testing.T) {
				ctx := t.Context()
				dsn := target.DSN + "&default_query_exec_mode=" + mode
				db, err := ant.Open[PacketDB](ctx, target.Dialect, dsn, ant.WithTracking(false))
				require.NoError(t, err)
				t.Cleanup(func() { db.Close() })
				require.NoError(t, db.EnsureCreated(ctx))

				id := uuid.MustParse("1fbf612d-12aa-4242-9eb6-d9b3a3d78368")
				for name, row := range map[string]*Packet{
					"maps":   {Meta: map[string]any{"k": "v"}, Extra: &properties{"other": true}},
					"arrays": {IDs: []uuid.UUID{id, uuid.Nil}, Refs: references{id}},
					"empty": {
						Meta:  map[string]any{},
						Extra: &properties{},
						IDs:   []uuid.UUID{},
						Refs:  references{},
					},
				} {
					t.Run(name, func(t *testing.T) {
						require.NoError(t, db.Packets.Insert(ctx, row))
						got, err := db.Packets.Find(ctx, row.ID)
						require.NoError(t, err)
						require.Equal(t, row, got)
					})
				}
			})
		}
	})
}
