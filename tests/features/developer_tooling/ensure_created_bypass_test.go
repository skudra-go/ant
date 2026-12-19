package developer_tooling

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type ensureCreatedBypassWidget struct {
	ant.Base
	Name string
}

type ensureCreatedBypassDB struct {
	ant.Context
	Widgets ant.Table[ensureCreatedBypassWidget]
}

// TestEnsureCreatedIntrospectionBypassesInterceptors pins the deliberate
// boundary documented on exec.Interceptor and state.schemaQuerier. EnsureCreated
// inspects the live schema through the physical, transaction-bound
// schema.Querier (which returns concrete *sql.Rows), so the catalog reads do
// not pass through interceptors; the DDL it runs through the observing
// ExecContext still does. The first-call PostgreSQL probe counted 13 observed
// statements on main (all introspection) against 1 here (the CREATE TABLE).
//
// This is a characterization test for an accepted trade-off, not a bug fix: if
// introspection is ever routed back through the observing executor, the SELECT
// assertions below fail and the exec.Interceptor contract must be updated.
func TestEnsureCreatedIntrospectionBypassesInterceptors(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		rec := &recorder{}

		db, err := ant.Open[ensureCreatedBypassDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithInterceptor(rec),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		const table = "ensure_created_bypass_widgets"

		_, err = ant.Raw[any](db, `DROP TABLE IF EXISTS `+table).Exec(ctx)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = ant.Raw[any](db, `DROP TABLE IF EXISTS `+table).Exec(ctx)
		})

		rec.reset()
		require.NoError(t, db.EnsureCreated(ctx))

		require.NotEmpty(t, rec.sql, "EnsureCreated should still observe its DDL")

		var sawCreate bool

		for _, q := range rec.sql {
			trimmed := strings.TrimLeft(strings.TrimSpace(q), " \t\r\n(")
			upper := strings.ToUpper(trimmed)

			if strings.HasPrefix(upper, "CREATE TABLE") && strings.Contains(q, table) {
				sawCreate = true
			}

			// Every catalog/introspection round-trip is a read (SELECT); those
			// must stay outside the interceptor for the concrete-*sql.Rows,
			// tx-bound schema path.
			require.Falsef(
				t,
				strings.HasPrefix(upper, "SELECT"),
				"introspection read reached the interceptor, which the documented bypass forbids: %s",
				q,
			)
		}

		require.True(t, sawCreate, "the CREATE TABLE DDL must still be observed; got %v", rec.sql)
	})
}
