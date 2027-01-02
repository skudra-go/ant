package developer_tooling

import (
	"bytes"
	"log/slog"
	"net/netip"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres/pgxext"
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

// Device's key is a secret of a type with no conversion of its own.
type Device struct {
	ID   [16]byte
	Name string
}

func (Device) Configure(b *ant.ModelBuilder[Device]) {
	b.Key(&Devices.ID)
	b.Column(&Devices.ID).Type("uuid").Sensitive()
}

// Voucher's key is a secret whose Go type picks the parameter's SQL type.
type Voucher struct {
	Code mssql.VarChar
	Name string
}

func (Voucher) Configure(b *ant.ModelBuilder[Voucher]) {
	b.Key(&Vouchers.Code)
	b.Column(&Vouchers.Code).Type("varchar(40)").Sensitive()
}

var (
	Devices  = ant.Fields[Device]()
	Vouchers = ant.Fields[Voucher]()
)

type DeviceDB struct {
	ant.Context
	Hosts   ant.Table[Host]
	Ports   ant.Table[Port]
	Devices ant.Table[Device]
}

type VoucherDB struct {
	ant.Context
	Vouchers ant.Table[Voucher]
}

// A pgx batch takes the arguments of ToSQL and its kind, which hold sensitive values
// hidden, and sends the values (#638).
func TestSensitiveValuesOfPgx(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[DeviceDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		id, addr := [16]byte{1, 2, 3}, netip.MustParseAddr("10.11.12.13")
		require.NoError(t, db.Devices.Insert(ctx, &Device{ID: id, Name: "a"}))
		require.NoError(t, db.Hosts.Insert(ctx, &Host{Addr: addr, Name: "a"}))

		device, err := db.Devices.Find(ctx, id)
		require.NoError(t, err)
		require.Equal(t, id, device.ID)

		var batch pgxext.Batch

		affected, err := batch.
			Add(db.Devices.Where(ant.Eq(&Devices.ID, id)).DeleteSQL(ctx)).
			Add(db.Hosts.Where(ant.Eq(&Hosts.Addr, addr)).DeleteSQL(ctx)).
			Send(ctx, db)
		require.NoError(t, err)
		require.Equal(t, []int64{1, 1}, affected)
	})
}

// SQL Server gets a sensitive value as the SQL type its Go type asks for (#638).
func TestSensitiveValueKeepsItsSQLType(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[VoucherDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))
		require.NoError(t, db.Vouchers.Insert(ctx, &Voucher{Code: "x", Name: "a"}))

		text, args, err := db.Vouchers.Where(ant.Eq(&Vouchers.Code, mssql.VarChar("x"))).ToSQL(ctx)
		require.NoError(t, err)
		require.Contains(t, text, "@p1")

		kinds, err := ant.Raw[string](
			db,
			"SELECT CAST(SQL_VARIANT_PROPERTY(?, 'BaseType') AS VARCHAR(20))",
			args[0],
		).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"varchar"}, kinds)
	})
}

// A JSON log does not ask a value inside a list how it logs, as a text log does by
// printing it, so what ant logs is hidden already (#638).
func TestSensitiveValuesInJSONLogs(t *testing.T) {
	testdb.Serial(t)

	previous := slog.Default()

	t.Cleanup(func() { slog.SetDefault(previous) })

	for name, handler := range map[string]func(*bytes.Buffer, *slog.HandlerOptions) slog.Handler{
		"JSON": func(b *bytes.Buffer, o *slog.HandlerOptions) slog.Handler {
			return slog.NewJSONHandler(b, o)
		},
		"text": func(b *bytes.Buffer, o *slog.HandlerOptions) slog.Handler {
			return slog.NewTextHandler(b, o)
		},
	} {
		t.Run(name, func(t *testing.T) {
			testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
				ctx := t.Context()

				var logged, debugged bytes.Buffer

				options := &slog.HandlerOptions{Level: slog.LevelDebug}
				slog.SetDefault(slog.New(handler(&debugged, options)))

				db, err := ant.Open[LockerDB](
					ctx,
					target.Dialect,
					target.DSN,
					ant.WithLogger(slog.New(handler(&logged, options)), ant.LogValues()),
				)
				require.NoError(t, err)
				t.Cleanup(func() { _ = db.Close() })
				require.NoError(t, db.EnsureCreated(ctx))

				require.NoError(t, db.Lockers.Insert(
					ctx,
					&Locker{Token: "secret-1", Visits: []Visit{{Name: "a"}}},
					&Locker{Token: "secret-2", Visits: []Visit{{Name: "b"}, {Name: "c"}}},
				))

				lockers, err := db.Lockers.
					Where(ant.In(&Lockers.Token, "secret-1", "secret-2")).
					OrderBy(&Lockers.Token).
					Include(&Lockers.Visits).
					Debug().
					All(ctx)
				require.NoError(t, err)
				require.Len(t, lockers, 2)
				require.Len(t, lockers[0].Visits, 1)
				require.Len(t, lockers[1].Visits, 2)

				for _, log := range []string{logged.String(), debugged.String()} {
					require.Contains(t, log, "[redacted]")
					require.NotContains(t, log, "secret-")
				}
			})
		})
	}
}
