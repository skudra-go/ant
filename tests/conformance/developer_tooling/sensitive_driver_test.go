package developer_tooling

import (
	"bytes"
	"log/slog"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Host's key is a secret of a type that pgx encodes itself, and database/sql does
// not convert.
type Host struct {
	Addr  netip.Addr
	Name  string
	Ports []Port
}

func (Host) Configure(b *ant.ModelBuilder[Host]) {
	b.Key(&Hosts.Addr)
	b.Column(&Hosts.Addr).Sensitive()
	b.HasMany(&Hosts.Ports).ForeignKey(&Ports.HostAddr)
}

type Port struct {
	ID       int64
	HostAddr netip.Addr
}

func (Port) Configure(b *ant.ModelBuilder[Port]) {
	b.Column(&Ports.HostAddr).Sensitive()
}

var (
	Hosts = ant.Fields[Host]()
	Ports = ant.Fields[Port]()
)

type HostDB struct {
	ant.Context
	Hosts ant.Table[Host]
	Ports ant.Table[Port]
}

// A sensitive value reaches the driver as the value itself, so a type that only the
// driver can encode works as it does in any other column (#638).
func TestSensitiveValueReachesTheDriverAsItIs(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		var logs bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

		for _, run := range []struct {
			name    string
			options []ant.Option
		}{
			{"no interceptor", nil},
			{"logged", []ant.Option{ant.WithLogger(logger, ant.LogValues())}},
		} {
			t.Run(run.name, func(t *testing.T) {
				db, err := ant.Open[HostDB](ctx, target.Dialect, target.DSN, run.options...)
				require.NoError(t, err)
				t.Cleanup(func() { _ = db.Close() })
				require.NoError(t, db.EnsureCreated(ctx))

				addr := netip.MustParseAddr("10.11.12.13")
				require.NoError(
					t,
					db.Hosts.Insert(ctx, &Host{Addr: addr, Name: "a", Ports: []Port{{}, {}}}),
				)

				host, err := db.Hosts.Find(ctx, addr)
				require.NoError(t, err)
				require.Equal(t, addr, host.Addr)
				require.NoError(t, db.Hosts.Reload(ctx, host))

				ports, err := ant.Related(db, host, &Hosts.Ports).All(ctx)
				require.NoError(t, err)
				require.Len(t, ports, 2)

				host, err = db.Hosts.Include(&Hosts.Ports).
					Where(ant.Eq(&Hosts.Addr, addr)).
					Single(ctx)
				require.NoError(t, err)
				require.Len(t, host.Ports, 2)

				err = db.Tx(ctx, func(tx *HostDB) error {
					if _, err := tx.Hosts.Find(ctx, addr); err != nil {
						return err
					}

					if _, err := tx.Ports.Where(ant.Eq(&Ports.HostAddr, addr)).
						Delete(ctx); err != nil {
						return err
					}

					return tx.Hosts.DeleteByID(ctx, addr)
				})
				require.NoError(t, err)
			})
		}

		require.Contains(t, logs.String(), "[redacted]")
		require.NotContains(t, logs.String(), "10.11.12.13")
	})
}
