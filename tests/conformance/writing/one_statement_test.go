package writing

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
)

// Drum has a key the application gives, and a weight that is never negative.
type Drum struct {
	ID     int64
	Weight int
}

// Drums is Drum's probe.
var Drums = ant.Fields[Drum]()

func (Drum) Configure(b *ant.ModelBuilder[Drum]) {
	b.Table("conf_drums")
	b.Key(&Drums.ID).NotGenerated()
	b.Check("weight_not_negative", "weight >= 0")
}

// Barrel is a Drum whose key the database generates.
type Barrel struct {
	ID     int64
	Weight int
}

func (Barrel) Configure(b *ant.ModelBuilder[Barrel]) { b.Table("conf_barrels") }

type DrumDB struct {
	ant.Context
	Drums   ant.Table[Drum]
	Barrels ant.Table[Barrel]
}

// verbs keeps the first word of each statement a context runs.
type verbs struct{ ran []string }

func (v *verbs) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	verb, _, _ := strings.Cut(strings.TrimSpace(s.SQL), " ")
	v.ran = append(v.ran, verb)

	return ctx, nil
}

func (*verbs) After(context.Context, *ant.Statement, ant.Outcome) {}

func (v *verbs) take() []string {
	ran := v.ran
	v.ran = nil

	return ran
}

func drums(ids ...int64) []*Drum {
	out := make([]*Drum, len(ids))

	for i, id := range ids {
		out[i] = &Drum{ID: id, Weight: int(id)}
	}

	return out
}

func openDrums(t *testing.T, target testdb.Target) (*DrumDB, *verbs) {
	t.Helper()

	seen := &verbs{}

	db, err := ant.Open[DrumDB](
		t.Context(),
		target.Dialect,
		target.DSN,
		ant.WithInterceptor(seen),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))
	seen.take()

	return db, seen
}

// A write of many rows that is one statement opens no transaction for it on
// PostgreSQL, where the statement writes every row or none by itself. The others
// don't promise that, so there it has one.
func TestAWriteOfOneStatementOpensNoTransaction(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, seen := openDrums(t, target)
		syntax := dialect.SyntaxOf(target.Dialect)

		in := func(verbs ...string) []string {
			return append(append([]string{"BEGIN"}, verbs...), "COMMIT")
		}

		alone := func(verb string) []string {
			if target.Name == "postgres" {
				return []string{verb}
			}

			return in(verb)
		}

		weights := func() []int {
			t.Helper()

			all, err := db.Drums.OrderBy(&Drums.ID).All(ctx)
			require.NoError(t, err)
			seen.take()

			out := make([]int, len(all))

			for i, c := range all {
				out[i] = c.Weight
			}

			return out
		}

		n, err := db.Drums.InsertMany(ctx, drums(1, 2, 3))
		require.NoError(t, err)
		require.EqualValues(t, 3, n)
		require.Equal(t, alone("INSERT"), seen.take())
		require.Equal(t, []int{1, 2, 3}, weights())

		// One row of the statement is refused, and none of them stays.
		_, err = db.Drums.InsertMany(ctx, drums(4, 5, 1))
		require.True(t, ant.IsUniqueViolation(err), "%v", err)
		seen.take()
		require.Equal(t, []int{1, 2, 3}, weights())

		// Two batches are two statements, and the first doesn't stay by itself.
		_, err = db.Drums.InsertMany(ctx, drums(4, 5, 6, 1), ant.BatchSize(2))
		require.True(t, ant.IsUniqueViolation(err), "%v", err)
		require.Equal(t, []string{"BEGIN", "INSERT", "INSERT", "ROLLBACK"}, seen.take())
		require.Equal(t, []int{1, 2, 3}, weights())

		// ant checks the keys the database gave, so the rows wait for that.
		_, err = db.Barrels.InsertMany(ctx, []*Barrel{{Weight: 1}, {Weight: 2}})
		require.NoError(t, err)
		require.Contains(t, seen.take(), "BEGIN")

		if dialect.Supports(target.Dialect, dialect.OnConflict) {
			rows := drums(2, 3, 4)
			for _, c := range rows {
				c.Weight += 10
			}

			_, err = db.Drums.InsertMany(ctx, rows, ant.WithConflict(ant.OnConflict(&Drums.ID)))
			require.NoError(t, err)

			require.Equal(t, alone("INSERT"), seen.take())
			require.Equal(t, []int{1, 12, 13, 14}, weights())

			_, err = db.Drums.Where(ant.Gt(&Drums.ID, int64(3))).Delete(ctx)
			require.NoError(t, err)
		}

		rows := drums(1, 2, 3)
		for _, c := range rows {
			c.Weight *= 100
		}

		n, err = db.Drums.UpdateMany(ctx, rows, ant.F(&Drums.Weight))
		require.NoError(t, err)
		require.EqualValues(t, 3, n)
		require.Equal(t, []int{100, 200, 300}, weights())

		seen.take()

		_, err = db.Drums.UpdateMany(ctx, drums(1, 2, 3), ant.F(&Drums.Weight))
		require.NoError(t, err)

		if syntax.UpdateFrom {
			require.Equal(t, alone("UPDATE"), seen.take())
		} else {
			require.Equal(t, in("UPDATE", "UPDATE", "UPDATE"), seen.take())
		}

		rows[0].Weight, rows[2].Weight = 7, -1

		_, err = db.Drums.UpdateMany(ctx, rows, ant.F(&Drums.Weight))
		require.True(t, ant.IsCheckViolation(err), "%v", err)
		require.Equal(t, []int{1, 2, 3}, weights())

		// The same row twice is two statements, so that the last one wins.
		_, err = db.Drums.UpdateMany(ctx, drums(1, 1), ant.F(&Drums.Weight))
		require.NoError(t, err)
		require.Equal(t, in("UPDATE", "UPDATE"), seen.take())
	})
}

