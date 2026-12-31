package querying

import (
	"database/sql"
	"database/sql/driver"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// nullZeroAddr uses the address column itself as the optimistic token, as the
// #634 probe does: the rows with a zero address store NULL, and every path that
// compares the value (Eq/Ne/In, the keyset cursor and the save token) must see
// that NULL rather than bind the zero value as an ordinary address.
type nullZeroAddr struct {
	ID   int64
	Name string
	IP   netip.Addr `ant:"token"`
}

func (nullZeroAddr) Configure(b *ant.ModelBuilder[nullZeroAddr]) {
	b.Table("null_zero_addr")
}

type nullZeroAddrDB struct {
	ant.Context
	Devices ant.Table[nullZeroAddr]
}

var nullZeroAddrs = ant.Fields[nullZeroAddr]()

func TestConformanceZeroNetipMatchesNull(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[nullZeroAddrDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		var none netip.Addr

		valid := netip.MustParseAddr("10.0.0.1")

		require.NoError(t, db.Devices.Insert(ctx,
			&nullZeroAddr{Name: "a"},
			&nullZeroAddr{Name: "b", IP: valid},
			&nullZeroAddr{Name: "c"},
		))

		n, err := db.Devices.Where(ant.Eq(&nullZeroAddrs.IP, none)).Count(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 2, n, "Eq zero Addr matches the two NULL rows")

		n, err = db.Devices.Where(ant.Ne(&nullZeroAddrs.IP, none)).Count(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 1, n, "Ne zero Addr matches only the valued row")

		n, err = db.Devices.Where(ant.In(&nullZeroAddrs.IP, none)).Count(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 2, n, "In zero Addr matches NULL rows")

		n, err = db.Devices.Where(ant.In(&nullZeroAddrs.IP, none, valid)).Count(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 3, n)

		// Keyset paging with NullsLast: the valued row first, then the two NULL
		// rows in ID order. A zero cursor value must take the IS NULL branch.
		var names []string

		cursor := ""

		for range 6 {
			page, err := db.Devices.Order(
				ant.Col(&nullZeroAddrs.IP).Asc().NullsLast(),
				ant.Col(&nullZeroAddrs.ID).Asc(),
			).After(ctx, cursor, 1)
			require.NoError(t, err)

			for _, d := range page.Items {
				names = append(names, d.Name)
			}

			if cursor = page.Next; cursor == "" {
				break
			}
		}

		assert.Equal(t, []string{"b", "a", "c"}, names)

		// Saving the NULL-token row must succeed: the token predicate is IS NULL.
		session := ant.Session(db)
		row, err := session.Devices.Find(ctx, int64(1))
		require.NoError(t, err)

		row.Name = "renamed"

		assert.NoError(t, session.SaveChanges(ctx))
	})
}

// nullZeroBytes covers a bare nil []byte (and a type based on it), which is
// stored as NULL while an empty non-nil slice is a real (empty) value.
type nullZeroBytes struct {
	ID    int64
	Label string
	Data  []byte
}

func (nullZeroBytes) Configure(b *ant.ModelBuilder[nullZeroBytes]) {
	b.Table("null_zero_bytes")
}

type nullZeroBytesDB struct {
	ant.Context
	Rows ant.Table[nullZeroBytes]
}

var nullZeroBytesFields = ant.Fields[nullZeroBytes]()

func TestConformanceNilByteSliceMatchesNull(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[nullZeroBytesDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		require.NoError(t, db.Rows.Insert(ctx,
			&nullZeroBytes{Label: "nil"},
			&nullZeroBytes{Label: "bytes", Data: []byte("abc")},
		))

		var none []byte

		n, err := db.Rows.Where(ant.Col(&nullZeroBytesFields.Data).Eq(none)).Count(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 1, n, "Eq nil []byte matches the NULL row")

		n, err = db.Rows.Where(ant.Col(&nullZeroBytesFields.Data).Ne(none)).Count(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 1, n, "Ne nil []byte matches the valued row")
	})
}

// nullZeroParts converts itself through a pointer only, so a nil one is stored as
// NULL like a slice with no conversion.
type nullZeroParts []nullZeroPart

type nullZeroPart struct{ name string }

