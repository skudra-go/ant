package value_handling

import (
	"context"
	"database/sql"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// NetHost keeps addresses and networks as netip values: inet and cidr on
// PostgreSQL, text columns elsewhere (#501).
type NetHost struct {
	ID      int64
	Addr    netip.Addr
	Gateway *netip.Addr
	Network netip.Prefix
	Seen    sql.Null[netip.Addr]
}

func (NetHost) Configure(b *ant.ModelBuilder[NetHost]) {
	b.Table("net_hosts")
}

// NetProbe has a host or none, for the outer join.
type NetProbe struct {
	ID     int64
	HostID *int64
	Host   *NetHost
}

func (NetProbe) Configure(b *ant.ModelBuilder[NetProbe]) {
	b.Table("net_probes")
}

// NetDB holds NetHost and NetProbe.
type NetDB struct {
	ant.Context
	Hosts  ant.Table[NetHost]
	Probes ant.Table[NetProbe]
}

var (
	NetHosts  = ant.Fields[NetHost]()
	NetProbes = ant.Fields[NetProbe]()
)

// A netip.Addr and a netip.Prefix write and read as text on every database,
// and the zero values are NULL, as pgx writes them (#501).
func TestConformanceNetipValues(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[NetDB](ctx, target.Dialect, target.DSN, ant.WithTracking(false))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE net_probes")
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE net_hosts")
		})

		// The keys are generated: SQL Server's identity column refuses an
		// explicit value, so Insert fills them in on every dialect alike.
		gateway := netip.MustParseAddr("10.0.0.254")
		full := &NetHost{
			Addr:    netip.MustParseAddr("2001:db8::1"),
			Gateway: &gateway,
			Network: netip.MustParsePrefix("10.0.0.0/8"),
			Seen:    sql.Null[netip.Addr]{V: netip.MustParseAddr("192.168.0.1"), Valid: true},
		}

		other := &NetHost{
			Addr:    netip.MustParseAddr("192.168.0.1"),
			Network: netip.MustParsePrefix("2001:db8::/32"),
		}

		empty := &NetHost{}

		require.NoError(t, db.Hosts.Insert(ctx, full, other, empty))

		for _, want := range []*NetHost{full, other, empty} {
			got, err := db.Hosts.Find(ctx, want.ID)
			require.NoError(t, err)
			require.Equal(t, want, got)
		}

		// The stored text is the address as written, on every dialect.
		var addrText, networkText sql.NullString

		require.NoError(
			t,
			target.DB.QueryRowContext(
				ctx,
				"SELECT addr, network FROM net_hosts WHERE id = "+target.Dialect.Placeholder(1),
				full.ID,
			).Scan(&addrText, &networkText),
		)

		require.Equal(t, sql.NullString{String: "2001:db8::1", Valid: true}, addrText)
		require.Equal(t, sql.NullString{String: "10.0.0.0/8", Valid: true}, networkText)

		require.NoError(
			t,
			target.DB.QueryRowContext(
				ctx,
				"SELECT addr FROM net_hosts WHERE id = "+target.Dialect.Placeholder(1),
				empty.ID,
			).Scan(&addrText),
		)

		require.False(t, addrText.Valid, "the zero address is NULL")

		n, err := db.Hosts.Where(ant.Eq(&NetHosts.Addr, full.Addr)).Count(ctx)
		require.NoError(t, err)
		require.Equal(t, int64(1), n)

		n, err = db.Hosts.Where(
			ant.In(&NetHosts.Addr, netip.MustParseAddr("::1"), other.Addr),
		).Count(ctx)
		require.NoError(t, err)
		require.Equal(t, int64(1), n)

		n, err = db.Hosts.Where(ant.Eq(&NetHosts.Network, other.Network)).Count(ctx)
		require.NoError(t, err)
		require.Equal(t, int64(1), n)

		addrs, err := ant.Pluck(ctx, db.Hosts.OrderBy(&NetHosts.ID), &NetHosts.Addr)
		require.NoError(t, err)

		require.Equal(
			t,
			[]netip.Addr{full.Addr, other.Addr, netip.Addr{}},
			addrs,
		)

		// The outer join reads the netip side through ant's readers, and a
		// missing side stays nil.
		require.NoError(
			t,
			db.Probes.Insert(
				ctx,
				&NetProbe{HostID: &full.ID},
				&NetProbe{},
			),
		)

		probes, err := db.Probes.IncludeJoined(&NetProbes.Host).OrderBy(&NetProbes.ID).All(ctx)
		require.NoError(t, err)
		require.Len(t, probes, 2)
		require.Equal(t, full, probes[0].Host)
		require.Nil(t, probes[1].Host)
	})
}