// In a transaction the caller can handle the error of a write and go on, so the
// write takes a savepoint, even if it is one statement.
func TestAWriteOfOneStatementInATxTakesASavepoint(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, seen := openDrums(t, target)

		_, err := db.Drums.InsertMany(ctx, drums(1))
		require.NoError(t, err)
		seen.take()

		require.NoError(t, db.Tx(ctx, func(tx *DrumDB) error {
			_, err := tx.Drums.InsertMany(ctx, drums(2, 1))
			require.True(t, ant.IsUniqueViolation(err), "%v", err)

			bad := drums(1, 3)
			bad[0].Weight = -1

			_, err = tx.Drums.UpdateMany(ctx, bad, ant.F(&Drums.Weight))
			require.True(t, ant.IsCheckViolation(err), "%v", err)

			// Bound to the transaction by its context, a write on db is in it too.
			_, err = db.Drums.InsertMany(ant.InTx(ctx, tx), drums(3, 1))
			require.True(t, ant.IsUniqueViolation(err), "%v", err)

			_, err = tx.Drums.InsertMany(ctx, drums(4, 5))

			return err
		}))

		n, err := db.Drums.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 3, n)
	})
}

// A trigger that drops a row leaves InsertMany a key too few. It can't tell whose
// it is, so it returns an error, and the other rows don't stay.
func TestInsertManyUnderATriggerThatDropsARow(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, _ := openDrums(t, target)

		for _, ddl := range []string{
			`CREATE FUNCTION no_empty_barrel() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				RETURN CASE WHEN NEW.weight > 0 THEN NEW END;
			END $$`,
			`CREATE TRIGGER no_empty_barrel BEFORE INSERT ON conf_barrels
				FOR EACH ROW EXECUTE FUNCTION no_empty_barrel()`,
		} {
			_, err := target.DB.ExecContext(ctx, ddl)
			require.NoError(t, err)
		}

		_, err := db.Barrels.InsertMany(ctx, []*Barrel{{Weight: 1}, {}, {Weight: 2}})
		require.ErrorContains(t, err, "returned 2 keys for 3 rows")

		n, err := db.Barrels.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, n)
	})
}

