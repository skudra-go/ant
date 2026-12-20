package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
	_ "modernc.org/sqlite"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/qb"
)

// SQLite turns foreign keys off on every new connection, so a data source name
// that does not say otherwise gives a database that accepts rows pointing at
// nothing. Refusing the DSN says so where the mistake is made.
func TestCheckDSNRequiresForeignKeys(t *testing.T) {
	d, ok := Dialect.(dialect.DSNChecker)
	if !ok {
		t.Fatal("the SQLite dialect must check the data source name")
	}

	for _, dsn := range []string{
		"file:app.db",
		"app.db",
		":memory:",
		"file:app.db?_pragma=busy_timeout(5000)&_txlock=immediate",
		"file:app.db?_pragma=foreign_key_check",
		"file:app.db?foreign_keys=1",
	} {
		err := d.CheckDSN(dsn)
		if err == nil {
			t.Fatalf("%q must be refused: SQLite would enforce no foreign key", dsn)
		}

		if !strings.Contains(err.Error(), "foreign_keys(1)") {
			t.Fatalf("%q: the error must name the setting, got %v", dsn, err)
		}
	}

	for _, dsn := range []string{
		"file:app.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate",
		":memory:?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate",
		"file:app.db?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate",
		"file:app.db?_pragma=FOREIGN_KEYS(ON)&_pragma=busy_timeout(5000)&_txlock=immediate",
		"file:app.db?_pragma=foreign_keys%3D1&_pragma=busy_timeout(5000)&_txlock=immediate",
		"file:app.db?_pragma=%20foreign_keys%20(1)&_pragma=busy_timeout(5000)&_txlock=immediate",
		"file:app.db?_pragma=foreign_keys(0)&_pragma=busy_timeout(5000)&_txlock=immediate",
		"file:app.db?_foreign_keys=on&_pragma=busy_timeout(5000)&_txlock=immediate",
		"file:app.db?_fk=1&_pragma=busy_timeout(5000)&_txlock=immediate",
	} {
		if err := d.CheckDSN(dsn); err != nil {
			t.Fatalf("%q must be accepted: %v", dsn, err)
		}
	}

	if err := d.CheckDSN("file:app.db?_pragma=%zz"); err == nil {
		t.Fatal("a query the driver cannot parse must be refused")
	}
}

// The check runs before connecting, so a database without foreign keys is
// refused at Open rather than found out from an orphan row.
func TestOpenRefusesADSNWithoutForeignKeys(t *testing.T) {
	type appDB struct {
		ant.Context
	}

	path := filepath.Join(t.TempDir(), "app.db")

	_, err := ant.Open[appDB](context.Background(), Dialect, "file:"+path)
	if err == nil {
		t.Fatal("Open must refuse a data source name without foreign_keys")
	}

	db, err := ant.Open[appDB](
		context.Background(),
		Dialect,
		"file:"+path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate",
	)
	if err != nil {
		t.Fatal(err)
	}

	defer db.Close()

	var on int
	if err := db.DB().
		QueryRowContext(context.Background(), "PRAGMA foreign_keys").
		Scan(&on); err != nil {
		t.Fatal(err)
	}

	if on != 1 {
		t.Fatalf("foreign_keys is %d, want 1", on)
	}
}

func TestCheckDSNRequiresLockSettings(t *testing.T) {
	d := Dialect.(dialect.DSNChecker)

	for _, dsn := range []string{
		"file:app.db?_pragma=foreign_keys(1)",
		"file:app.db?_pragma=foreign_keys(1)&_txlock=immediate",
		"file:app.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)",
		"file:app.db?_pragma=foreign_keys(1)&_pragma=busy_timeout&_txlock=immediate",
		"file:app.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=",
		"file:app.db?_pragma=foreign_keys(1)&_busy_timeout=5000&_timeout=&_txlock=immediate",
	} {
		if err := d.CheckDSN(dsn); err == nil {
			t.Fatalf("%q must be refused: the lock settings are incomplete", dsn)
		}
	}

	for _, dsn := range []string{
		"file:app.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate",
		"file:app.db?_pragma=foreign_keys(1)&_pragma=BUSY_TIMEOUT(5000)&_txlock=immediate",
		"file:app.db?_pragma=foreign_keys(1)&_pragma=busy_timeout=5000&_txlock=exclusive",
		"file:app.db?_pragma=foreign_keys(0)&_pragma=busy_timeout(0)&_txlock=deferred",
		"file:app.db?_pragma=foreign_keys(1)&_busy_timeout=5000&_txlock=immediate",
		"file:app.db?_pragma=foreign_keys(1)&_timeout=0&_txlock=deferred",
		"file:app.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_timeout=&_txlock=immediate",
	} {
		if err := d.CheckDSN(dsn); err != nil {
			t.Fatalf("%q must be accepted: %v", dsn, err)
		}
	}
}

