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

	// DatetimeStamp reads a datetime with the Scan of sql.NullTime, which takes a
	// time and no text.
	DatetimeStamp struct {
		ID int64
		At stamp
	}

	stamp struct{ sql.NullTime }

	// DatetimeRun is referred to by its datetime.
	DatetimeRun struct {
		At        time.Time
		Name      string
		UpdatedAt time.Time
		Steps     []DatetimeStep
		Exact     []DatetimeStep
		Crew      []DatetimeWorker
	}

	// DatetimeWorker is linked to runs through a join table.
	DatetimeWorker struct {
		ID    int64
		Name  string
		Shown []DatetimeRun
	}

	// DatetimeStep refers to a run from a datetime, and from a datetime2.
	DatetimeStep struct {
		ID    int64
		RunAt time.Time
		Exact time.Time
		Run   *DatetimeRun
	}
)

func stampOf(at time.Time) stamp { return stamp{sql.NullTime{Time: at, Valid: true}} }

var (
	DatetimeOrders = ant.Fields[DatetimeOrder]()
	DatetimeShifts = ant.Fields[DatetimeShift]()
	DatetimeStamps = ant.Fields[DatetimeStamp]()
	DatetimeRuns   = ant.Fields[DatetimeRun]()
	DatetimeSteps  = ant.Fields[DatetimeStep]()

	DatetimeWorkers = ant.Fields[DatetimeWorker]()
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

func (DatetimeStamp) Configure(b *ant.ModelBuilder[DatetimeStamp]) {
	b.Table("conf_datetime_stamps")
	b.Column(&DatetimeStamps.At).Type("datetime")
}

func (DatetimeRun) Configure(b *ant.ModelBuilder[DatetimeRun]) {
	b.Table("conf_datetime_runs")
	b.Key(&DatetimeRuns.At).NotGenerated()
	b.Column(&DatetimeRuns.At).Type("datetime")
	b.HasMany(&DatetimeRuns.Steps).ForeignKey(&DatetimeSteps.RunAt)
	b.HasMany(&DatetimeRuns.Exact).ForeignKey(&DatetimeSteps.Exact).NoForeignKey()
	b.ManyToMany(&DatetimeRuns.Crew).Through("conf_datetime_crews")
}

func (DatetimeWorker) Configure(b *ant.ModelBuilder[DatetimeWorker]) {
	b.Table("conf_datetime_workers")
	b.Key(&DatetimeWorkers.ID).NotGenerated()
	b.ManyToMany(&DatetimeWorkers.Shown).Through("conf_datetime_rosters")
}

func (DatetimeStep) Configure(b *ant.ModelBuilder[DatetimeStep]) {
	b.Table("conf_datetime_steps")
	b.Key(&DatetimeSteps.ID).NotGenerated()
	b.Column(&DatetimeSteps.RunAt).Type("datetime")
	b.BelongsTo(&DatetimeSteps.Run).ForeignKey(&DatetimeSteps.RunAt).Touch()
}

// datetimeDatabases are those with a type named datetime.
var datetimeDatabases = []string{"mysql", "mariadb", "sqlite", "sqlserver"}

// firstDatetime returns a time that a datetime holds: on SQL Server one that it
// keeps as .0033333, and on a database whose datetime has no fraction a whole second.
func firstDatetime(target testdb.Target) time.Time {
	at := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)

	if target.Name == "sqlserver" {
		return at.Add(3 * time.Millisecond)
	}

	return at
}

