package writing

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Seat has a unique place, and a price that is never negative.
type Seat struct {
	ID    int64
	Place int64 `ant:"unique"`
	Price int64
	Note  *string
}

func (Seat) Configure(b *ant.ModelBuilder[Seat]) {
	b.Check("price_not_negative", "price >= 0")
}

// Seats is Seat's probe.
var Seats = ant.Fields[Seat]()

// Badge has a text key, which its column compares as a uuid where it can.
type Badge struct {
	ID    string
	Level int64
}

func (Badge) Configure(b *ant.ModelBuilder[Badge]) {
	b.Key(&Badges.ID)
	b.Column(&Badges.ID).Type("uuid")
}

// Badges is Badge's probe.
var Badges = ant.Fields[Badge]()

// SeatDB holds seats.
type SeatDB struct {
	ant.Context
	Seats ant.Table[Seat]
}

// BadgeDB holds badges.
type BadgeDB struct {
	ant.Context
	Badges ant.Table[Badge]
}

// updateCount counts the UPDATE statements a context runs.
type updateCount struct{ n atomic.Int64 }

func (u *updateCount) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if strings.HasPrefix(s.SQL, "UPDATE") {
		u.n.Add(1)
	}

	return ctx, nil
}

func (*updateCount) After(context.Context, *ant.Statement, ant.Outcome) {}

func openSeats(
	t *testing.T,
	target fixture.Target,
	n int,
	options ...ant.Option,
) (*SeatDB, *updateCount, []*Seat) {
	t.Helper()

	seen := &updateCount{}
	db := fixture.Open[SeatDB](t, target, append(options, ant.WithInterceptor(seen))...)
	require.NoError(t, db.EnsureCreated(t.Context()))
	require.NoError(t, db.Seats.Truncate(t.Context()))

	seats := make([]*Seat, n)
	for i := range seats {
		seats[i] = &Seat{Place: int64(i + 1), Price: 10}
	}

	_, err := db.Seats.InsertMany(t.Context(), seats)
	require.NoError(t, err)

	stored, err := db.Seats.OrderBy(&Seats.ID).All(t.Context())
	require.NoError(t, err)

	return db, seen, stored
}

func prices(t *testing.T, db *SeatDB) []int64 {
	t.Helper()

	seats, err := db.Seats.OrderBy(&Seats.ID).All(t.Context())
	require.NoError(t, err)

	out := make([]int64, len(seats))

	for i, s := range seats {
		out[i] = s.Price
	}

	return out
}

// UpdateMany writes up to 200 rows in one UPDATE on PostgreSQL and SQLite, each
// with the values of its own entity.
func TestUpdateManySharesAnUpdate(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		shares := dialect.SyntaxOf(target.Dialect).UpdateFrom

		// statements is how many UPDATEs write n rows in so many parts.
		statements := func(parts, n int) int64 {
			if shares {
				return int64(parts)
			}

			return int64(n)
		}

		t.Run("many rows", func(t *testing.T) {
			db, seen, seats := openSeats(t, target, 450)
			want := make([]int64, len(seats))

			for i, s := range seats {
				s.Price = int64(1000 + i)
				want[i] = s.Price

				if i%2 == 0 {
					s.Note = new(fmt.Sprint("note ", i))
				}
			}

			n, err := db.Seats.UpdateMany(ctx, seats, ant.F(&Seats.Price), ant.F(&Seats.Note))
			require.NoError(t, err)
			require.EqualValues(t, 450, n)
			require.Equal(t, statements(3, 450), seen.n.Load())
			require.Equal(t, want, prices(t, db))

			got, err := db.Seats.Find(ctx, seats[2].ID)
			require.NoError(t, err)
			require.Equal(t, "note 2", *got.Note)

			got, err = db.Seats.Find(ctx, seats[3].ID)
			require.NoError(t, err)
			require.Nil(t, got.Note)
		})

		t.Run("the last of two entities for a row wins", func(t *testing.T) {
			db, _, seats := openSeats(t, target, 3)
			id := seats[0].ID

			n, err := db.Seats.UpdateMany(
				ctx,
				[]*Seat{{ID: id, Price: 1}, {ID: seats[1].ID, Price: 2}, {ID: id, Price: 3}},
				ant.F(&Seats.Price),
			)
			require.NoError(t, err)
			require.EqualValues(t, 3, n)
			require.Equal(t, []int64{3, 2, 10}, prices(t, db))
		})

		t.Run("a row that is not there", func(t *testing.T) {
			db, _, seats := openSeats(t, target, 2)

			n, err := db.Seats.UpdateMany(
				ctx,
				[]*Seat{{ID: 9999, Price: 1}, {ID: seats[1].ID, Price: 2}, {Price: 3}},
				ant.F(&Seats.Price),
			)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
			require.Equal(t, []int64{10, 2}, prices(t, db))
		})

		// Each seat moves to the place the one before it left.
		t.Run("a unique column", func(t *testing.T) {
			db, seen, seats := openSeats(t, target, 50)
			moved := make([]*Seat, 0, len(seats))

			for i := len(seats) - 1; i >= 0; i-- {
				seats[i].Place++
				moved = append(moved, seats[i])
			}

			n, err := db.Seats.UpdateMany(ctx, moved, ant.F(&Seats.Place))
			require.NoError(t, err)
			require.EqualValues(t, 50, n)
			require.EqualValues(t, 50, seen.n.Load(), "each row goes alone")
		})

		t.Run("a failure undoes every statement", func(t *testing.T) {
			db, _, seats := openSeats(t, target, 250)
			before := prices(t, db)

			for _, s := range seats {
				s.Price = 1
			}

			seats[230].Price = -1

			_, err := db.Seats.UpdateMany(ctx, seats, ant.F(&Seats.Price))
			require.Error(t, err)
			require.Equal(t, before, prices(t, db))
		})

		t.Run("without a transaction, rows before a failure stay", func(t *testing.T) {
			db, _, seats := openSeats(t, target, 3, ant.WithoutAutoTx())
			seats[0].Price, seats[1].Price, seats[2].Price = 1, -1, 3

			_, err := db.Seats.UpdateMany(ctx, seats, ant.F(&Seats.Price))
			require.Error(t, err)
			require.Equal(t, []int64{1, 10, 10}, prices(t, db))
		})
	})
}

