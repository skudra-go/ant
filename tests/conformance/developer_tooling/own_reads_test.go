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
	tools = ant.Fields[tool]()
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
			INSERT INTO slots (rack_id) SELECT id FROM racks;
			SET IDENTITY_INSERT tools ON;
			INSERT INTO tools (id) SELECT id FROM racks;
			SET IDENTITY_INSERT tools OFF;
			INSERT INTO rack_tools (rack_id, tool_id) SELECT id, id FROM racks`)
		require.NoError(t, err)

		for name, tc := range map[string]struct {
			query func(q *ant.Query[rack]) *ant.Query[rack]
			slots int
			reads int
		}{
			"each include is split": {
				func(q *ant.Query[rack]) *ant.Query[rack] {
					return q.Include(&racks.Slots).Include(&racks.Tools)
				},
				1,
				7,
			},
			"an ordered include reads by the parents (#725)": {
				func(q *ant.Query[rack]) *ant.Query[rack] {
					return q.Include(&racks.Tools, func(q *ant.Query[tool]) *ant.Query[tool] {
						return q.OrderByDesc(&tools.ID)
					})
				},
				0,
				5,
			},
		} {
			t.Run(name, func(t *testing.T) {
				var (
					alerts []ant.Alert
					reads  int
				)

				watched := ant.Diagnose(db, ant.Diagnostics{
					RepeatLimit: 1,
					Alert: func(_ context.Context, a ant.Alert) {
						alerts = append(alerts, a)
					},
				})
				counted := ant.Session(watched, ant.WithInterceptor(countReads{&reads}))

				found, err := tc.query(counted.Racks.Query()).All(ctx)
				require.NoError(t, err)
				require.Len(t, found, 4000)
				require.Len(t, found[3999].Slots, tc.slots)
				require.Len(t, found[3999].Tools, 1)
				require.GreaterOrEqual(t, reads, tc.reads)
				require.Empty(t, alerts)
			})
		}
	})
}

type countReads struct{ n *int }

func (c countReads) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	*c.n++

	return ctx, nil
}

func (countReads) After(context.Context, *ant.Statement, ant.Outcome) {}

// subscriber has a key the database draws, which an upsert reads back by SELECT on
// MySQL and MariaDB.
type subscriber struct {
	ID    int64
	Email string `ant:"unique"`
	Name  string
}

type subscriberDB struct {
	ant.Context
	Subscribers ant.Table[subscriber]
}

var subscribers = ant.Fields[subscriber]()

// The SELECT that reads the row of an upsert back is part of the write, so upserts
// in a loop are not N+1, and reads the application repeats after them still are (#639).
func TestDiagnosticsLeavesOutTheReadBackOfAnUpsert(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[subscriberDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		var alerts []ant.Alert

		watched := ant.Diagnose(db, ant.Diagnostics{
			RepeatLimit: 1,
			Alert:       func(_ context.Context, a ant.Alert) { alerts = append(alerts, a) },
		})

		var first int64

		for _, name := range []string{"a", "b", "c"} {
			s := &subscriber{Email: "one@example.com", Name: name}

			_, err := watched.Subscribers.Upsert(
				ctx,
				s,
				ant.OnConflict(&subscribers.Email).DoUpdate(ant.F(&subscribers.Name)),
			)
			require.NoError(t, err)
			require.NotZero(t, s.ID)

			if first == 0 {
				first = s.ID
			}

			require.Equal(t, first, s.ID)
		}

		require.Empty(t, alerts)

		for range 2 {
			stored, err := watched.Subscribers.Where(ant.Eq(&subscribers.ID, first)).Single(ctx)
			require.NoError(t, err)
			require.Equal(t, "c", stored.Name)
		}

		require.Len(t, alerts, 1)
		require.Equal(t, "repeated", alerts[0].Kind)
	})
}
