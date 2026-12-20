package dialect_test

import (
	"database/sql"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
)

// On a dialect whose driver converts only what database/sql does, a netip
// value binds as its text, and the zero value binds as NULL, as pgx writes it
// (#501). PostgreSQL keeps the value for pgx.
func TestNetipBindsAsTextOnPlainDialects(t *testing.T) {
	t.Parallel()

	addr := netip.MustParseAddr("2001:db8::1")
	prefix := netip.MustParsePrefix("10.0.0.0/8")

	cases := []struct {
		name string
		in   any
		want any
	}{
		{name: "addr", in: addr, want: "2001:db8::1"},
		{name: "addr pointer", in: &addr, want: "2001:db8::1"},
		{name: "zero addr", in: netip.Addr{}, want: nil},
		{name: "nil addr pointer", in: (*netip.Addr)(nil), want: nil},
		{name: "prefix", in: prefix, want: "10.0.0.0/8"},
		{name: "prefix pointer", in: &prefix, want: "10.0.0.0/8"},
		{name: "zero prefix", in: netip.Prefix{}, want: nil},
		{
			name: "null addr valid",
			in:   sql.Null[netip.Addr]{V: addr, Valid: true},
			want: "2001:db8::1",
		},
		{
			name: "null addr invalid",
			in:   sql.Null[netip.Addr]{},
			want: nil,
		},
		{
			name: "null prefix valid",
			in:   sql.Null[netip.Prefix]{V: prefix, Valid: true},
			want: "10.0.0.0/8",
		},
		{
			name: "null prefix invalid",
			in:   sql.Null[netip.Prefix]{},
			want: nil,
		},
	}

	for _, d := range []dialect.Dialect{mysql.Dialect, sqlite.Dialect, sqlserver.Dialect} {
		for _, tc := range cases {
			t.Run(d.Name()+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				require.Equal(t, tc.want, dialect.Arg(d, tc.in))
			})
		}
	}

	require.Equal(t, addr, dialect.Arg(postgres.Dialect, addr), "pgx writes the value itself")
	require.Equal(t, prefix, dialect.Arg(postgres.Dialect, prefix))

	// pgx has no encoding for a sql.Null around a netip value, so ant takes
	// the wrapper apart and binds the value (or NULL) itself.
	require.Equal(
		t,
		addr,
		dialect.Arg(postgres.Dialect, sql.Null[netip.Addr]{V: addr, Valid: true}),
	)

	require.Nil(t, dialect.Arg(postgres.Dialect, sql.Null[netip.Addr]{}))

	require.Equal(
		t,
		prefix,
		dialect.Arg(postgres.Dialect, sql.Null[netip.Prefix]{V: prefix, Valid: true}),
	)

	require.Nil(t, dialect.Arg(postgres.Dialect, sql.Null[netip.Prefix]{}))

	require.Nil(
		t,
		dialect.Arg(postgres.Dialect, sql.Null[*netip.Addr]{V: nil, Valid: true}),
	)
}