func TestOpenRequiresLockSettings(t *testing.T) {
	type appDB struct {
		ant.Context
	}

	path := filepath.Join(t.TempDir(), "app.db")

	for _, dsn := range []string{
		"file:" + path + "?_pragma=foreign_keys(1)",
		"file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout&_txlock=immediate",
		"file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=",
		"file:" + path + "?_pragma=foreign_keys(1)&_busy_timeout=5000&_timeout=&_txlock=immediate",
	} {
		db, err := ant.Open[appDB](context.Background(), Dialect, dsn)
		if err == nil {
			_ = db.Close()

			t.Errorf("%q must be refused: the lock settings are incomplete", dsn)
		}
	}

	for _, test := range []struct {
		dsn         string
		busyTimeout int
	}{
		{
			dsn:         "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate",
			busyTimeout: 5000,
		},
		{
			dsn:         "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(0)&_txlock=deferred",
			busyTimeout: 0,
		},
		{
			dsn:         "file:" + path + "?_pragma=foreign_keys(1)&_busy_timeout=4000&_txlock=immediate",
			busyTimeout: 4000,
		},
		{
			dsn:         "file:" + path + "?_pragma=foreign_keys(1)&_timeout=3000&_txlock=deferred",
			busyTimeout: 3000,
		},
	} {
		db, err := ant.Open[appDB](context.Background(), Dialect, test.dsn)
		if err != nil {
			t.Errorf("%q must open: %v", test.dsn, err)

			continue
		}

		var busyTimeout int
		if err := db.DB().
			QueryRowContext(context.Background(), "PRAGMA busy_timeout").
			Scan(&busyTimeout); err != nil {
			t.Errorf("%q: read busy_timeout: %v", test.dsn, err)
		} else if busyTimeout != test.busyTimeout {
			t.Errorf("%q: busy_timeout is %d, want %d", test.dsn, busyTimeout, test.busyTimeout)
		}

		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}
}

// A writable transaction holds the write lock from its start only when the DSN
// begins it IMMEDIATE or EXCLUSIVE (#313).
func TestBeginLocks(t *testing.T) {
	d := Dialect.(dialect.BeginLocker)

	for dsn, want := range map[string]bool{
		"file:app.db?_pragma=foreign_keys(1)&_txlock=immediate": true,
		"file:app.db?_txlock=EXCLUSIVE&_pragma=foreign_keys(1)": true,
		"file:app.db?_pragma=foreign_keys(1)&_txlock=deferred":  false,
		"file:app.db?_pragma=foreign_keys(1)&_txlock=":          false,
		"file:app.db?_pragma=foreign_keys(1)":                   false,
		"file:app.db":                                           false,
		"file:app.db?_txlock=%zz":                               false,
	} {
		if got := d.BeginLocks(dsn); got != want {
			t.Errorf("BeginLocks(%q) = %v, want %v", dsn, got, want)
		}
	}
}

