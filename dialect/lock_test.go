package dialect_test

import (
	"testing"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/qb"
)

// MariaDB has no FOR SHARE, only the older LOCK IN SHARE MODE, which takes
// NOWAIT and SKIP LOCKED after it all the same (#379).
func TestSharedLockOfEachDatabase(t *testing.T) {
	stmt := &qb.Select{
		Columns: []qb.Selected{{Value: qb.Column{Name: "a"}}},
		Lock:    &qb.Lock{Mode: "SHARE", NoWait: true},
	}

	for _, c := range []struct {
		d    dialect.Dialect
		want string
	}{
		{postgres.Dialect, `SELECT "a" FOR SHARE NOWAIT`},
		{mysql.Dialect, "SELECT `a` FOR SHARE NOWAIT"},
		{mysql.MariaDB, "SELECT `a` LOCK IN SHARE MODE NOWAIT"},
	} {
		t.Run(c.d.Name(), func(t *testing.T) {
			got, _, err := c.d.Render(stmt)
			if err != nil {
				t.Fatal(err)
			}

			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
