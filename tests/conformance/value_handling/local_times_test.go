package value_handling

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres/pgxext"
	"github.com/skudra-go/ant/internal/testdb"
)

// Shift has columns that keep no zone, as tables taken over from another
// framework often do: timestamp, which holds an instant, and date, which holds
// a day.
type Shift struct {
	ID       int64
	At       time.Time
	Maybe    *time.Time
	Opt      sql.Null[time.Time]
	Legacy   sql.NullTime
	Breaks   []time.Time
	Day      time.Time
	MaybeDay *time.Time
	OptDay   sql.Null[time.Time]
	Days     []time.Time
}

func (Shift) Configure(b *ant.ModelBuilder[Shift]) {
	b.Key(&Shifts.ID).NotGenerated()
	b.Column(&Shifts.At).Type("timestamp")
	b.Column(&Shifts.Maybe).Type("timestamp")
	b.Column(&Shifts.Opt).Type("timestamp")
	b.Column(&Shifts.Legacy).Type("timestamp")
	b.Column(&Shifts.Breaks).Type("timestamp[]")
	b.Column(&Shifts.Day).Type("date")
	b.Column(&Shifts.MaybeDay).Type("DATE")
	b.Column(&Shifts.OptDay).Type("date").Sensitive()
	b.Column(&Shifts.Days).Type("date[]")
}

var Shifts = ant.Fields[Shift]()

// Holiday is keyed by its day.
type Holiday struct {
	Day    time.Time
	Name   string
	Visits []Visit
}

func (Holiday) Configure(b *ant.ModelBuilder[Holiday]) {
	b.Key(&Holidays.Day).NotGenerated()
	b.Column(&Holidays.Day).Type("date")
	b.HasMany(&Holidays.Visits).ForeignKey(&Visits.HolidayDay)
}

var Holidays = ant.Fields[Holiday]()

// Visit belongs to a Holiday.
type Visit struct {
	ID         int64
	HolidayDay time.Time
	Holiday    *Holiday
}

func (Visit) Configure(b *ant.ModelBuilder[Visit]) {
	b.Column(&Visits.HolidayDay).Type("date")
	b.BelongsTo(&Visits.Holiday).ForeignKey(&Visits.HolidayDay)
}

var Visits = ant.Fields[Visit]()

type ShiftDB struct {
	ant.Context
	Shifts   ant.Table[Shift]
	Holidays ant.Table[Holiday]
	Visits   ant.Table[Visit]
}

// east is three hours from UTC, so its midnight is the day before in UTC.
var east = time.FixedZone("UTC+3", 3*60*60)

func newShift(id int64) *Shift {
	at := time.Date(2026, 1, 2, 15, 4, 5, 0, east) // 12:04:05 UTC
	day := time.Date(2026, 1, 2, 0, 0, 0, 0, east) // 2026-01-01 21:00 UTC

	return &Shift{
		ID:       id,
		At:       at,
		Maybe:    &at,
		Opt:      sql.Null[time.Time]{V: at, Valid: true},
		Legacy:   sql.NullTime{Time: at, Valid: true},
		Breaks:   []time.Time{at, at.Add(time.Hour)},
		Day:      day,
		MaybeDay: &day,
		OptDay:   sql.Null[time.Time]{V: day, Valid: true},
		Days:     []time.Time{day, day.AddDate(0, 0, 1)},
	}
}

func openShifts(t *testing.T, target testdb.Target, options ...ant.Option) *ShiftDB {
	t.Helper()

	db, err := ant.Open[ShiftDB](t.Context(), target.Dialect, target.DSN, options...)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db
}

