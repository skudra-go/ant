package transactions

import (
	"context"
	"database/sql"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

type RwCustomer struct {
	ID   int64
	Ref  string
	Name string
}

func (RwCustomer) Configure(b *ant.ModelBuilder[RwCustomer]) { b.Table("conf_rw_customers") }

var RwCustomers = ant.Fields[RwCustomer]()

type ReplicaWritesDB struct {
	ant.Context
	Customers ant.Table[RwCustomer]
}

// replicaReads counts the statements that ran on a replica.
type replicaReads struct {
	mu sync.Mutex
	n  int
}

func (r *replicaReads) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if s.Replica {
		r.n++
	}

	return ctx, nil
}

func (*replicaReads) After(context.Context, *ant.Statement, ant.Outcome) {}

func (r *replicaReads) take() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	n := r.n
	r.n = 0

	return n
}

// A read that a write depends on goes to the primary, since a replica that lags
// would hide the row it is about: FirstOrCreate found nothing there, inserted,
// hit the unique key, and read the replica again, and Reload refreshed an entity
// from the replica's older row (#425).
func TestConformanceReadsThatServeAWriteUseThePrimary(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		_, err := target.DB.ExecContext(
			ctx,
			`CREATE TABLE conf_rw_customers (id `+fixture.Serials[target.Name]+`,
			ref VARCHAR(20) NOT NULL UNIQUE, name VARCHAR(50) NOT NULL)`,
		)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE conf_rw_customers")
		})

		replica, err := sql.Open(target.Dialect.DriverName(), target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { replica.Close() })

		seen := &replicaReads{}
		db, err := ant.Open[ReplicaWritesDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithReplicas(replica),
			ant.WithInterceptor(seen),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		ana := &RwCustomer{Ref: "cus_1", Name: "Ana"}
		require.NoError(t, db.Customers.Insert(ctx, ana))

		_, err = db.Customers.All(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, seen.take(), "a plain read uses the replica")

		cases := []struct {
			name string
			run  func(t *testing.T)
		}{
			{"FirstOrCreate of a stored row", func(t *testing.T) {
				found, created, err := db.Customers.FirstOrCreate(
					ctx,
					&RwCustomer{Ref: "cus_1", Name: "Other"},
					ant.Eq(&RwCustomers.Ref, "cus_1"),
				)
				require.NoError(t, err)
				require.False(t, created)
				require.Equal(t, ana.ID, found.ID)
			}},
			{"FirstOrCreate of a new row", func(t *testing.T) {
				_, created, err := db.Customers.FirstOrCreate(
					ctx,
					&RwCustomer{Ref: "cus_2", Name: "Bo"},
					ant.Eq(&RwCustomers.Ref, "cus_2"),
				)
				require.NoError(t, err)
				require.True(t, created)
			}},
			{"FirstOrNew", func(t *testing.T) {
				_, found, err := db.Customers.FirstOrNew(
					ctx,
					&RwCustomer{Ref: "cus_1"},
					ant.Eq(&RwCustomers.Ref, "cus_1"),
				)
				require.NoError(t, err)
				require.True(t, found)
			}},
			{"Reload", func(t *testing.T) {
				stale := &RwCustomer{ID: ana.ID}
				require.NoError(t, db.Customers.Reload(ctx, stale))
				require.Equal(t, "Ana", stale.Name)
			}},
			{"Reload in a session", func(t *testing.T) {
				s := ant.Session(db, ant.WithTracking(true))
				loaded, err := s.Customers.Find(ctx, ana.ID)
				require.NoError(t, err)
				seen.take() // the load is a plain read

				require.NoError(t, s.Customers.Reload(ctx, loaded))
			}},
			{"FirstOrCreate inside Tx", func(t *testing.T) {
				err := db.Tx(ctx, func(tx *ReplicaWritesDB) error {
					_, _, err := tx.Customers.FirstOrCreate(
						ctx,
						&RwCustomer{Ref: "cus_1"},
						ant.Eq(&RwCustomers.Ref, "cus_1"),
					)

					return err
				})
				require.NoError(t, err)
			}},
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				seen.take()
				c.run(t)
				require.Zero(t, seen.take(), "no statement ran on the replica")
			})
		}
	})
}
