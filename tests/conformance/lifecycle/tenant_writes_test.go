package lifecycle

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// A tenant's filter keeps writes by key to its own rows, as it keeps reads: a
// request that names another tenant's key in its body changes nothing (#397).
type tenantBill struct {
	ID       int64
	TenantID int64
	Number   string `ant:"unique"`
	Total    int64
}

type tenantBillKey struct{}

func asTenant(ctx context.Context, tenant int64) context.Context {
	return context.WithValue(ctx, tenantBillKey{}, tenant)
}

func (tenantBill) Configure(b *ant.ModelBuilder[tenantBill]) {
	b.Table("tenant_bills")

	b.Filter("tenant", func(ctx context.Context) ant.Cond {
		tenant, ok := ctx.Value(tenantBillKey{}).(int64)
		if !ok {
			return ant.FailedCond(errors.New("no tenant in context"))
		}

		return ant.Eq(&tenantBills.TenantID, tenant)
	})
}

var tenantBills = ant.Fields[tenantBill]()

type tenantBillsDB struct {
	ant.Context
	Bills ant.Table[tenantBill]
}

// openTenantBills creates the table with one bill of tenant 7, numbered "a",
// and returns the context and the bill's key.
func openTenantBills(t *testing.T, target testdb.Target) (*tenantBillsDB, int64) {
	t.Helper()

	ctx := t.Context()

	_, err := target.DB.ExecContext(ctx, `CREATE TABLE tenant_bills (
		id INT PRIMARY KEY, tenant_id INT NOT NULL, number VARCHAR(20) NOT NULL UNIQUE,
		total INT NOT NULL
	)`)
	require.NoError(t, err)

	t.Cleanup(func() {
		_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE tenant_bills")
	})

	_, err = target.DB.ExecContext(
		ctx,
		"INSERT INTO tenant_bills (id, tenant_id, number, total) VALUES (1, 7, 'a', 100)",
	)
	require.NoError(t, err)

	db, err := ant.Open[tenantBillsDB](ctx, target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	return db, 1
}

// stored reads the bill as tenant 7 sees it.
func stored(t *testing.T, db *tenantBillsDB, id int64) *tenantBill {
	t.Helper()

	bill, err := db.Bills.Find(asTenant(t.Context(), 7), id)
	require.NoError(t, err)

	return bill
}

func TestConformanceSaveChangesKeepsToTheTenantsRows(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, id := openTenantBills(t, target)
		intruder := asTenant(t.Context(), 8)

		t.Run("an attached update of another tenant's row", func(t *testing.T) {
			session := ant.Session(db)

			body := &tenantBill{
				ID:       id,
				TenantID: 8,
				Number:   "a",
				Total:    100,
			}
			require.NoError(t, ant.Attach(intruder, session, body))

			body.Total = 0

			err := session.SaveChanges(intruder)
			require.ErrorIs(t, err, ant.ErrConcurrency)
			require.Equal(t, int64(100), stored(t, db, id).Total)
		})

		t.Run("a removal by key of another tenant's row", func(t *testing.T) {
			session := ant.Session(db)
			require.NoError(t, ant.Remove(intruder, session, &tenantBill{ID: id}))

			err := session.SaveChanges(intruder)
			require.ErrorIs(t, err, ant.ErrConcurrency)
			require.Equal(t, "a", stored(t, db, id).Number)
		})

		t.Run("the tenant's own row still saves", func(t *testing.T) {
			owner := asTenant(t.Context(), 7)
			session := ant.Session(db)

			body := &tenantBill{
				ID:       id,
				TenantID: 7,
				Number:   "a",
				Total:    100,
			}
			require.NoError(t, ant.Attach(owner, session, body))

			body.Total = 5

			require.NoError(t, session.SaveChanges(owner))
			require.Equal(t, int64(5), stored(t, db, id).Total)
		})
	})
}

// An upsert that conflicts on a column unique across tenants leaves the other
// tenant's row where it is, instead of moving it to the caller.
func TestConformanceUpsertKeepsToTheTenantsRows(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.OnConflict) &&
			!dialect.SyntaxOf(target.Dialect).DuplicateKey {
			t.Skip("no conflict target on " + target.Name)
		}

		db, id := openTenantBills(t, target)
		intruder := asTenant(t.Context(), 8)

		wrote, err := db.Bills.Upsert(
			intruder,
			&tenantBill{
				ID:       2,
				TenantID: 8,
				Number:   "a",
				Total:    0,
			},
			ant.OnConflict(&tenantBills.Number),
		)
		require.NoError(t, err)
		require.False(t, wrote, "the conflict is on tenant 7's bill")

		bill := stored(t, db, id)
		require.Equal(t, int64(7), bill.TenantID)
		require.Equal(t, int64(100), bill.Total)

		_, err = db.Bills.InsertMany(
			intruder,
			[]*tenantBill{{
				ID:       3,
				TenantID: 8,
				Number:   "a",
				Total:    1,
			}},
			ant.WithConflict(ant.OnConflict(&tenantBills.Number).DoUpdate(
				ant.F(&tenantBills.TenantID),
				ant.F(&tenantBills.Total),
			)),
		)
		require.NoError(t, err)

		bill = stored(t, db, id)
		require.Equal(t, int64(7), bill.TenantID, "InsertMany's conflict update is filtered too")
		require.Equal(t, int64(100), bill.Total)
	})
}
