package lifecycle

import (
	"context"
	"crypto/rand"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Paper belongs to a tenant. Its model has no filter: PostgreSQL keeps the tenants
// apart.
type Paper struct {
	ID       int64
	TenantID int64
	Title    string
	Tags     []string
}

type PapersDB struct {
	ant.Context
	Papers ant.Table[Paper]
}

var Papers = ant.Fields[Paper]()

var errNoTenant = errors.New("no tenant in the context")

func tenantSetting(ctx context.Context) (string, error) {
	tenant, ok := ctx.Value(tenantKey{}).(int64)
	if !ok {
		return "", errNoTenant
	}

	return strconv.FormatInt(tenant, 10), nil
}

// withRole returns a DSN that connects as a new role with access to the schema's
// tables. Row-level security does not hold back a superuser, as a test's user is.
func withRole(t *testing.T, target fixture.Target) string {
	t.Helper()

	role := "ant_app_" + strings.ToLower(rand.Text())

	for _, statement := range []string{
		"CREATE ROLE " + role,
		"DO $$ BEGIN EXECUTE format('GRANT USAGE ON SCHEMA %I TO " + role + "', current_schema()); END $$",
		"DO $$ BEGIN EXECUTE format('GRANT ALL ON ALL TABLES IN SCHEMA %I TO " + role + "', current_schema()); END $$",
		"DO $$ BEGIN EXECUTE format('GRANT ALL ON ALL SEQUENCES IN SCHEMA %I TO " + role + "', current_schema()); END $$",
	} {
		_, err := target.DB.ExecContext(t.Context(), statement)
		require.NoError(t, err, statement)
	}

	t.Cleanup(func() {
		_, err := target.DB.ExecContext(
			context.WithoutCancel(t.Context()),
			"DROP OWNED BY "+role+"; DROP ROLE "+role,
		)
		require.NoError(t, err)
	})

	join := "?"

	if strings.Contains(target.DSN, "?") {
		join = "&"
	}

	return target.DSN + join + "role=" + role
}

// With WithTxSetting, PostgreSQL knows which tenant a request is for, and a policy on
// the table hides the rows of others from every statement, those ant did not write
// too.
func TestRowLevelSecurity(t *testing.T) {
	fixture.Postgres(t, "row-level security", func(t *testing.T, target fixture.Target) {
		for _, ddl := range []string{
			`CREATE TABLE papers (id BIGSERIAL PRIMARY KEY, tenant_id BIGINT NOT NULL, title TEXT NOT NULL, tags TEXT[])`,
			`ALTER TABLE papers ENABLE ROW LEVEL SECURITY`,
			`CREATE POLICY tenant ON papers
				USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint)`,
		} {
			_, err := target.DB.ExecContext(t.Context(), ddl)
			require.NoError(t, err)
		}

		db, err := ant.Open[PapersDB](
			t.Context(),
			target.Dialect,
			withRole(t, target),
			ant.WithTxSetting("app.tenant_id", tenantSetting),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		// Requests of both tenants share one connection.
		db.DB().SetMaxOpenConns(1)

		one, two := withTenant(t.Context(), 1), withTenant(t.Context(), 2)

		require.NoError(
			t,
			db.Papers.Insert(one, &Paper{TenantID: 1, Title: "one", Tags: []string{"a"}}),
		)

		require.NoError(t, db.Papers.Insert(two, &Paper{TenantID: 2, Title: "two"}))

		titles := func(t *testing.T, ctx context.Context, db *PapersDB) []string {
			t.Helper()

			got, err := ant.Pluck(ctx, db.Papers.Query(), &Papers.Title)
			require.NoError(t, err)

			return got
		}

		t.Run("each request sees its own tenant's rows", func(t *testing.T) {
			require.Equal(t, []string{"one"}, titles(t, one, db))
			require.Equal(t, []string{"two"}, titles(t, two, db))
		})

		t.Run("raw SQL too", func(t *testing.T) {
			got, err := ant.Raw[string](db, "SELECT title FROM papers").All(two)
			require.NoError(t, err)
			require.Equal(t, []string{"two"}, got)
		})

		t.Run("a transaction sets it once", func(t *testing.T) {
			require.NoError(t, db.Tx(two, func(tx *PapersDB) error {
				require.Equal(t, []string{"two"}, titles(t, two, tx))

				n, err := tx.Papers.AllRows().Update(two, ant.Set(&Papers.Title, "second"))
				require.EqualValues(t, 1, n)

				return err
			}))

			require.Equal(t, []string{"one"}, titles(t, one, db))
			require.Equal(t, []string{"second"}, titles(t, two, db))
		})

		t.Run("a row can't be written for another tenant", func(t *testing.T) {
			err := db.Papers.Insert(two, &Paper{TenantID: 1, Title: "planted"})
			require.ErrorContains(t, err, "row-level security")
			require.Equal(t, []string{"one"}, titles(t, one, db))
		})

		t.Run("no statement is sent without a tenant", func(t *testing.T) {
			_, err := db.Papers.Count(t.Context())
			require.ErrorIs(t, err, errNoTenant)

			err = db.Tx(t.Context(), func(*PapersDB) error { return errors.New("not reached") })
			require.ErrorIs(t, err, errNoTenant)
		})

		t.Run("the connection does not keep the tenant", func(t *testing.T) {
			require.Equal(t, []string{"one"}, titles(t, one, db))

			var n int

			// Past ant, on the same connection.
			require.NoError(
				t,
				db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM papers").Scan(&n),
			)

			require.Zero(t, n)
		})
	})
}

// A database without such settings refuses the option.
func TestTxSettingNeedsPostgreSQL(t *testing.T) {
	_, err := ant.Open[PapersDB](
		t.Context(),
		sqlite.Dialect,
		":memory:?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate",
		ant.WithTxSetting("app.tenant_id", tenantSetting),
	)
	require.ErrorIs(t, err, ant.ErrUnsupported)
}
