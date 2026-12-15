package mysql

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
)

// The driver's error numbers become the SQLSTATE codes ant classifies errors by.
// MariaDB reports a row changed since a transaction's snapshot as 1020, and
// rolls the transaction back, so it is retried like a serialization failure.
func TestState(t *testing.T) {
	cases := map[uint16]string{
		1062: "23505",
		1452: "23503",
		1048: "23502",
		4025: "23514",
		1213: "40P01",
		1205: "55P03", // lock wait timeout
		3572: "55P03", // NOWAIT on a locked row
		1792: "25006", // a write in a read-only transaction
		1146: "42P01",
		1020: "40001",
		// Data exceptions are the request's fault, so they carry the class 22
		// SQLSTATEs PostgreSQL gives and classify as KindInvalid (#449).
		1406: "22001", // data too long
		1265: "22001", // data truncated
		1264: "22003", // out of range value
		1292: "22007", // invalid datetime/date
		1366: "22P02", // incorrect value for column
		1367: "22P02", // illegal value for type
		1064: "",
	}

	for number, want := range cases {
		err := fmt.Errorf("wrapped: %w", &mysql.MySQLError{Number: number})

		if got := state(err); got != want {
			t.Errorf("error %d: state %q, want %q", number, got, want)
		}
	}
}

// Without parseTime the driver hands DATE and TIMESTAMP back as []byte, so the
// first read of a time column fails with a scan error that names neither the
// setting nor the way out. Refusing the DSN says so where the mistake is made.
func TestCheckDSNRequiresParseTime(t *testing.T) {
	d, ok := Dialect.(dialect.DSNChecker)
	if !ok {
		t.Fatal("the MySQL dialect must check the data source name")
	}

	for _, dsn := range []string{
		"user:pw@tcp(host:3306)/db",
		"user:pw@tcp(host:3306)/db?parseTime=false",
	} {
		err := d.CheckDSN(dsn)
		if err == nil {
			t.Fatalf("%q must be refused: without parseTime every read of a time column fails", dsn)
		}

		if !strings.Contains(err.Error(), "parseTime") {
			t.Fatalf("%q: the error must name the setting, got %v", dsn, err)
		}
	}

	for _, dsn := range []string{
		"user:pw@tcp(host:3306)/db?parseTime=true",
		"user:pw@tcp(host:3306)/db?parseTime=1&loc=UTC",
	} {
		if err := d.CheckDSN(dsn); err != nil {
			t.Fatalf("%q must be accepted: %v", dsn, err)
		}
	}
}

// The check runs before connecting, so a DSN the driver could not scan time
// columns from is refused at Open rather than at the first query.
func TestOpenRefusesADSWithoutParseTime(t *testing.T) {
	type appDB struct {
		ant.Context
	}

	_, err := ant.Open[appDB](
		context.Background(),
		Dialect,
		"user:pw@tcp(127.0.0.1:1)/db",
	)
	if err == nil {
		t.Fatal("Open must refuse a data source name without parseTime")
	}

	if !strings.Contains(err.Error(), "parseTime") {
		t.Fatalf("the error must name the setting, got %v", err)
	}
}

func TestCheckDSNRequiresUTCLocation(t *testing.T) {
	const dsn = "root@unix(/tmp/mysql.sock)/db?parseTime=true"

	for _, db := range []dialect.Dialect{Dialect, MariaDB} {
		t.Run(db.Name(), func(t *testing.T) {
			checker := db.(dialect.DSNChecker)

			for _, utc := range []string{"", "&loc=UTC", "&loc=Etc%2FUTC"} {
				if err := checker.CheckDSN(dsn + utc); err != nil {
					t.Errorf("UTC location %q should be accepted: %v", utc, err)
				}
			}

			for _, local := range []string{"&loc=Local", "&loc=Asia%2FTokyo", "&loc=Etc%2FGMT-2", "&loc=Europe%2FLondon"} {
				err := checker.CheckDSN(dsn + local)
				if err == nil || !strings.Contains(err.Error(), "loc=UTC") {
					t.Errorf(
						"location %q should be rejected with a loc=UTC hint, got %v",
						local,
						err,
					)
				}
			}
		})
	}
}

func TestOpenRefusesNonFixedUTCLocation(t *testing.T) {
	type appDB struct {
		ant.Context
	}

	const dsn = "user@tcp(127.0.0.1:1)/db?parseTime=true&loc="

	for _, d := range []dialect.Dialect{Dialect, MariaDB} {
		for _, location := range []string{"Local", "Europe%2FLondon"} {
			t.Run(d.Name()+"/"+location, func(t *testing.T) {
				_, err := ant.Open[appDB](t.Context(), d, dsn+location)
				if err == nil || !strings.Contains(err.Error(), "loc=UTC") {
					t.Fatalf("Open must reject the location before connecting: %v", err)
				}
			})
		}
	}
}

// A violation's name is read after the message's fixed phrase, and a value
// that holds the same phrase does not move it: the key comes last (#302).
func TestViolation(t *testing.T) {
	cases := []struct {
		number  uint16
		message string
		want    dialect.Violation
	}{
		{
			1062,
			"Duplicate entry 'a' for key 'users.users_email_key'",
			dialect.Violation{Name: "users_email_key"},
		},
		{
			1062,
			"Duplicate entry 'a' for key 'users_email_key'",
			dialect.Violation{Name: "users_email_key"},
		},
		{
			1062,
			"Duplicate entry 'x' for key 'y' for key 'users.users_email_key'",
			dialect.Violation{Name: "users_email_key"},
		},
		{
			1452,
			"Cannot add or update a child row: a foreign key constraint fails (`db`.`posts`, " +
				"CONSTRAINT `posts_user_id_fkey` FOREIGN KEY (`user_id`) REFERENCES `users` (`id`))",
			dialect.Violation{Name: "posts_user_id_fkey"},
		},
		{
			3819,
			"Check constraint 'users_age_check' is violated.",
			dialect.Violation{Name: "users_age_check"},
		},
		{
			4025,
			"CONSTRAINT `users_age_check` failed for `db`.`users`",
			dialect.Violation{Name: "users_age_check"},
		},
		{1048, "Column 'email' cannot be null", dialect.Violation{Columns: []string{"email"}}},
	}

	for _, c := range cases {
		got, ok := violation(
			fmt.Errorf("wrapped: %w", &mysql.MySQLError{Number: c.number, Message: c.message}),
		)
		if !ok || got.Name != c.want.Name ||
			strings.Join(got.Columns, ",") != strings.Join(c.want.Columns, ",") {
			t.Errorf("%d %q: got %+v, %v; want %+v", c.number, c.message, got, ok, c.want)
		}
	}

	if _, ok := violation(&mysql.MySQLError{Number: 1213, Message: "Deadlock found"}); ok {
		t.Error("a deadlock is no violation")
	}
}
