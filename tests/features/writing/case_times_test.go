package writing

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Showing keeps its times in columns with no time zone.
type Showing struct {
	ID    int64
	At    time.Time
	Day   time.Time
	Zoned time.Time
	Whole time.Time
	Seats int
}

// Showings is Showing's probe.
var Showings = ant.Fields[Showing]()

func (Showing) Configure(b *ant.ModelBuilder[Showing]) {
	b.Table("showings")
	b.Column(&Showings.At).Type("timestamp")
	b.Column(&Showings.Day).Type("date")
	b.Column(&Showings.Zoned).Type("timestamptz")
	b.Column(&Showings.Whole).Type("timestamp(0)")
	b.Column(&Showings.Seats).Type("smallint")
}

// Hall is a source of new showings.
type Hall struct {
	ID    int64
	Seats int
}

// Halls is Hall's probe.
var Halls = ant.Fields[Hall]()

// ShowingDB holds them.
type ShowingDB struct {
	ant.Context
	Showings ant.Table[Showing]
	Halls    ant.Table[Hall]
}

const showingDDL = `CREATE TABLE showings (
	id BIGSERIAL PRIMARY KEY,
	at TIMESTAMP NOT NULL,
	day DATE NOT NULL,
	zoned TIMESTAMPTZ NOT NULL,
	whole TIMESTAMP(0) NOT NULL DEFAULT '2020-01-01',
	seats SMALLINT NOT NULL
);
CREATE TABLE halls (id BIGSERIAL PRIMARY KEY, seats BIGINT NOT NULL)`

