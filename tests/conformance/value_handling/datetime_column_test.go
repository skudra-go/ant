package value_handling

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type (
	// DatetimeOrder has the time columns of an older SQL Server schema.
	DatetimeOrder struct {
		ID     int64
		Title  string
		At     time.Time
		Paid   *time.Time
		Sent   sql.Null[time.Time]
		Secret time.Time
		Seen   time.Time `ant:"token"`
	}

	// DatetimeShift has a datetime in its key.
	DatetimeShift struct {
		Worker int64
		Start  time.Time
		Note   string
	}
)

var (
	DatetimeOrders = ant.Fields[DatetimeOrder]()
	DatetimeShifts = ant.Fields[DatetimeShift]()
)

func (DatetimeOrder) Configure(b *ant.ModelBuilder[DatetimeOrder]) {
	b.Table("conf_datetime_orders")
	b.Key(&DatetimeOrders.ID).NotGenerated()
	b.Column(&DatetimeOrders.At).Type("datetime")
	b.Column(&DatetimeOrders.Paid).Type("DATETIME")
	b.Column(&DatetimeOrders.Sent).Type("datetime")
	b.Column(&DatetimeOrders.Secret).Type("datetime").Sensitive()
	b.Column(&DatetimeOrders.Seen).Type("datetime")
}

func (DatetimeShift) Configure(b *ant.ModelBuilder[DatetimeShift]) {
	b.Table("conf_datetime_shifts")
	b.CompositeKey(ant.F(&DatetimeShifts.Worker), ant.F(&DatetimeShifts.Start))
	b.Column(&DatetimeShifts.Start).Type("datetime")
}

type datetimeDB struct {
	ant.Context
	Orders ant.Table[DatetimeOrder]
	Shifts ant.Table[DatetimeShift]
}

func openDatetimes(t *testing.T, target testdb.Target) *datetimeDB {
	t.Helper()

	db, err := ant.Open[datetimeDB](t.Context(), target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db
}

func datetimeOrder(id int64, at time.Time) *DatetimeOrder {
	return &DatetimeOrder{
		ID:     id,
		Title:  "order",
		At:     at,
		Paid:   &at,
		Sent:   sql.Null[time.Time]{V: at, Valid: true},
		Secret: at,
		Seen:   at,
	}
}

// SQL Server keeps a datetime in steps of a 300th of a second, and widens .003 to
// .0033333 beside a more precise time. A time read from such a column still finds
// its row in every condition (#842).
func TestTimesReadFromADatetimeFindTheirRow(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		start := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)

		for i, ms := range []int{0, 3, 7, 10} {
			order := datetimeOrder(int64(i+1), start.Add(time.Duration(ms)*time.Millisecond))
			require.NoError(t, db.Orders.Insert(ctx, order))
		}

		at := &DatetimeOrders.At

		for id, ms := range map[int64]int{2: 3, 3: 7} {
			o, err := db.Orders.Find(ctx, id)
			require.NoError(t, err)
			require.Equal(t, start.Add(time.Duration(ms)*time.Millisecond), o.At.UTC())

			elsewhere := o.At.In(time.FixedZone("UTC+3", 3*60*60))

			for name, tt := range map[string]struct {
				cond ant.Cond
				want int64
			}{
				"Eq":               {ant.Eq(at, o.At), 1},
				"Eq in a zone":     {ant.Eq(at, elsewhere), 1},
				"Eq of a pointer":  {ant.Eq(&DatetimeOrders.Paid, o.Paid), 1},
				"Eq of a sql.Null": {ant.Eq(&DatetimeOrders.Sent, o.Sent), 1},
				"Eq of a secret":   {ant.Eq(&DatetimeOrders.Secret, o.Secret), 1},
				"Ne":               {ant.Ne(at, o.At), 3},
				"Gt":               {ant.Gt(at, o.At), 4 - id},
				"Gte":              {ant.Gte(at, o.At), 5 - id},
				"Lt":               {ant.Lt(at, o.At), id - 1},
				"Lte":              {ant.Lte(at, o.At), id},
				"In":               {ant.In(at, o.At, start.Add(time.Microsecond)), 1},
				"NotIn":            {ant.NotIn(at, o.At), 3},
				"Between":          {ant.Between(at, o.At, o.At), 1},
				"Col":              {ant.Col(at).Eq(o.At), 1},
				"Coalesce": {
					ant.Coalesce(&DatetimeOrders.Paid, &o.At).Eq(&o.At),
					1,
				},
			} {
				n, err := db.Orders.Where(tt.cond).Count(ctx)
				require.NoError(t, err, name)
				require.Equal(t, tt.want, n, "%s at .%03d", name, ms)
			}
		}
	})
}

