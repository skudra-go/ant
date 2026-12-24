package developer_tooling

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type rack struct {
	ID    int64
	Slots []slot
	Tools []tool
}

type slot struct {
	ID     int64
	RackID int64
}

type tool struct{ ID int64 }

func (rack) Configure(b *ant.ModelBuilder[rack]) {
	b.HasMany(&racks.Slots).ForeignKey(&slots.RackID)
	b.ManyToMany(&racks.Tools).Through("rack_tools").PivotColumns("rack_id", "tool_id")
}

type rackDB struct {
	ant.Context
	Racks ant.Table[rack]
	Slots ant.Table[slot]
	Tools ant.Table[tool]
}

var (
	racks = ant.Fields[rack]()
	slots = ant.Fields[slot]()
)

// An include of more parents than SQL Server takes parameters is several
// statements, and one read to the N+1 warning (#639).
func TestDiagnosticsCountsASplitIncludeOnce(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[rackDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		_, err = target.DB.ExecContext(ctx, `
			SET IDENTITY_INSERT racks ON;
			INSERT INTO racks (id) SELECT value FROM GENERATE_SERIES(1, 4000);
			SET IDENTITY_INSERT racks OFF;
			INSERT INTO slots (rack_id) SELECT id FROM racks`)
		require.NoError(t, err)

		var (
			alerts []ant.Alert
			reads  int
		)

		watched := ant.Diagnose(db, ant.Diagnostics{
			RepeatLimit: 1,
			Alert:       func(_ context.Context, a ant.Alert) { alerts = append(alerts, a) },
		})
		counted := ant.Session(watched, ant.WithInterceptor(countReads{&reads}))

		found, err := counted.Racks.Query().Include(&racks.Slots).Include(&racks.Tools).All(ctx)
		require.NoError(t, err)
		require.Len(t, found, 4000)
		require.Len(t, found[3999].Slots, 1)
		require.GreaterOrEqual(t, reads, 7, "each include is split")
		require.Empty(t, alerts)
	})
}

type countReads struct{ n *int }

func (c countReads) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	*c.n++

	return ctx, nil
}

func (countReads) After(context.Context, *ant.Statement, ant.Outcome) {}