// A timestamp column of PostgreSQL drops the zone of the time it is given, so
// ant gives it every time in UTC, which is how it reads one back. A column
// declared date keeps the day the time shows (#721).
func TestLocalTimesInColumnsWithoutAZone(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openShifts(t, target)

		// stored checks what the row holds, past ant.
		stored := func(t *testing.T, id int64) {
			t.Helper()

			var times, days string

			require.NoError(t, target.DB.QueryRowContext(
				ctx,
				`SELECT
				concat_ws(' | ', at, maybe, opt, legacy, breaks),
				concat_ws(' | ', day, maybe_day, opt_day, days)
				FROM shifts WHERE id = $1`,
				id,
			).Scan(&times, &days))

			const at, day = "2026-01-02 12:04:05", "2026-01-02"
			require.Equal(
				t,
				at+" | "+at+" | "+at+" | "+at+
					` | {"2026-01-02 12:04:05","2026-01-02 13:04:05"}`,
				times,
			)

			require.Equal(t, day+" | "+day+" | "+day+" | {2026-01-02,2026-01-03}", days)
		}

		// clear puts another value in every column, for an update to replace.
		clear := func(t *testing.T, id int64) {
			t.Helper()

			_, err := target.DB.ExecContext(
				ctx,
				`UPDATE shifts SET at = 'epoch', maybe = NULL,
				opt = NULL, legacy = NULL, breaks = '{}', day = 'epoch', maybe_day = NULL,
				opt_day = NULL, days = '{}' WHERE id = $1`,
				id,
			)
			require.NoError(t, err)
		}

		t.Run("Insert", func(t *testing.T) {
			require.NoError(t, db.Shifts.Insert(ctx, newShift(1)))
			stored(t, 1)

			back, err := db.Shifts.NoTracking().Find(ctx, int64(1))
			require.NoError(t, err)
			require.True(t, newShift(1).At.Equal(back.At), "read %v", back.At)
			require.True(t, newShift(1).Breaks[1].Equal(back.Breaks[1]), "read %v", back.Breaks)
			require.Equal(t, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), back.Day)
		})

		t.Run("InsertMany", func(t *testing.T) {
			_, err := db.Shifts.InsertMany(ctx, []*Shift{newShift(2), newShift(3)})
			require.NoError(t, err)
			stored(t, 2)
			stored(t, 3)
		})

		t.Run("SaveChanges", func(t *testing.T) {
			db := openShifts(t, target, ant.WithTracking(true))
			require.NoError(t, ant.Add(ctx, db, newShift(4)))
			require.NoError(t, db.SaveChanges(ctx))
			stored(t, 4)

			clear(t, 4)

			db = openShifts(t, target, ant.WithTracking(true))
			row, err := db.Shifts.Find(ctx, int64(4))
			require.NoError(t, err)

			*row = *newShift(4)

			require.NoError(t, db.SaveChanges(ctx))
			stored(t, 4)
		})

		t.Run("Upsert", func(t *testing.T) {
			clear(t, 1)

			_, err := db.Shifts.Upsert(ctx, newShift(1), ant.OnConflict(&Shifts.ID))
			require.NoError(t, err)
			stored(t, 1)
		})

		t.Run("Update", func(t *testing.T) {
			clear(t, 1)

			s := newShift(1)
			_, err := db.Shifts.Where(ant.Eq(&Shifts.ID, int64(1))).Update(ctx,
				ant.Set(&Shifts.At, s.At),
				ant.Set(&Shifts.Maybe, s.Maybe),
				ant.Set(&Shifts.Opt, s.Opt),
				ant.Set(&Shifts.Legacy, s.Legacy),
				ant.Set(&Shifts.Breaks, s.Breaks),
				ant.Set(&Shifts.Day, s.Day),
				ant.Set(&Shifts.MaybeDay, s.MaybeDay),
				ant.Set(&Shifts.OptDay, s.OptDay),
				ant.Set(&Shifts.Days, s.Days))
			require.NoError(t, err)
			stored(t, 1)
		})

		t.Run("CASE and COALESCE", func(t *testing.T) {
			clear(t, 1)

			s := newShift(1)
			_, err := db.Shifts.Where(ant.Eq(&Shifts.ID, int64(1))).Update(ctx,
				ant.Set(&Shifts.At, s.At),
				ant.Set(&Shifts.Maybe, s.Maybe),
				ant.Set(&Shifts.Opt, s.Opt),
				ant.Set(&Shifts.Legacy, s.Legacy),
				ant.Set(&Shifts.Breaks, s.Breaks),
				ant.SetExpr(&Shifts.Day, ant.Case[time.Time]().
					When(ant.Eq(&Shifts.ID, int64(1)), s.Day).
					ElseExpr(ant.Col(&Shifts.Day))),
				ant.SetExpr(&Shifts.MaybeDay, ant.Coalesce(&Shifts.MaybeDay, s.MaybeDay)),
				ant.SetExpr(&Shifts.OptDay, ant.Case[sql.Null[time.Time]]().
					WhenExpr(ant.Ne(&Shifts.ID, int64(1)), ant.Col(&Shifts.OptDay)).
					Else(s.OptDay)),
				ant.Set(&Shifts.Days, s.Days))
			require.NoError(t, err)
			stored(t, 1)
		})

		t.Run("UpdateMany", func(t *testing.T) {
			clear(t, 1)

			_, err := db.Shifts.UpdateMany(
				ctx,
				[]*Shift{newShift(1)},
				ant.F(&Shifts.At),
				ant.F(&Shifts.Maybe),
				ant.F(&Shifts.Opt),
				ant.F(&Shifts.Legacy),
				ant.F(&Shifts.Breaks),
				ant.F(&Shifts.Day),
				ant.F(&Shifts.MaybeDay),
				ant.F(&Shifts.OptDay),
				ant.F(&Shifts.Days),
			)
			require.NoError(t, err)
			stored(t, 1)
		})

		t.Run("Copy", func(t *testing.T) {
			_, err := pgxext.Copy(ctx, db, []*Shift{newShift(5)})
			require.NoError(t, err)
			stored(t, 5)
		})

		t.Run("Raw", func(t *testing.T) {
			s := newShift(1)
			_, err := ant.Raw[int64](
				db,
				`UPDATE shifts SET at = ?, maybe = ?, opt = ?, legacy = ?, breaks = ? WHERE id = 1`,
				s.At,
				s.Maybe,
				s.Opt,
				s.Legacy,
				s.Breaks,
			).Exec(ctx)
			require.NoError(t, err)
			stored(t, 1)
		})

		t.Run("Batch", func(t *testing.T) {
			clear(t, 5)

			s := newShift(5)
			query, args, err := db.Shifts.Where(ant.Eq(&Shifts.ID, int64(5))).UpdateSQL(
				ctx,
				ant.Set(&Shifts.Day, s.Day),
				ant.Set(&Shifts.MaybeDay, s.MaybeDay),
				ant.Set(&Shifts.OptDay, s.OptDay),
				ant.Set(&Shifts.Days, s.Days),
			)

			batch := &pgxext.Batch{}
			batch.Add(query, args, err)

			batch.Exec(
				`UPDATE shifts SET at = $1, maybe = $2, opt = $3, legacy = $4, breaks = $5 WHERE id = 5`,
				s.At,
				s.Maybe,
				s.Opt,
				s.Legacy,
				s.Breaks,
			)

			_, err = batch.Send(ctx, db)
			require.NoError(t, err)
			stored(t, 5)

			_, err = target.DB.ExecContext(
				ctx,
				`UPDATE shifts SET at = 'epoch', maybe = NULL WHERE id = 5`,
			)
			require.NoError(t, err)

			named := &pgxext.Batch{}
			named.Exec(
				`UPDATE shifts SET at = @at WHERE id = 5`,
				pgx.NamedArgs{"at": s.At},
			)

			named.Exec(
				`UPDATE shifts SET maybe = @at WHERE id = 5`,
				pgx.StrictNamedArgs{"at": s.Maybe},
			)

			_, err = named.Send(ctx, db)
			require.NoError(t, err)
			stored(t, 5)
		})

		t.Run("conditions", func(t *testing.T) {
			s := newShift(1)
			noon, days := s.At, s.Day

			for name, cond := range map[string]ant.Cond{
				"Eq":                ant.Eq(&Shifts.At, noon),
				"Eq pointer":        ant.Eq(&Shifts.Maybe, &noon),
				"In":                ant.In(&Shifts.At, noon, noon.Add(time.Hour)),
				"Between":           ant.Between(&Shifts.At, noon, noon),
				"expression":        ant.Col(&Shifts.At).Eq(noon),
				"SQLCond":           ant.SQLCond("at = ?", noon),
				"SQLCond any":       ant.SQLCond("at = ANY(?)", []time.Time{noon}),
				"day Eq":            ant.Eq(&Shifts.Day, days),
				"day Eq at noon":    ant.Eq(&Shifts.Day, noon),
				"day Eq pointer":    ant.Eq(&Shifts.MaybeDay, &days),
				"day Eq hidden":     ant.Eq(&Shifts.OptDay, s.OptDay),
				"day Not Ne":        ant.Not(ant.Ne(&Shifts.MaybeDay, &days)),
				"day Gte":           ant.Gte(&Shifts.Day, days),
				"day Lte":           ant.Lte(&Shifts.Day, days),
				"day In":            ant.In(&Shifts.Day, days, days.AddDate(0, 0, 5)),
				"day In hidden":     ant.In(&Shifts.OptDay, s.OptDay),
				"day Between":       ant.Between(&Shifts.Day, days, days),
				"day Between hides": ant.Between(&Shifts.OptDay, s.OptDay, s.OptDay),
				"day expression":    ant.Col(&Shifts.Day).Eq(days),
				"day Coalesce":      ant.Coalesce(&Shifts.MaybeDay, &days).Eq(&days),
				"days Eq":           ant.Col(&Shifts.Days).Eq(s.Days),
			} {
				n, err := db.Shifts.Where(cond, ant.Eq(&Shifts.ID, int64(1))).Count(ctx)
				require.NoError(t, err, name)
				require.EqualValues(t, 1, n, name)
			}
		})
	})
}