type datetimeDB struct {
	ant.Context
	Orders ant.Table[DatetimeOrder]
	Shifts ant.Table[DatetimeShift]
	Runs   ant.Table[DatetimeRun]
	Steps  ant.Table[DatetimeStep]
	Crew   ant.Table[DatetimeWorker]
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
	testdb.ForOnly(t, datetimeDatabases, func(t *testing.T, target testdb.Target) {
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

// The rows of Values hold times, not text, for a declared datetime too: they read
// back into every type that scans a time, and beside one that no datetime holds (#842).
func TestValuesOfADatetimeAreTimes(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		start := time.Date(2026, 1, 2, 10, 0, 0, 3e6, time.UTC)

		given := []DatetimeStamp{
			{ID: 1, At: stampOf(start)},
			{ID: 2, At: stampOf(start.Add(4 * time.Millisecond))},
		}

		for name, rows := range map[string][]DatetimeStamp{
			"steps": given,
			"a time between the steps": append(
				[]DatetimeStamp{{ID: 3, At: stampOf(start.Add(time.Microsecond))}},
				given...,
			),
			"the zero time": append([]DatetimeStamp{{ID: 4, At: stampOf(time.Time{})}}, given...),
			"NULL":          append([]DatetimeStamp{{ID: 5}}, given...),
		} {
			all, err := ant.Values(db, rows...).OrderBy(&DatetimeStamps.ID).All(ctx)
			require.NoError(t, err, name)
			require.Len(t, all, len(rows), name)

			for _, got := range all {
				for _, want := range rows {
					if want.ID == got.ID {
						require.Equal(t, want.At.Valid, got.At.Valid, name)

						require.True(
							t,
							want.At.Time.Equal(got.At.Time),
							"%s: %s",
							name,
							got.At.Time,
						)
					}
				}
			}
		}
	})
}

// An expression has the same type whatever time is bound in it. A datetime would
// lose the millisecond that DATEADD adds to .003 (#842).
func TestDateArithmeticBesideADatetimeKeepsItsPrecision(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		start := time.Date(2026, 1, 2, 10, 0, 0, 3e6, time.UTC)
		later := start.Add(time.Millisecond)

		require.NoError(t, db.Orders.Insert(ctx, datetimeOrder(1, start)))

		plusOne := func(e ant.Expr[time.Time]) ant.Mapping {
			return ant.IntoExpr(
				&DatetimeShifts.Start,
				ant.Func[time.Time]("DATEADD", ant.SQL[int]("millisecond"), 1, e),
			)
		}

		for name, fallback := range map[string]time.Time{
			"a step":            start,
			"between the steps": start.Add(time.Microsecond),
		} {
			got, err := ant.Project[DatetimeShift](
				db.Orders.Query(),
				plusOne(ant.Coalesce(&DatetimeOrders.At, fallback)),
			).First(ctx)
			require.NoError(t, err, name)
			require.Equal(t, later, got.Start.UTC().Truncate(time.Millisecond), name)
		}

		got, err := ant.Project[DatetimeShift](
			ant.Values(db, *datetimeOrder(1, start)),
			plusOne(ant.Col(&DatetimeOrders.At)),
		).First(ctx)
		require.NoError(t, err)
		require.Equal(t, later, got.Start.UTC())
	})
}

// A relation whose key is a datetime on either side or both is read and saved by
// the time read from it (#842).
func TestADatetimeKeyFindsItsRelatedRows(t *testing.T) {
	testdb.ForOnly(t, datetimeDatabases, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		start := firstDatetime(target)

		for i := range 2 {
			at := start.Add(time.Duration(i) * time.Second)
			require.NoError(t, db.Runs.Insert(ctx, &DatetimeRun{At: at, Name: "run"}))

			for j := range 2 {
				id := int64(i*2 + j + 1)
				require.NoError(
					t,
					db.Steps.Insert(ctx, &DatetimeStep{ID: id, RunAt: at, Exact: at}),
				)
			}
		}

		for _, count := range []int{1, 2} {
			runs, err := db.Runs.OrderBy(&DatetimeRuns.At).Limit(count).
				Include(&DatetimeRuns.Steps).
				Include(&DatetimeRuns.Exact).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, runs, count)

			for _, run := range runs {
				require.Len(t, run.Steps, 2)
				require.Len(t, run.Exact, 2)
			}
		}

		run, err := db.Runs.OrderBy(&DatetimeRuns.At).First(ctx)
		require.NoError(t, err)

		for name, rel := range map[string]*[]DatetimeStep{
			"to a datetime":  &DatetimeRuns.Steps,
			"to a datetime2": &DatetimeRuns.Exact,
		} {
			steps, err := ant.Related(db, run, rel).All(ctx)
			require.NoError(t, err, name)
			require.Len(t, steps, 2, name)
		}

		steps, err := db.Steps.IncludeOne(&DatetimeSteps.Run).All(ctx)
		require.NoError(t, err)
		require.Len(t, steps, 4)

		for _, step := range steps {
			require.NotNil(t, step.Run)
			require.Equal(t, step.RunAt, step.Run.At)
		}

		s := ant.Session(db)

		step, err := s.Steps.Find(ctx, 1)
		require.NoError(t, err)

		step.Exact = start.Add(time.Hour)

		require.NoError(t, s.SaveChanges(ctx))

		touched, err := db.Runs.FindKey(ctx, run.At)
		require.NoError(t, err)
		require.True(t, touched.UpdatedAt.After(run.UpdatedAt), "the run was not touched")
	})
}