// A time that no datetime holds is compared as it is: rounded to the column's
// steps, the last millisecond of a day would be the midnight after it, and the zero
// time is before the first datetime, which SQL Server refuses.
func TestTimesBetweenTheStepsOfADatetimeAreNotRounded(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		midnight := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)

		require.NoError(t, db.Orders.Insert(ctx, datetimeOrder(1, midnight.Add(-time.Second))))
		require.NoError(t, db.Orders.Insert(ctx, datetimeOrder(2, midnight)))

		for name, tt := range map[string]struct {
			cond ant.Cond
			want int64
		}{
			"the last millisecond of a day": {
				ant.Lte(&DatetimeOrders.At, midnight.Add(-time.Millisecond)),
				1,
			},
			"a nanosecond after": {ant.Gt(&DatetimeOrders.At, midnight.Add(time.Nanosecond)), 0},
			"the zero time":      {ant.Gt(&DatetimeOrders.At, time.Time{}), 2},
			"before year 1753": {
				ant.Gt(&DatetimeOrders.At, time.Date(1752, 12, 31, 0, 0, 0, 0, time.UTC)),
				2,
			},
			"the first datetime": {
				ant.Gt(&DatetimeOrders.At, time.Date(1753, 1, 1, 0, 0, 0, 0, time.UTC)),
				2,
			},
			"the last datetime": {
				ant.Lt(&DatetimeOrders.At, time.Date(9999, 12, 31, 23, 59, 59, 997e6, time.UTC)),
				2,
			},
		} {
			n, err := db.Orders.Where(tt.cond).Count(ctx)
			require.NoError(t, err, name)
			require.Equal(t, tt.want, n, name)
		}
	})
}

// A datetime in a key or a concurrency token finds the row it was read from, in
// one-row writes and in the ones SaveChanges sends together (#842).
func TestWritesFindTheRowOfADatetime(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		start := time.Date(2026, 1, 2, 10, 0, 0, 3e6, time.UTC)

		shifts := make([]*DatetimeShift, 6)
		orders := make([]*DatetimeOrder, 6)

		for i := range shifts {
			at := start.Add(time.Duration(i*10) * time.Millisecond)
			shifts[i] = &DatetimeShift{Worker: 1, Start: at, Note: "new"}
			orders[i] = datetimeOrder(int64(i+1), at)
		}

		_, err := db.Shifts.InsertMany(ctx, shifts)
		require.NoError(t, err)

		_, err = db.Orders.InsertMany(ctx, orders)
		require.NoError(t, err)

		for _, count := range []int{1, 6} {
			s := ant.Session(db)

			read, err := s.Shifts.OrderBy(&DatetimeShifts.Start).Limit(count).All(ctx)
			require.NoError(t, err)

			found, err := s.Orders.OrderBy(&DatetimeOrders.ID).Limit(count).All(ctx)
			require.NoError(t, err)

			for _, shift := range read {
				shift.Note += " and read"
			}

			for _, order := range found {
				order.Title += " and read"
			}

			require.NoError(t, s.SaveChanges(ctx), "%d rows", count)
		}

		n, err := db.Shifts.Where(ant.Ne(&DatetimeShifts.Note, "new")).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 6, n)

		chunks := 0

		err = db.Shifts.Query().ChunkByKey(ctx, 2, func(group []*DatetimeShift) error {
			chunks++
			require.LessOrEqual(t, chunks, 3, "a chunk came back")

			return nil
		})
		require.NoError(t, err)
		require.Equal(t, 3, chunks)
	})
}