// A day that is a key finds its row, whichever call the key goes through.
func TestLocalDayAsAKey(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := context.Background()
		db := openShifts(t, target, ant.WithTracking(true))
		day := time.Date(2026, 1, 2, 0, 0, 0, 0, east)

		holiday := &Holiday{Day: day, Name: "first"}
		require.NoError(t, ant.Add(ctx, db, holiday))
		require.NoError(t, db.SaveChanges(ctx))

		holiday.Name = "second"

		require.NoError(t, db.SaveChanges(ctx), "an update by the key as it was given")

		visit := &Visit{HolidayDay: day}
		require.NoError(t, db.Visits.Insert(ctx, visit))

		var stored string

		require.NoError(t, target.DB.QueryRowContext(
			ctx,
			`SELECT h.day || ' ' || v.holiday_day FROM holidays h, visits v`,
		).Scan(&stored))

		require.Equal(t, "2026-01-02 2026-01-02", stored)

		fresh := openShifts(t, target)

		found, err := fresh.Holidays.Find(ctx, day)
		require.NoError(t, err)
		require.Equal(t, "second", found.Name)

		found, err = fresh.Holidays.Find(ctx, day) // from the cache of plans
		require.NoError(t, err)
		require.Equal(t, "second", found.Name)

		found, err = fresh.Holidays.FindKey(ctx, day)
		require.NoError(t, err)
		require.Equal(t, "second", found.Name)

		n, err := ant.Related(fresh, found, &Holidays.Visits).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		sum, err := fresh.Holidays.
			Where(ant.MaxRelated(&Holidays.Visits, &Visits.HolidayDay).
				Eq(sql.Null[time.Time]{V: day, Valid: true})).
			Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, sum)

		third := &Holiday{Day: day, Name: "third"}
		changed, err := fresh.Holidays.UpdateMany(ctx, []*Holiday{third}, ant.F(&Holidays.Name))
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		third.Name = ""
		require.NoError(t, fresh.Holidays.Reload(ctx, third))
		require.Equal(t, "third", third.Name)

		require.NoError(t, fresh.Visits.DeleteByID(ctx, visit.ID))
		require.NoError(t, fresh.Holidays.DeleteByID(ctx, day))

		left, err := fresh.Holidays.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, left)
	})
}