// A join table that holds a datetime key finds its rows: a link is made once, read
// and removed (#842).
func TestAJoinTableFindsTheRowsOfADatetimeKey(t *testing.T) {
	testdb.ForOnly(t, datetimeDatabases, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		crew := &DatetimeRuns.Crew
		start := firstDatetime(target)

		require.NoError(t, db.Runs.Insert(ctx, &DatetimeRun{At: start, Name: "run"}))

		one, two := &DatetimeWorker{ID: 1, Name: "one"}, &DatetimeWorker{ID: 2, Name: "two"}
		_, err := db.Crew.InsertMany(ctx, []*DatetimeWorker{one, two})
		require.NoError(t, err)

		run, err := db.Runs.First(ctx)
		require.NoError(t, err)

		linked := func(want int) {
			t.Helper()

			read, err := db.Runs.Include(crew).First(ctx)
			require.NoError(t, err)
			require.Len(t, read.Crew, want)

			limited, err := db.Runs.Include(
				crew,
				func(q *ant.Query[DatetimeWorker]) *ant.Query[DatetimeWorker] { return q.Limit(5) },
			).First(ctx)
			require.NoError(t, err)
			require.Len(t, limited.Crew, want)

			n, err := ant.Related(db, run, crew).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, want, n)
		}

		require.NoError(t, ant.Link(ctx, db, run, crew, one, two))
		require.NoError(t, ant.Link(ctx, db, run, crew, one))
		linked(2)

		require.NoError(t, ant.Unlink(ctx, db, run, crew, one))
		linked(1)

		require.NoError(t, ant.SyncLinks(ctx, db, run, crew, one))
		linked(1)

		left, err := ant.Related(db, run, crew).Single(ctx)
		require.NoError(t, err)
		require.Equal(t, one.ID, left.ID)

		s := ant.Session(db)

		tracked, err := s.Runs.Include(crew).First(ctx)
		require.NoError(t, err)

		tracked.Crew = nil

		require.NoError(t, s.SaveChanges(ctx))
		linked(0)
	})
}

// A join table finds the datetime keys of the rows it links to as well, several in
// one statement (#842).
func TestAJoinTableLinksToDatetimeKeys(t *testing.T) {
	testdb.ForOnly(t, datetimeDatabases, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimes(t, target)
		shown := &DatetimeWorkers.Shown
		start := firstDatetime(target)

		for i := range 3 {
			at := start.Add(time.Duration(i) * time.Second)
			require.NoError(t, db.Runs.Insert(ctx, &DatetimeRun{At: at, Name: "run"}))
		}

		worker := &DatetimeWorker{ID: 1, Name: "one"}
		require.NoError(t, db.Crew.Insert(ctx, worker))

		runs, err := db.Runs.OrderBy(&DatetimeRuns.At).All(ctx)
		require.NoError(t, err)
		require.Len(t, runs, 3)

		linked := func(want int) {
			t.Helper()

			read, err := db.Crew.Include(shown).First(ctx)
			require.NoError(t, err)
			require.Len(t, read.Shown, want)
		}

		require.NoError(t, ant.Link(ctx, db, worker, shown, runs[0], runs[1]))
		require.NoError(t, ant.Link(ctx, db, worker, shown, runs...))
		linked(3)

		require.NoError(t, ant.Unlink(ctx, db, worker, shown, runs[0], runs[1]))
		linked(1)

		require.NoError(t, ant.SyncLinks(ctx, db, worker, shown, runs[1], runs[2]))
		linked(2)

		left, err := ant.Related(db, worker, shown).OrderBy(&DatetimeRuns.At).All(ctx)
		require.NoError(t, err)
		require.Len(t, left, 2)
		require.Equal(t, runs[1].At, left[0].At)
		require.Equal(t, runs[2].At, left[1].At)
	})
}
