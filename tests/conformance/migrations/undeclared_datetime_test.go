package migrations

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/migrate"
)

// UndeclaredOrder leaves out that its column is a datetime.
type UndeclaredOrder struct {
	ID int64
	At time.Time
}

func (UndeclaredOrder) Configure(b *ant.ModelBuilder[UndeclaredOrder]) {
	b.Table("conf_undeclared_orders")
}

// drift says what a datetime that the model leaves undeclared does to conditions,
// and how to declare it (#842).
func TestDriftExplainsAnUndeclaredDatetime(t *testing.T) {
	type db struct {
		ant.Context
		Orders ant.Table[UndeclaredOrder]
	}

	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		app, err := ant.Open[db](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { app.Close() })

		_, err = app.DB().ExecContext(
			ctx,
			`CREATE TABLE conf_undeclared_orders (id BIGINT IDENTITY PRIMARY KEY, at datetime NOT NULL)`,
		)
		require.NoError(t, err)

		err = migrate.Drift(ctx, app)
		require.ErrorIs(t, err, migrate.ErrDrift)
		require.ErrorContains(t, err, "conf_undeclared_orders.at: type datetime to datetime2")
		require.ErrorContains(t, err, `.Type("datetime")`)
	})
}