// OnDay is a mixin that shows only the rows of one day, given as a local time.
type OnDay struct {
	Day time.Time
}

// ConfigureMixin implements ant.MixinConfigurer.
func (OnDay) ConfigureMixin(m *ant.Mixin) {
	m.Filter("day", func(context.Context) ant.Cond {
		return m.Eq("day", time.Date(2026, 1, 2, 0, 0, 0, 0, east))
	})
}

// Rota embeds it.
type Rota struct {
	ID int64
	OnDay
}

func (Rota) Configure(b *ant.ModelBuilder[Rota]) {
	b.Column(&Rotas.Day).Type("date")
}

var Rotas = ant.Fields[Rota]()

type RotaDB struct {
	ant.Context
	Rotas ant.Table[Rota]
}

// The filter of a mixin names its column by text, and compares a date as a day too.
func TestLocalDayInAMixin(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[RotaDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(t.Context()))

		// In UTC, so that a write that moved the day could not hide a filter that did.
		day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
		_, err = db.Rotas.InsertMany(t.Context(), []*Rota{
			{OnDay: OnDay{Day: day}},
			{OnDay: OnDay{Day: day.AddDate(0, 0, 1)}},
		})
		require.NoError(t, err)

		n, err := db.Rotas.Count(t.Context())
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}

