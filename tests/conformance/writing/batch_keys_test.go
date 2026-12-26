package writing

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Crate's key is made by the database.
type Crate struct {
	ID    int64
	Name  string
	Bags  []CrateBag
	Label *string
}

// CrateBag belongs to a Crate, and its State is filled by the database.
type CrateBag struct {
	ID      int64
	CrateID int64
	Name    string
	State   string `ant:"default='new'"`
}

var (
	Crates    = ant.Fields[Crate]()
	CrateBags = ant.Fields[CrateBag]()
)

type CrateDB struct {
	ant.Context
	Crates    ant.Table[Crate]
	CrateBags ant.Table[CrateBag]
}

// inserts counts the INSERT statements a context sends.
type inserts struct {
	mu sync.Mutex
	n  int
}

func (i *inserts) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if strings.HasPrefix(s.SQL, "INSERT") {
		i.mu.Lock()
		i.n++
		i.mu.Unlock()
	}

	return ctx, nil
}

func (*inserts) After(context.Context, *ant.Statement, ant.Outcome) {}

func (i *inserts) take() int {
	i.mu.Lock()
	defer i.mu.Unlock()

	n := i.n
	i.n = 0

	return n
}

func openCrates(t *testing.T, target testdb.Target) (*CrateDB, *inserts) {
	t.Helper()

	sent := &inserts{}

	db, err := ant.Open[CrateDB](t.Context(), target.Dialect, target.DSN, ant.WithInterceptor(sent))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db, sent
}

func crates(prefix string, n int) []*Crate {
	out := make([]*Crate, n)

	for i := range out {
		out[i] = &Crate{Name: fmt.Sprintf("%s-%04d", prefix, i)}
	}

	return out
}

// requireStored checks that each crate's key finds the row with its name.
func requireStored(t *testing.T, db *CrateDB, rows []*Crate) {
	t.Helper()

	ids := make([]int64, len(rows))

	for i, p := range rows {
		require.NotZero(t, p.ID, p.Name)

		ids[i] = p.ID
	}

	stored, err := db.Crates.Where(ant.In(&Crates.ID, ids...)).All(t.Context())
	require.NoError(t, err)

	names := map[int64]string{}

	for _, p := range stored {
		names[p.ID] = p.Name
	}

	for _, p := range rows {
		require.Equal(t, p.Name, names[p.ID], "the row of key %d", p.ID)
	}
}

// Rows whose keys the database makes go in batches on every database, also where
// the driver only reports the first key of a statement, and each struct gets the
// key of its own row, whatever other connections insert meanwhile (#751).
func TestBatchesOfGeneratedKeys(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, sent := openCrates(t, target)

		t.Run("InsertMany", func(t *testing.T) {
			rows := crates("many", 250)

			n, err := db.Crates.InsertMany(ctx, rows, ant.BatchSize(100))
			require.NoError(t, err)
			require.EqualValues(t, 250, n)
			require.Equal(t, 3, sent.take())
			requireStored(t, db, rows)
		})

		t.Run("InsertMany that reads a default back", func(t *testing.T) {
			parent := &Crate{Name: "parent"}
			require.NoError(t, db.Crates.Insert(ctx, parent))
			sent.take()

			rows := make([]*CrateBag, 50)

			for i := range rows {
				rows[i] = &CrateBag{CrateID: parent.ID, Name: fmt.Sprintf("bag-%02d", i)}
			}

			rows[7].State = "old"

			_, err := db.CrateBags.InsertMany(ctx, rows)
			require.NoError(t, err)
			require.LessOrEqual(t, sent.take(), 2)

			for i, bag := range rows {
				stored, err := db.CrateBags.Find(ctx, bag.ID)
				require.NoError(t, err)
				require.Equal(t, stored, bag)
				require.Equal(t, i == 7, bag.State == "old", bag.Name)
			}
		})

		t.Run("InsertMany of rows with and without a key", func(t *testing.T) {
			if target.Name == "sqlserver" {
				t.Skip("refuses a value for an IDENTITY key")
			}

			rows := crates("mixed", 20)
			rows[3].ID, rows[11].ID = 900_003, 900_011

			_, err := db.Crates.InsertMany(ctx, rows)
			require.NoError(t, err)
			require.EqualValues(t, 900_003, rows[3].ID)
			requireStored(t, db, rows)
			sent.take()
		})

		t.Run("SaveChanges", func(t *testing.T) {
			session := ant.Session(db)
			rows := crates("saved", 30)

			for _, p := range rows {
				require.NoError(t, ant.Add(ctx, session, p))
			}

			require.NoError(t, session.SaveChanges(ctx))
			require.Equal(t, 1, sent.take())
			requireStored(t, db, rows)
		})

		t.Run("from several connections at once", func(t *testing.T) {
			var wg sync.WaitGroup

			all := make([][]*Crate, 6)
			errs := make([]error, len(all))

			for g := range all {
				all[g] = crates(fmt.Sprintf("worker%d", g), 400)

				wg.Go(func() {
					_, errs[g] = db.Crates.InsertMany(ctx, all[g], ant.BatchSize(50))
				})
			}

			wg.Wait()

			for g, rows := range all {
				require.NoError(t, errs[g])
				requireStored(t, db, rows)
			}
		})

		t.Run("a batch that fails gives no keys", func(t *testing.T) {
			rows := crates("failed", 10)

			require.NoError(t, db.Crates.Insert(ctx, &Crate{Name: "taken"}))

			_, err := ant.Raw[int](db, "CREATE UNIQUE INDEX crates_name ON crates (name)").Exec(ctx)
			require.NoError(t, err)

			rows[7].Name = "taken"

			_, err = db.Crates.InsertMany(ctx, rows, ant.BatchSize(5))
			require.Error(t, err)

			for _, p := range rows {
				require.Zero(t, p.ID)
			}
		})
	})
}

