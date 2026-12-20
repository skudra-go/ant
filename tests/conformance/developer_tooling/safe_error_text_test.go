package developer_tooling

import (
	"testing"

	mysqldrv "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	_ "github.com/skudra-go/ant/dialect/mysql" // registers the MySQL error-number mapping
)

// The real MySQL driver error has no SQLState method, so ant classifies it via
// the registered dialect mapping. Its message quotes the duplicated value; the
// safe rendering must keep the normalized code and drop the value (#424).
func TestSafeErrorTextRealMySQLDuplicate(t *testing.T) {
	err := &mysqldrv.MySQLError{
		Number:  1062,
		Message: "Duplicate entry 'ana@example.com' for key 'customers.email'",
	}

	require.Equal(t, "23505", ant.SQLState(err))

	safe := ant.SafeErrorText(err)
	require.Contains(t, safe, "23505")
	require.NotContains(t, safe, "ana@example.com")
}
