package relations

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// A RIGHT or FULL join keeps the joined model's rows, so a soft delete or a
// global filter of the joined model cannot go in the ON clause: a row it
// rejects would come back anyway, with the other side NULL. The filter joins
// inside a derived table instead, and the root model's filters move out of
// WHERE the same way (#446).
type wideJoinItem struct {
	ID        int64
	UserID    int64
	Name      string
	DeletedAt ant.DeletedAt
}

func (wideJoinItem) Configure(b *ant.ModelBuilder[wideJoinItem]) {
	b.Table("wide_join_items")
}

type tenantItem struct {
	ID       int64
	UserID   int64
	TenantID int64
}

func (tenantItem) Configure(b *ant.ModelBuilder[tenantItem]) {
	b.Table("tenant_items")
	b.Filter("tenant", func(context.Context) ant.Cond { return ant.Eq(&tenantItems.TenantID, 1) })
}

var (
	wideJoinItems = ant.Fields[wideJoinItem]()
	tenantItems   = ant.Fields[tenantItem]()
)

type wideJoinDB struct {
	ant.Context
	Users       ant.Table[fixture.User]
	TenantItems ant.Table[tenantItem]
}

func seedWideJoin(
	t *testing.T,
	target testdb.Target,
	app *fixture.AppDB,
) (alice, bob *fixture.User) {
	t.Helper()
	ctx := t.Context()

	timeType := "TIMESTAMP"

	if target.Name == "sqlserver" {
		timeType = "DATETIME2"
	}

	_, err := target.DB.ExecContext(ctx, `CREATE TABLE wide_join_items (
		id INT PRIMARY KEY, user_id INT NOT NULL, name VARCHAR(50) NOT NULL, deleted_at `+timeType+` NULL
	)`)
	require.NoError(t, err)

	_, err = target.DB.ExecContext(ctx, `CREATE TABLE tenant_items (
		id INT PRIMARY KEY, user_id INT NOT NULL, tenant_id INT NOT NULL
	)`)
	require.NoError(t, err)

	users := fixture.SeedUsers(t, app, "alice", 30, "bob", 25)
	alice, bob = users[0], users[1]

	_, err = target.DB.ExecContext(ctx, fmt.Sprintf(
		`INSERT INTO wide_join_items (id, user_id, name, deleted_at) VALUES
			(1, %d, 'kept', NULL),
			(2, %d, 'gone', CURRENT_TIMESTAMP)`,
		alice.ID,
		alice.ID,
	))
	require.NoError(t, err)

	_, err = target.DB.ExecContext(ctx, fmt.Sprintf(
		`INSERT INTO tenant_items (id, user_id, tenant_id) VALUES
			(1, %d, 1),
			(2, %d, 2)`,
		alice.ID,
		alice.ID,
	))
	require.NoError(t, err)

	return alice, bob
}

func openWideJoinDB(t *testing.T, target testdb.Target) *wideJoinDB {
	t.Helper()

	db, err := ant.Open[wideJoinDB](t.Context(), target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	return db
}

func TestConformanceWideJoinFilters(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		app := fixture.OpenApp(t, target)
		seedWideJoin(t, target, app)

		t.Run("right join drops a soft-deleted joined row", func(t *testing.T) {
			n, err := app.Users.RightJoinOn[wideJoinItem](
				ant.EqCol(&wideJoinItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})

		t.Run("right join honors a joined model's filter", func(t *testing.T) {
			n, err := app.Users.RightJoinOn[tenantItem](
				ant.EqCol(&tenantItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})

		t.Run("WithDeleted keeps the joined rows", func(t *testing.T) {
			n, err := app.Users.WithDeleted().RightJoinOn[wideJoinItem](
				ant.EqCol(&wideJoinItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n)
		})

		t.Run("right join filters a root that has a filter", func(t *testing.T) {
			db := openWideJoinDB(t, target)

			// TenantItems is the root and filters on tenant 1. The join keeps
			// every user, so bob, whose item side is NULL, must survive the
			// root's filter, and alice's tenant 2 item must not. Filtering in
			// WHERE drops bob's row (NULL tenant) and leaves 1.
			n, err := db.TenantItems.RightJoinOn[fixture.User](
				ant.EqCol(&tenantItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n)
		})

		if target.Name == "mysql" || target.Name == "mariadb" {
			return // no FULL JOIN
		}

		t.Run("full join drops a soft-deleted joined row", func(t *testing.T) {
			n, err := app.Users.FullJoinOn[wideJoinItem](
				ant.EqCol(&wideJoinItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n) // alice with the kept item, bob with none
		})

		t.Run("full join filters a root that has a filter", func(t *testing.T) {
			db := openWideJoinDB(t, target)

			n, err := db.TenantItems.FullJoinOn[fixture.User](
				ant.EqCol(&tenantItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n) // alice with tenant 1's item, bob with none
		})
	})
}
