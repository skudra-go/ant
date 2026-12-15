package querying

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// The examples run on fixture.Seed: Alice (30, no bio), Bob (17, no bio), and
// Carol (40, bio "Gopher").
var (
	Users = fixture.Users
	Posts = fixture.Posts
)

// requireLockUnavailable checks that err is a row lock that NoWait could not
// take, which each dialect reports as SQLSTATE 55P03 in its own words.
func requireLockUnavailable(t *testing.T, err error) {
	t.Helper()

	require.Error(t, err)
	require.Equal(t, "55P03", ant.SQLState(err), "%v", err)
}

// binaryCollation is a collation that orders text by its bytes, spelled as each
// database spells it.
func binaryCollation(target fixture.Target) string {
	switch target.Name {
	case "mysql", "mariadb":
		return "utf8mb4_bin"
	case "sqlite":
		return "BINARY"
	case "sqlserver":
		return "Latin1_General_BIN"
	default:
		return "C"
	}
}