// The keys of a statement are apart by what the session says, and a table that
// promises no such keys takes its rows one at a time (#751).
func TestBatchesOfGeneratedKeysOnMySQL(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, sent := openCrates(t, target)

		exec := func(t *testing.T, on ant.Handle, query string) {
			t.Helper()

			_, err := ant.Raw[int](on, query).Exec(ctx)
			require.NoError(t, err)
			sent.take()
		}

		t.Run("a session with a step of 7", func(t *testing.T) {
			rows, saved := crates("step", 120), crates("step-saved", 20)

			err := db.Tx(ctx, func(tx *CrateDB) error {
				exec(t, tx, "SET SESSION auto_increment_increment = 7")

				defer exec(t, tx, "SET SESSION auto_increment_increment = 1")

				if _, err := tx.Crates.InsertMany(ctx, rows, ant.BatchSize(50)); err != nil {
					return err
				}

				require.Equal(t, 3, sent.take())

				session := ant.Session(tx)

				for _, p := range saved {
					require.NoError(t, ant.Add(ctx, session, p))
				}

				return session.SaveChanges(ctx)
			})
			require.NoError(t, err)
			require.EqualValues(t, 7, rows[1].ID-rows[0].ID)
			requireStored(t, db, append(rows, saved...))
		})

		t.Run("a trigger that writes a key of its own", func(t *testing.T) {
			exec(
				t,
				db,
				"CREATE TABLE crate_log (id BIGINT AUTO_INCREMENT PRIMARY KEY, crate BIGINT)",
			)

			exec(t, db, "INSERT INTO crate_log (id) VALUES (500000)")

			exec(t, db, `CREATE TRIGGER crates_log AFTER INSERT ON crates FOR EACH ROW
				INSERT INTO crate_log (crate) VALUES (NEW.id)`)

			defer exec(t, db, "DROP TABLE crate_log")
			defer exec(t, db, "DROP TRIGGER crates_log")

			rows := crates("logged", 20)

			_, err := db.Crates.InsertMany(ctx, rows)
			require.NoError(t, err)
			require.Equal(t, 1, sent.take())
			requireStored(t, db, rows)
		})

		oneByOne := func(t *testing.T, name string) {
			t.Helper()

			rows, saved := crates(name, 8), crates(name+"-saved", 8)

			_, err := db.Crates.InsertMany(ctx, rows)
			require.NoError(t, err)
			require.Equal(t, 8, sent.take())

			session := ant.Session(db)

			for _, p := range saved {
				require.NoError(t, ant.Add(ctx, session, p))
			}

			require.NoError(t, session.SaveChanges(ctx))
			require.Equal(t, 8, sent.take())
			requireStored(t, db, append(rows, saved...))
		}

		t.Run("a trigger that sets the key", func(t *testing.T) {
			exec(t, db, `CREATE TRIGGER crates_key BEFORE INSERT ON crates FOR EACH ROW
				SET NEW.id = 1000000 + CRC32(NEW.name)`)

			defer exec(t, db, "DROP TRIGGER crates_key")

			oneByOne(t, "keyed")
		})

		t.Run("a table that is not InnoDB's", func(t *testing.T) {
			exec(t, db, "SET FOREIGN_KEY_CHECKS = 0")
			exec(t, db, "DROP TABLE crate_bags")
			exec(t, db, "ALTER TABLE crates ENGINE = MyISAM")
			oneByOne(t, "myisam")
		})
	})
}

// A batch of one, as BatchSize(1) asks for, needs no step.
func TestBatchSizeOfOne(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql"}, func(t *testing.T, target testdb.Target) {
		db, sent := openCrates(t, target)
		rows := crates("one", 6)

		_, err := db.Crates.InsertMany(t.Context(), rows, ant.BatchSize(1))
		require.NoError(t, err)
		require.Equal(t, 6, sent.take())
		requireStored(t, db, rows)
	})
}