// Two keys that differ in Go can name one row, as a uuid written in both cases does.
func TestUpdateManyOfARowNamedTwice(t *testing.T) {
	reason := "only PostgreSQL compares a text key as a uuid"

	fixture.Postgres(t, reason, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[BadgeDB](t, target)
		require.NoError(t, db.EnsureCreated(ctx))

		const id, other = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", "b0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"

		_, err := db.Badges.InsertMany(ctx, []*Badge{{ID: id}, {ID: other}})
		require.NoError(t, err)

		n, err := db.Badges.UpdateMany(
			ctx,
			[]*Badge{
				{ID: id, Level: 1},
				{ID: other, Level: 2},
				{ID: strings.ToUpper(id), Level: 3},
				{ID: "{" + strings.ReplaceAll(id, "-", "") + "}", Level: 4},
			},
			ant.F(&Badges.Level),
		)
		require.NoError(t, err)
		require.EqualValues(t, 4, n)

		got, err := db.Badges.Find(ctx, id)
		require.NoError(t, err)
		require.EqualValues(t, 4, got.Level)
	})
}

// A BEFORE trigger that writes to another row of the call makes PostgreSQL refuse
// the UPDATE they share, and each row is then written by itself.
func TestUpdateManyUnderATriggerThatWritesToAnotherRow(t *testing.T) {
	reason := "only PostgreSQL refuses an UPDATE for what its trigger did"

	fixture.Postgres(t, reason, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db, _, seats := openSeats(t, target, 4)

		_, err := ant.Raw[any](db, `
			CREATE FUNCTION one_free_seat() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF NEW.price = 0 AND OLD.price <> 0 THEN
					UPDATE seats SET price = 5 WHERE price = 0 AND id <> NEW.id;
				END IF;

				RETURN NEW;
			END $$`).Exec(ctx)
		require.NoError(t, err)

		_, err = ant.Raw[any](db, `CREATE TRIGGER one_free_seat BEFORE UPDATE ON seats
			FOR EACH ROW EXECUTE FUNCTION one_free_seat()`).Exec(ctx)
		require.NoError(t, err)

		free := func(i int) []*Seat {
			out := make([]*Seat, len(seats))

			for j, s := range seats {
				out[j] = &Seat{ID: s.ID, Price: 7}
			}

			out[i].Price = 0

			return out
		}

		n, err := db.Seats.UpdateMany(ctx, free(3), ant.F(&Seats.Price))
		require.NoError(t, err)
		require.EqualValues(t, 4, n)
		require.Equal(t, []int64{7, 7, 7, 0}, prices(t, db))

		// Seat 4 was the free one, and the trigger takes that from it before the
		// statement reaches it.
		n, err = db.Seats.UpdateMany(ctx, free(0), ant.F(&Seats.Price))
		require.NoError(t, err)
		require.EqualValues(t, 4, n)
		require.Equal(t, []int64{0, 7, 7, 7}, prices(t, db))

		// In a transaction of the caller's, what it did before stays.
		err = db.Tx(ctx, func(tx *SeatDB) error {
			_, err := tx.Seats.Where(ant.Eq(&Seats.ID, seats[1].ID)).
				Update(ctx, ant.Set(&Seats.Note, new("kept")))
			if err != nil {
				return err
			}

			_, err = tx.Seats.UpdateMany(ctx, free(3), ant.F(&Seats.Price))
			if err != nil {
				return err
			}

			_, err = tx.Seats.UpdateMany(ctx, free(0), ant.F(&Seats.Price))

			return err
		})
		require.NoError(t, err)
		require.Equal(t, []int64{0, 7, 7, 7}, prices(t, db))

		got, err := db.Seats.Find(ctx, seats[1].ID)
		require.NoError(t, err)
		require.Equal(t, "kept", *got.Note)
	})
}