// A row with a datetime in its key is found by each call that takes the entity or
// its key (#842).
func TestADatetimeKeyFindsItsRow(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		start := time.Date(2026, 1, 2, 10, 0, 0, 3e6, time.UTC)

		for worker := range int64(3) {
			shift := &DatetimeShift{Worker: worker + 1, Start: start, Note: "new"}
			require.NoError(t, db.Shifts.Insert(ctx, shift))
		}

		read, err := db.Shifts.OrderBy(&DatetimeShifts.Worker).All(ctx)
		require.NoError(t, err)
		require.Len(t, read, 3)

		found, err := db.Shifts.FindKey(ctx, int64(1), read[0].Start)
		require.NoError(t, err)
		require.Equal(t, read[0], found)

		found.Note = "updated"
		require.NoError(t, db.Shifts.Update(ctx, found))
		require.NoError(t, db.Shifts.Reload(ctx, read[0]))
		require.Equal(t, "updated", read[0].Note)

		s := ant.Session(db)

		removed, err := s.Shifts.OrderBy(&DatetimeShifts.Worker).Limit(2).All(ctx)
		require.NoError(t, err)

		for _, shift := range removed {
			require.NoError(t, ant.Remove(ctx, s, shift))
		}

		require.NoError(t, s.SaveChanges(ctx))

		n, err := db.Shifts.Where(ant.Eq(&DatetimeShifts.Start, read[2].Start)).Delete(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}

// A column declared datetime works on each database that has the type.
func TestConformanceDeclaredDatetime(t *testing.T) {
	names := []string{"mysql", "mariadb", "sqlite", "sqlserver"}

	testdb.ForOnly(t, names, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		start := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)

		for i := range 4 {
			order := datetimeOrder(int64(i+1), start.Add(time.Duration(i)*time.Second))
			require.NoError(t, db.Orders.Insert(ctx, order))
		}

		n, err := db.Orders.Where(ant.Eq(&DatetimeOrders.At, start)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		newest := db.Orders.OrderByDesc(&DatetimeOrders.At)

		first, err := newest.After(ctx, "", 3)
		require.NoError(t, err)

		last, err := newest.After(ctx, first.Next, 3)
		require.NoError(t, err)
		require.Len(t, last.Items, 1)
		require.EqualValues(t, 1, last.Items[0].ID)
		require.True(t, start.Equal(last.Items[0].At))

		s := ant.Session(db)

		order, err := s.Orders.Find(ctx, 1)
		require.NoError(t, err)

		order.Title = "changed"
		order.At = start.Add(time.Hour)

		require.NoError(t, s.SaveChanges(ctx))

		n, err = db.Orders.Where(ant.Eq(&DatetimeOrders.At, order.At)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		unpaid := datetimeOrder(5, start)
		unpaid.Paid, unpaid.Sent = nil, sql.Null[time.Time]{}
		require.NoError(t, db.Orders.Insert(ctx, unpaid))

		for name, tt := range map[string]struct {
			cond ant.Cond
			want int64
		}{
			"Eq nil":               {ant.Eq(&DatetimeOrders.Paid, nil), 1},
			"Ne nil":               {ant.Ne(&DatetimeOrders.Paid, nil), 4},
			"In nil":               {ant.In(&DatetimeOrders.Paid, nil, &start), 2},
			"Eq an empty sql.Null": {ant.Eq(&DatetimeOrders.Sent, unpaid.Sent), 1},
		} {
			n, err := db.Orders.Where(tt.cond).Count(ctx)
			require.NoError(t, err, name)
			require.Equal(t, tt.want, n, name)
		}
	})
}

// A time loses nothing on its way into a datetime beside one that is between its
// steps, and goes to a bulk loader as a time.
func TestDatetimesAreWrittenTogether(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		exact := time.Date(2026, 1, 2, 10, 0, 0, 3e6, time.UTC)
		between := exact.Add(1234 * time.Microsecond)

		_, err := db.Orders.InsertMany(ctx, []*DatetimeOrder{
			datetimeOrder(1, exact),
			datetimeOrder(2, between),
		})
		require.NoError(t, err)

		all, err := db.Orders.OrderBy(&DatetimeOrders.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, exact, all[0].At.UTC())
		require.Equal(t, exact, all[1].At.UTC())

		bulk, err := ant.PrepareBulk(db, all[:1])
		require.NoError(t, err)
		require.Contains(t, bulk.Rows[0], any(exact))
	})
}

// The rows of Values match the datetimes they were read from, in a Merge, and read
// back as the times they hold, also beside one that no datetime holds (#842).
func TestValuesMatchADatetime(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		start := time.Date(2026, 1, 2, 10, 0, 0, 3e6, time.UTC)

		require.NoError(t, db.Shifts.Insert(ctx, &DatetimeShift{Worker: 1, Start: start}))

		n, err := ant.Merge(
			&db.Shifts,
			ant.Values(
				db,
				*datetimeOrder(1, start),
				*datetimeOrder(2, start.Add(4*time.Millisecond)),
			),
			ant.EqCol(&DatetimeShifts.Start, &DatetimeOrders.At),
		).
			WhenMatched(ant.Set(&DatetimeShifts.Note, "matched")).
			WhenNotMatched(
				ant.Into(&DatetimeShifts.Worker, &DatetimeOrders.ID),
				ant.Into(&DatetimeShifts.Start, &DatetimeOrders.At),
				ant.Into(&DatetimeShifts.Note, &DatetimeOrders.Title),
			).
			Exec(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		shifts, err := db.Shifts.OrderBy(&DatetimeShifts.Start).All(ctx)
		require.NoError(t, err)
		require.Len(t, shifts, 2)
		require.Equal(t, "matched", shifts[0].Note)
		require.Equal(t, "order", shifts[1].Note)

		given := []DatetimeShift{
			{Worker: 1, Start: start},
			{Worker: 2, Start: start.Add(4 * time.Millisecond)},
		}

		for name, rows := range map[string][]DatetimeShift{
			"steps": given,
			"a time between the steps": append(
				[]DatetimeShift{{Worker: 3, Start: start.Add(time.Microsecond)}},
				given...,
			),
			"the zero time": append([]DatetimeShift{{Worker: 4}}, given...),
		} {
			all, err := ant.Values(db, rows...).OrderBy(&DatetimeShifts.Worker).All(ctx)
			require.NoError(t, err, name)
			require.Len(t, all, len(rows), name)

			for _, got := range all {
				for _, want := range rows {
					if want.Worker == got.Worker {
						require.True(t, want.Start.Equal(got.Start), "%s: %s", name, got.Start)
					}
				}
			}
		}
	})
}