// A CASE writes and compares the time it holds, whatever the time zone of the
// session. As a timestamptz, it went into a timestamp or a date column by that
// zone: 15:00 became 03:00, and a midnight the day before (#768).
func TestCaseIntoColumnsWithoutAZone(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		f := Showings

		// 12 hours behind UTC, on every connection of the pool.
		target.DSN += "&timezone=Etc/GMT%2B12"
		db := fixture.OpenWith[ShowingDB](t, target, showingDDL)

		old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		at := time.Date(2026, 1, 2, 20, 0, 0, 0, time.FixedZone("east", 5*3600))
		// A midnight east of Greenwich, which is the day before in UTC.
		day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.FixedZone("east", 9*3600))

		first := &Showing{
			At:    old,
			Day:   old,
			Zoned: old,
			Seats: 1,
		}
		require.NoError(t, db.Showings.Insert(ctx, first))

		pick := func(v time.Time) ant.Expr[time.Time] {
			return ant.Case[time.Time]().When(ant.Gt(&f.Seats, 0), v).Else(old)
		}

		seats := ant.Case[int]().When(ant.Gt(&f.Seats, 0), 5).Else(0)

		check := func(t *testing.T, id int64) {
			t.Helper()

			got, err := db.Showings.NoTracking().Find(ctx, id)
			require.NoError(t, err)
			require.Equal(t, "2026-01-02 15:00", got.At.Format("2006-01-02 15:04"))
			require.Equal(t, "2026-01-02", got.Day.Format(time.DateOnly))
			require.True(t, at.Equal(got.Zoned), "%v", got.Zoned)
			require.Equal(t, 5, got.Seats)
		}

		t.Run("SetExpr", func(t *testing.T) {
			_, err := db.Showings.Where(ant.Eq(&f.ID, first.ID)).Update(ctx,
				ant.SetExpr(&f.At, pick(at)),
				ant.SetExpr(&f.Day, pick(day)),
				ant.SetExpr(&f.Zoned, pick(at)),
				ant.SetExpr(&f.Seats, seats),
			)
			require.NoError(t, err)
			check(t, first.ID)
		})

		t.Run("SetExpr with a CASE in a CASE", func(t *testing.T) {
			row := &Showing{
				At:    old,
				Day:   old,
				Zoned: at,
				Seats: 5,
			}
			require.NoError(t, db.Showings.Insert(ctx, row))

			nested := func(v time.Time) ant.Expr[time.Time] {
				return ant.Case[time.Time]().
					When(ant.Lt(&f.Seats, 0), old).
					ElseExpr(pick(v))
			}

			_, err := db.Showings.Where(ant.Eq(&f.ID, row.ID)).Update(ctx,
				ant.SetExpr(&f.At, nested(at)),
				ant.SetExpr(&f.Day, nested(day)),
			)
			require.NoError(t, err)
			check(t, row.ID)
		})

		t.Run("InsertFrom", func(t *testing.T) {
			n, err := db.Showings.InsertFrom(ctx, ant.Project[Showing](
				db.Showings.Where(ant.Eq(&f.ID, first.ID)),
				ant.IntoExpr(&f.At, pick(at)),
				ant.IntoExpr(&f.Day, pick(day)),
				ant.IntoExpr(&f.Zoned, pick(at)),
				ant.IntoExpr(&f.Seats, seats),
			))
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			last, err := db.Showings.NoTracking().OrderByDesc(&f.ID).First(ctx)
			require.NoError(t, err)
			check(t, last.ID)
		})

		t.Run("Merge", func(t *testing.T) {
			g := Halls
			require.NoError(t, db.Halls.Insert(ctx, &Hall{Seats: 100}))

			big := func(v time.Time) ant.Expr[time.Time] {
				return ant.Case[time.Time]().When(ant.Gt(&g.Seats, 50), v).Else(old)
			}

			n, err := ant.Merge(&db.Showings, db.Halls.Query(), ant.Lt(&f.ID, 0)).WhenNotMatched(
				ant.IntoExpr(&f.At, big(at)),
				ant.IntoExpr(&f.Day, big(day)),
				ant.IntoExpr(&f.Zoned, big(at)),
				ant.IntoExpr(&f.Seats, ant.Case[int]().When(ant.Gt(&g.Seats, 50), 5).Else(0)),
			).Exec(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			last, err := db.Showings.NoTracking().OrderByDesc(&f.ID).First(ctx)
			require.NoError(t, err)
			check(t, last.ID)
		})

		t.Run("a comparison", func(t *testing.T) {
			row := &Showing{
				At:    at,
				Day:   day,
				Zoned: at,
				Whole: at,
				Seats: 7,
			}
			require.NoError(t, db.Showings.Insert(ctx, row))

			seven := ant.Case[int]().When(ant.Gt(&f.Seats, 0), 7).Else(0)
			half := at.Add(400 * time.Millisecond)

			for name, tt := range map[string]struct {
				cond ant.Cond
				want int64
			}{
				"timestamp":              {ant.Col(&f.At).EqExpr(pick(at)), 1},
				"timestamp on the right": {pick(at).EqExpr(ant.Col(&f.At)), 1},
				"another timestamp":      {ant.Col(&f.At).EqExpr(pick(at.Add(time.Hour))), 0},
				"timestamp before":       {ant.Col(&f.At).LtExpr(pick(at.Add(time.Minute))), 1},
				"timestamp after":        {ant.Col(&f.At).GtExpr(pick(at.Add(-time.Minute))), 1},
				"date":                   {ant.Col(&f.Day).EqExpr(pick(day)), 1},
				"date on the right":      {pick(day).EqExpr(ant.Col(&f.Day)), 1},
				"another date":           {ant.Col(&f.Day).EqExpr(pick(day.AddDate(0, 0, 1))), 0},
				"COALESCE":               {ant.Coalesce(&f.At, old).EqExpr(pick(at)), 1},
				"timestamptz":            {ant.Col(&f.Zoned).EqExpr(pick(at)), 1},
				"smallint":               {ant.Col(&f.Seats).EqExpr(seven), 1},
				"timestamp(0)":           {ant.Col(&f.Whole).EqExpr(pick(at)), 1},
				// Rounded to the precision of the column, it would match.
				"timestamp(0) and a fraction": {ant.Col(&f.Whole).EqExpr(pick(half)), 0},
			} {
				n, err := db.Showings.Where(ant.Eq(&f.ID, row.ID), tt.cond).Count(ctx)
				require.NoError(t, err, name)
				require.Equal(t, tt.want, n, name)
			}

			latest, err := ant.Project[Hall](
				db.Showings.Where(ant.Eq(&f.ID, row.ID)).GroupBy(&f.ID).
					Having(ant.Max(&f.At).EqExpr(ant.Case[time.Time]().
						When(ant.Gt(&f.ID, 0), at).Else(old))),
				ant.Into(&Halls.ID, &f.ID),
			).All(ctx)
			require.NoError(t, err)
			require.Len(t, latest, 1)
		})

		t.Run("a column it returns", func(t *testing.T) {
			type picked struct{ At time.Time }

			rows, err := ant.Project[picked](
				db.Showings.Where(ant.Eq(&f.ID, first.ID)),
				ant.IntoExpr(&ant.Fields[picked]().At, pick(at)),
			).All(ctx)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.True(t, at.Equal(rows[0].At), "%v", rows[0].At)
		})

		// Where ant can't tell what column the time meets, PostgreSQL refuses it.
		// A cast there would run, and store or find another time.
		t.Run("inside another function", func(t *testing.T) {
			inner := ant.Func[time.Time]("COALESCE", pick(at))
			row := db.Showings.Where(ant.Eq(&f.ID, first.ID))

			_, err := row.Update(ctx, ant.SetExpr(&f.At, inner))
			require.Error(t, err)

			_, err = row.Where(ant.Col(&f.At).EqExpr(inner)).Count(ctx)
			require.Error(t, err)

			check(t, first.ID)
		})
	})
}