// What a function gives from a date column is a day as well: an aggregate, one
// with a FILTER, and a window over the rows beside it.
func TestLocalDayFromAFunction(t *testing.T) {
	type result struct {
		Rows  int64
		Match sql.Null[int64]
	}

	results := ant.Fields[result]()

	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openShifts(t, target)

		first, second := newShift(1), newShift(2)
		second.Day = first.Day.AddDate(0, 0, 1)
		_, err := db.Shifts.InsertMany(ctx, []*Shift{first, second})
		require.NoError(t, err)

		// Past ant, so that a write that moved the days could not hide a condition
		// that did.
		_, err = target.DB.ExecContext(ctx, `UPDATE shifts SET day = DATE '2026-01-01' + id::int`)
		require.NoError(t, err)

		all := ant.Gt(&Shifts.ID, 0)

		null := func(day time.Time) sql.Null[time.Time] {
			return sql.Null[time.Time]{V: day, Valid: true}
		}

		for name, cond := range map[string]ant.Cond{
			"Min":      ant.Min(&Shifts.Day).Eq(first.Day),
			"Max":      ant.Max(&Shifts.Day).Eq(second.Day),
			"Filter":   ant.Max(&Shifts.Day).Filter(all).Eq(second.Day),
			"Nullable": ant.Nullable(ant.Max(&Shifts.Day)).Eq(null(second.Day)),
		} {
			got, err := ant.Project[result](
				db.Shifts.GroupBy(&Shifts.MaybeDay).Having(cond),
				ant.IntoExpr(&results.Rows, ant.Count()),
			).All(ctx)
			require.NoError(t, err, name)
			require.Equal(t, []result{{Rows: 2}}, got, name)
		}

		// The row whose window gives the day answers with its ID, the other with NULL.
		byID := ant.OrderedBy(ant.Col(&Shifts.ID).Asc())

		for name, tt := range map[string]struct {
			cond ant.Cond
			want int64
		}{
			"Lag":  {ant.Lag(&Shifts.Day).Over(byID).Eq(null(first.Day)), 2},
			"Lead": {ant.Lead(&Shifts.Day).Over(byID).Eq(null(second.Day)), 1},
			"Max":  {ant.Max(&Shifts.Day).Over(byID).Eq(first.Day), 1},
		} {
			got, err := ant.Project[result](
				db.Shifts.OrderBy(&Shifts.ID),
				ant.IntoExpr(
					&results.Match,
					ant.Case[int64]().WhenExpr(tt.cond, ant.Col(&Shifts.ID)).End(),
				),
			).All(ctx)
			require.NoError(t, err, name)

			matched := make([]int64, 0, len(got))

			for _, row := range got {
				if row.Match.Valid {
					matched = append(matched, row.Match.V)
				}
			}

			require.Equal(t, []int64{tt.want}, matched, name)
		}
	})
}