// A decimal compared with an expression (a sum, a max, arithmetic) is cast to
// NUMERIC, because the driver binds the decimal's string Value as TEXT and an
// expression's result has no affinity to convert it (#384). Beside a plain
// column the compare stays bare: the column's NUMERIC affinity converts it.
func TestRenderDecimalComparedWithExpression(t *testing.T) {
	items := &qb.TableRef{Name: "items"}
	price := qb.Column{Table: items, Name: "price"}
	ten := decimal.NewFromInt(10)

	selectWhere := func(cond qb.Cond) qb.Statement {
		return &qb.Select{
			Columns: []qb.Selected{{Value: price}},
			From:    qb.Source{Table: items},
			Where:   []qb.Cond{cond},
		}
	}

	sql, args, err := dialect.Render(
		Dialect,
		selectWhere(qb.Compare{
			Left:    qb.Func{Name: "SUM", Args: []qb.Expr{price}},
			Op:      qb.OpGt,
			Right:   qb.Param{Value: ten},
			Decimal: true,
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	want := `SELECT "items"."price" FROM "items" WHERE SUM("items"."price") > CAST(? AS NUMERIC)`
	if sql != want {
		t.Fatalf("got %s, want %s", sql, want)
	}

	if len(args) != 1 || !args[0].(decimal.Decimal).Equal(ten) {
		t.Fatalf("args %v must hold the decimal", args)
	}

	sql, _, err = dialect.Render(
		Dialect,
		selectWhere(qb.Compare{
			Left:    price,
			Op:      qb.OpGt,
			Right:   qb.Param{Value: ten},
			Decimal: true,
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	want = `SELECT "items"."price" FROM "items" WHERE "items"."price" > ?`
	if sql != want {
		t.Fatalf("got %s, want %s", sql, want)
	}
}

// codeError is a driver error with SQLite's extended result code.
type codeError struct {
	code int
	msg  string
}

func (e codeError) Error() string { return e.msg }
func (e codeError) Code() int     { return e.code }

// SQLite names a unique constraint only by its columns, and a CHECK with no
// name only by its expression, which is no name (#302).
func TestViolation(t *testing.T) {
	cases := []struct {
		err     codeError
		name    string
		columns string
	}{
		{
			codeError{
				2067,
				"constraint failed: UNIQUE constraint failed: users.org, users.handle (2067)",
			},
			"",
			"org,handle",
		},
		{codeError{1555, "UNIQUE constraint failed: users.id"}, "", "id"},
		// A unique index on an expression is reported by its name.
		{
			codeError{
				2067,
				"constraint failed: UNIQUE constraint failed: index 'users_lower_email' (2067)",
			},
			"users_lower_email",
			"",
		},
		{
			codeError{1299, "constraint failed: NOT NULL constraint failed: users.nick (1299)"},
			"",
			"nick",
		},
		{
			codeError{275, "constraint failed: CHECK constraint failed: users_age_check (275)"},
			"users_age_check",
			"",
		},
		{codeError{275, "constraint failed: CHECK constraint failed: age >= 0 (275)"}, "", ""},
		{codeError{787, "constraint failed: FOREIGN KEY constraint failed (787)"}, "", ""},
	}

	for _, c := range cases {
		got, ok := violation(c.err)
		if !ok || got.Name != c.name || strings.Join(got.Columns, ",") != c.columns {
			t.Errorf("%q: got %+v, %v", c.err.msg, got, ok)
		}
	}
}

// A NUMERIC column keeps a decimal as an 8-byte float, so one with more than
// 15 significant digits is refused before it is stored rounded (#460). A whole
// number in int64's range is stored as an integer, exactly.
func TestDecimalsBindOnlyWhenExact(t *testing.T) {
	for text, ok := range map[string]bool{
		"12345678901234.123456789": false,
		"1234567890123.45":         true,
		"-0.000123456789012345":    true,
		"0.0001234567890123456":    false,
		"0.00012345678901234":      true,
		"9223372036854775807":      true,
		"92233720368547758070":     false,
		"100.500000000000000000":   true,
	} {
		d := decimal.RequireFromString(text)

		for _, v := range []any{
			d,
			&d,
			decimal.NullDecimal{Decimal: d, Valid: true},
			sql.Null[decimal.Decimal]{V: d, Valid: true},
			&sql.Null[decimal.Decimal]{V: d, Valid: true},
			sql.Null[*decimal.Decimal]{V: &d, Valid: true},
			sql.Null[**decimal.Decimal]{V: new(&d), Valid: true},
			sql.Null[any]{V: d, Valid: true},
		} {
			arg := dialect.Arg(Dialect, v)

			valuer, isValuer := arg.(driver.Valuer)
			if !isValuer {
				t.Fatalf("%s: %T bound as %T", text, v, arg)
			}

			_, err := valuer.Value()

			var rangeErr *dialect.RangeError
			if refused := errors.As(err, &rangeErr); refused == ok {
				t.Errorf("%s (%T): refused = %v, want %v (%v)", text, v, refused, !ok, err)
			}
		}
	}
}

// A value with no decimal in it binds as it is.
func TestNoDecimalToCheck(t *testing.T) {
	for _, v := range []any{
		sql.Null[decimal.Decimal]{},
		sql.Null[*decimal.Decimal]{Valid: true},
		(*decimal.Decimal)(nil),
		sql.Null[int64]{V: 1, Valid: true},
	} {
		if got := dialect.Arg(Dialect, v); got != v {
			t.Errorf("%T bound as %#v", v, got)
		}
	}
}