// A trigger can refuse a row and leave those the statement wrote before it: with
// RAISERROR on SQL Server, and with RAISE(FAIL) on SQLite. A write that returns an
// error leaves none (#838).
func TestARowATriggerRefusesLeavesNoOtherRow(t *testing.T) {
	triggers := map[string][]string{
		"postgres": {
			`CREATE FUNCTION heavy_drum() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF NEW.weight > 100 THEN RAISE EXCEPTION 'too heavy'; END IF;
				RETURN NEW;
			END $$`,
			`CREATE TRIGGER heavy_drum AFTER INSERT OR UPDATE ON conf_drums
				FOR EACH ROW EXECUTE FUNCTION heavy_drum()`,
		},
		"mysql": {
			`CREATE TRIGGER heavy_drum_i AFTER INSERT ON conf_drums FOR EACH ROW
				IF NEW.weight > 100 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'too heavy'; END IF`,
			`CREATE TRIGGER heavy_drum_u AFTER UPDATE ON conf_drums FOR EACH ROW
				IF NEW.weight > 100 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'too heavy'; END IF`,
		},
		"sqlite": {
			`CREATE TRIGGER heavy_drum_i AFTER INSERT ON conf_drums WHEN NEW.weight > 100
				BEGIN SELECT RAISE(FAIL, 'too heavy'); END`,
			`CREATE TRIGGER heavy_drum_u AFTER UPDATE ON conf_drums WHEN NEW.weight > 100
				BEGIN SELECT RAISE(FAIL, 'too heavy'); END`,
		},
		"sqlserver": {
			`CREATE TRIGGER heavy_drum ON conf_drums AFTER INSERT, UPDATE AS
				IF EXISTS (SELECT 1 FROM inserted WHERE weight > 100) RAISERROR('too heavy', 16, 1)`,
		},
	}
	triggers["mariadb"] = triggers["mysql"]

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, _ := openDrums(t, target)

		_, err := db.Drums.InsertMany(ctx, drums(1, 2, 3))
		require.NoError(t, err)

		for _, ddl := range triggers[target.Name] {
			_, err := target.DB.ExecContext(ctx, ddl)
			require.NoError(t, err)
		}

		unchanged := func(err error) {
			t.Helper()

			require.ErrorContains(t, err, "too heavy")

			all, err := db.Drums.OrderBy(&Drums.ID).All(ctx)
			require.NoError(t, err)
			require.Len(t, all, 3)

			for _, d := range all {
				require.EqualValues(t, d.ID, d.Weight)
			}
		}

		_, err = db.Drums.InsertMany(ctx, drums(11, 500, 13))
		unchanged(err)

		if dialect.Supports(target.Dialect, dialect.OnConflict) {
			rows := drums(1, 500, 13)
			rows[0].Weight = 50

			_, err = db.Drums.InsertMany(ctx, rows, ant.WithConflict(ant.OnConflict(&Drums.ID)))
			unchanged(err)
		}

		rows := drums(1, 2, 3)
		rows[0].Weight, rows[1].Weight, rows[2].Weight = 50, 500, 70

		_, err = db.Drums.UpdateMany(ctx, rows, ant.F(&Drums.Weight))
		unchanged(err)
	})
}

// Whether a write fits one statement can depend on what the model's filters bind.
// One that doesn't gets its transaction.
func TestAWriteThatIsSplitOpensATransaction(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		seen := &verbs{}

		db, err := ant.Open[PalletDB](
			t.Context(),
			target.Dialect,
			target.DSN,
			ant.WithInterceptor(seen),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(t.Context()))

		pallets := make([]*Pallet, 21_800)
		for i := range pallets {
			pallets[i] = &Pallet{ID: int64(i + 1), Name: "stored"}
		}

		// The rows bind three values each, and the filter has what is left.
		most := dialect.SyntaxOf(target.Dialect).ParameterLimit() - 3*len(pallets)

		for docks, want := range map[int][]string{
			most:     {"INSERT"},
			most + 1: {"BEGIN", "INSERT", "INSERT", "COMMIT"},
		} {
			seen.take()

			ctx := context.WithValue(t.Context(), docksKey{}, docks-1)

			_, err = db.Pallets.InsertMany(
				context.WithValue(ctx, apartKey{}, true),
				pallets,
				ant.WithConflict(ant.OnConflict(&Pallets.ID)),
				ant.BatchSize(len(pallets)),
			)
			require.NoError(t, err)
			require.Equal(t, want, seen.take(), "%d docks", docks)
		}
	})
}