func (p *nullZeroParts) Value() (driver.Value, error) {
	names := make([]string, len(*p))

	for i, part := range *p {
		names[i] = part.name
	}

	return strings.Join(names, ","), nil
}

func (p *nullZeroParts) Scan(src any) error {
	var text sql.NullString
	if err := text.Scan(src); err != nil {
		return err
	}

	*p = nil

	if !text.Valid {
		return nil
	}

	for name := range strings.SplitSeq(text.String, ",") {
		*p = append(*p, nullZeroPart{name: name})
	}

	return nil
}

type nullZeroPartsRow struct {
	ID    int64
	Label string
	Parts nullZeroParts
}

func (nullZeroPartsRow) Configure(b *ant.ModelBuilder[nullZeroPartsRow]) {
	b.Table("null_zero_parts")
	b.Column(&nullZeroPartsFields.Parts).Type("varchar(50)").Nullable()
}

type nullZeroPartsDB struct {
	ant.Context
	Rows ant.Table[nullZeroPartsRow]
}

var nullZeroPartsFields = ant.Fields[nullZeroPartsRow]()

func TestConformanceNilPointerValuerSliceMatchesNull(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[nullZeroPartsDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		require.NoError(t, db.Rows.Insert(ctx,
			&nullZeroPartsRow{Label: "nil"},
			&nullZeroPartsRow{Label: "parts", Parts: nullZeroParts{{"a"}, {"b"}}},
		))

		row, err := db.Rows.Where(ant.Col(&nullZeroPartsFields.Parts).Eq(nil)).Single(ctx)
		require.NoError(t, err)
		assert.Equal(t, "nil", row.Label, "Eq nil matches the NULL row")

		row, err = db.Rows.Where(ant.Col(&nullZeroPartsFields.Parts).Ne(nil)).Single(ctx)
		require.NoError(t, err)
		assert.Equal(t, "parts", row.Label, "Ne nil matches the valued row")
	})
}

// nullZeroShapes holds the other shapes that are stored as NULL: a pointer to a
// zero address, and an sql.Null around one.
type nullZeroShapes struct {
	ID   int64
	Name string
	IP   *netip.Addr `ant:"token"`
	Net  sql.Null[netip.Prefix]
}

type nullZeroShapesDB struct {
	ant.Context
	Rows ant.Table[nullZeroShapes]
}

var nullZeroShapesFields = ant.Fields[nullZeroShapes]()

func TestConformanceWrappedZeroNetipMatchesNull(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[nullZeroShapesDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		zero := sql.Null[netip.Prefix]{Valid: true}
		session := ant.Session(db)
		row := &nullZeroShapes{Name: "a", IP: &netip.Addr{}, Net: zero}
		require.NoError(t, session.Rows.Insert(ctx, row))

		n, err := db.Rows.Where(ant.Eq(&nullZeroShapesFields.IP, &netip.Addr{})).Count(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 1, n, "Eq pointer to a zero Addr matches NULL")

		n, err = db.Rows.Where(ant.Eq(&nullZeroShapesFields.Net, zero)).Count(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 1, n, "Eq sql.Null of a zero Prefix matches NULL")

		// The token still holds the pointer the insert wrote as NULL.
		row.Name = "renamed"

		assert.NoError(t, session.SaveChanges(ctx))
	})
}

// nullZeroNative has the nil shapes only PostgreSQL has a column for.
type nullZeroNative struct {
	ID   int64
	Meta map[string]any
	Tags []string
}

type nullZeroNativeDB struct {
	ant.Context
	Rows ant.Table[nullZeroNative]
}

var nullZeroNativeFields = ant.Fields[nullZeroNative]()

func TestConformanceNilMapAndArrayMatchNull(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[nullZeroNativeDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		require.NoError(t, db.Rows.Insert(ctx,
			&nullZeroNative{},
			&nullZeroNative{Meta: map[string]any{}, Tags: []string{}},
		))

		for name, cond := range map[string]ant.Cond{
			"map":   ant.Col(&nullZeroNativeFields.Meta).Eq(nil),
			"array": ant.Col(&nullZeroNativeFields.Tags).Eq(nil),
		} {
			rows, err := db.Rows.Where(cond).All(ctx)
			require.NoError(t, err)
			require.Len(t, rows, 1, name)
			assert.EqualValues(t, 1, rows[0].ID, name)
		}
	})
}
