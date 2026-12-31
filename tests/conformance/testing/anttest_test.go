package testing

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/anttest"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Times are written without T and Z, which MySQL and MariaDB do not read.
//
//go:embed testdata/anttest
var fixtures embed.FS

// Load writes plain INSERTs, quoted the way the context's database quotes.
func TestConformanceAnttestLoad(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		// In a transaction, which is how Isolate hands a context over.
		app := anttest.Isolate(t, fixture.OpenApp(t, target))

		anttest.Load(
			t,
			app,
			fixtures,
			"testdata/anttest/users.json",
			"testdata/anttest/posts.json",
		)

		post, err := app.Posts.IncludeOne(&fixture.Posts.User).First(t.Context())
		require.NoError(t, err)
		require.Equal(t, "From a file", post.Title)
		require.True(t, post.Published)
		require.Equal(t, "Ada", post.User.Name)
		require.Equal(t, 36, post.User.Age)
		require.Equal(t, 2026, post.User.CreatedAt.UTC().Year())
	})
}

// On SQLite, Load binds a fixture's time in the form ant writes, so a filter on
// the same instant matches (#640).
func TestConformanceAnttestLoadTimesMatchOnSQLite(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if target.Name != "sqlite" {
			t.Skip("only SQLite stores times as text")
		}

		now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		app := anttest.Isolate(t, fixture.OpenEmps(t, target, &now))

		emps := `[
			{"id": 1, "name": "Ada", "version": 1, "updated_at": "2026-01-01T12:00:00Z"},
			{"id": 2, "name": "Bob", "version": 1, "updated_at": "2026-01-01 13:00:00+01:00"},
			{"id": 3, "name": "Cy", "version": 1, "updated_at": "2026-01-01 12:00:00"}
		]`

		anttest.Load(
			t,
			app,
			fstest.MapFS{"conf_emps.json": {Data: []byte(emps)}},
			"conf_emps.json",
		)

		count, err := app.Emps.Where(ant.Eq(&fixture.Emps.UpdatedAt, now)).Count(t.Context())
		require.NoError(t, err)
		require.Equal(t, int64(3), count)

		count, err = app.Emps.Where(ant.Gt(&fixture.Emps.UpdatedAt, now.Add(-time.Hour))).
			Count(t.Context())
		require.NoError(t, err)
		require.Equal(t, int64(3), count)

		count, err = app.Emps.Where(ant.Lte(&fixture.Emps.UpdatedAt, now)).Count(t.Context())
		require.NoError(t, err)
		require.Equal(t, int64(3), count)
	})
}

type calendarDay struct {
	ID  int64
	Day time.Time
}

func (calendarDay) Configure(b *ant.ModelBuilder[calendarDay]) {
	b.Table("conf_days")
	b.Column(&Days.Day).Type("date")
}

var Days = ant.Fields[calendarDay]()

type calendarDB struct {
	ant.Context
	Days ant.Table[calendarDay]
}

// On SQLite, Load keeps a DATE column's calendar day as written, dropping a
// clock and an offset rather than moving the day to UTC.
func TestConformanceAnttestLoadDatesOnSQLite(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if target.Name != "sqlite" {
			t.Skip("only SQLite stores dates as text")
		}

		ctx := t.Context()
		db, err := ant.Open[calendarDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		app := anttest.Isolate(t, db)

		days := `[
			{"id": 1, "day": "2026-01-02 09:30:00"},
			{"id": 2, "day": "2026-01-02T01:00:00+05:00"},
			{"id": 3, "day": "2026-01-02"}
		]`
		anttest.Load(
			t,
			app,
			fstest.MapFS{"conf_days.json": {Data: []byte(days)}},
			"conf_days.json",
		)

		day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)

		count, err := app.Days.Where(ant.Eq(&Days.Day, day)).Count(ctx)
		require.NoError(t, err)
		require.Equal(t, int64(3), count)

		count, err = app.Days.Where(ant.Eq(&Days.Day, day.AddDate(0, 0, -1))).Count(ctx)
		require.NoError(t, err)
		require.Zero(t, count)

		rows, err := app.Days.OrderBy(&Days.ID).All(ctx)
		require.NoError(t, err)
		require.Len(t, rows, 3)

		for _, row := range rows {
			require.Equal(t, day, row.Day)
		}
	})
}

type stampRow struct {
	ID       int64
	Zoned    time.Time
	Precise  time.Time
	Spaced   time.Time
	Datetime time.Time
}

func (stampRow) Configure(b *ant.ModelBuilder[stampRow]) {
	b.Table("conf_stamp_rows")
	b.Column(&StampRows.Zoned).Type("timestamptz")
	b.Column(&StampRows.Precise).Type("timestamp(6)")
	b.Column(&StampRows.Spaced).Type("timestamp with time zone")
	b.Column(&StampRows.Datetime).Type("datetime2")
}

var StampRows = ant.Fields[stampRow]()

type stampDB struct {
	ant.Context
	StampRows ant.Table[stampRow]
}

// On SQLite, Load recognizes a time column declared with parameters or a type
// name that starts like one, so a filter on the loaded time matches.
func TestConformanceAnttestLoadTimeDeclarationsOnSQLite(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if target.Name != "sqlite" {
			t.Skip("only SQLite stores times as text")
		}

		ctx := t.Context()
		db, err := ant.Open[stampDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		app := anttest.Isolate(t, db)

		at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

		rows := `[
			{"id": 1, "zoned": "2026-01-02T03:04:05Z",
			 "precise": "2026-01-02 04:04:05+01:00",
			 "spaced": "2026-01-02 03:04:05",
			 "datetime": "2026-01-02T03:04:05Z"}
		]`
		anttest.Load(
			t,
			app,
			fstest.MapFS{"conf_stamp_rows.json": {Data: []byte(rows)}},
			"conf_stamp_rows.json",
		)

		for name, cond := range map[string]ant.Cond{
			"timestamptz":              ant.Eq(&StampRows.Zoned, at),
			"timestamp(6)":             ant.Eq(&StampRows.Precise, at),
			"timestamp with time zone": ant.Eq(&StampRows.Spaced, at),
			"datetime2":                ant.Eq(&StampRows.Datetime, at),
		} {
			t.Run(name, func(t *testing.T) {
				count, err := app.StampRows.Where(cond).Count(ctx)
				require.NoError(t, err)
				require.Equal(t, int64(1), count)
			})
		}
	})
}

type dateTextRow struct {
	ID  int64
	Day string
}

func (dateTextRow) Configure(b *ant.ModelBuilder[dateTextRow]) {
	b.Table("conf_date_text_rows")
	b.Column(&DateTextRows.Day).Type("date")
}

var DateTextRows = ant.Fields[dateTextRow]()

type dateTextDB struct {
	ant.Context
	DateTextRows ant.Table[dateTextRow]
}

// On SQLite, Load leaves a string field on a DATE column as the fixture wrote
// it, so a filter on that string matches.
func TestConformanceAnttestLoadStringDateOnSQLite(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if target.Name != "sqlite" {
			t.Skip("only SQLite stores dates as text")
		}

		ctx := t.Context()
		db, err := ant.Open[dateTextDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		app := anttest.Isolate(t, db)

		anttest.Load(
			t,
			app,
			fstest.MapFS{
				"conf_date_text_rows.json": {
					Data: []byte(`[{"id": 1, "day": "2026-01-02"}]`),
				},
			},
			"conf_date_text_rows.json",
		)

		count, err := app.DateTextRows.Where(ant.Eq(&DateTextRows.Day, "2026-01-02")).Count(ctx)
		require.NoError(t, err)
		require.Equal(t, int64(1), count)
	})
}

// The files give keys the database would generate. The next row a test inserts
// takes a key past them: PostgreSQL's sequence is moved on, and SQL Server takes
// explicit values into an IDENTITY column (#428).
func TestConformanceAnttestLoadKeepsGeneratedKeysAhead(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		for _, isolated := range []bool{true, false} {
			t.Run(
				map[bool]string{true: "in Isolate", false: "outside a transaction"}[isolated],
				func(t *testing.T) {
					app := fixture.OpenApp(t, target)

					if isolated {
						app = anttest.Isolate(t, app)
					} else {
						t.Cleanup(func() {
							_, _ = app.Posts.AllRows().Delete(context.Background())
							_, _ = app.Users.AllRows().Delete(context.Background())
						})
					}

					anttest.Load(
						t,
						app,
						fixtures,
						"testdata/anttest/users.json",
						"testdata/anttest/posts.json",
					)

					grace := &fixture.User{Name: "Grace", Email: "grace@example.com", Age: 40}
					require.NoError(t, app.Users.Insert(ctx, grace))
					require.Greater(t, grace.ID, int64(1), "past the key the file gave")

					post := &fixture.Post{UserID: grace.ID, Title: "After the fixtures"}
					require.NoError(t, app.Posts.Insert(ctx, post))
					require.Greater(t, post.ID, int64(1))
				},
			)
		}
	})
}

// A row without a key after rows with keys takes a key past them, on
// PostgreSQL too, where the sequence moves before that row (#448).
func TestConformanceAnttestLoadKeylessRowAfterKeys(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := anttest.Isolate(t, fixture.OpenApp(t, target))

		users := `[
			{"id": 1, "name": "Ada", "email": "ada@example.com", "age": 36,
			 "created_at": "2026-01-01 00:00:00", "updated_at": "2026-01-01 00:00:00"},
			{"name": "Bob", "email": "bob@example.com", "age": 40,
			 "created_at": "2026-01-01 00:00:00", "updated_at": "2026-01-01 00:00:00"}
		]`

		anttest.Load(t, app, fstest.MapFS{"users.json": {Data: []byte(users)}}, "users.json")

		bob, err := app.Users.Where(ant.Eq(&fixture.Users.Email, "bob@example.com")).
			First(t.Context())
		require.NoError(t, err)
		require.Greater(t, bob.ID, int64(1))
	})
}

// Load looks up a table's columns and sequences for each file, and again for a row
// without a key. Those are not reads of the test, so Isolate's check for N+1 does
// not count them, and still counts what the test reads (#857).
func TestConformanceAnttestLoadManyFiles(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		var alerts []ant.Alert

		app := anttest.Isolate(
			t,
			fixture.OpenApp(t, target),
			anttest.Diagnostics(ant.Diagnostics{
				Alert: func(_ context.Context, a ant.Alert) { alerts = append(alerts, a) },
			}),
		)

		const count = ant.DefaultRepeatLimit + 2

		files := fstest.MapFS{}
		names := make([]string, count)

		for i := range count {
			names[i] = fmt.Sprintf("%d/users.json", i)

			files[names[i]] = &fstest.MapFile{
				Data: fmt.Appendf(
					nil,
					`[
				{"id": %[1]d, "name": "Ada", "email": "ada%[1]d@example.com", "age": 36,
				 "created_at": "2026-01-01 00:00:00", "updated_at": "2026-01-01 00:00:00"},
				{"name": "Bob", "email": "bob%[1]d@example.com", "age": 40,
				 "created_at": "2026-01-01 00:00:00", "updated_at": "2026-01-01 00:00:00"}
			]`,
					100*(i+1),
				),
			}
		}

		anttest.Load(t, app, files, names...)
		require.Empty(t, alerts)

		loaded, err := app.Users.Count(t.Context())
		require.NoError(t, err)
		require.EqualValues(t, 2*count, loaded)

		for range count {
			_, err := app.Users.Where(ant.Eq(&fixture.Users.Email, "ada100@example.com")).
				First(t.Context())
			require.NoError(t, err)
		}

		require.Len(t, alerts, 1)
		require.Equal(t, "repeated", alerts[0].Kind)
	})
}

// A row that sets no columns takes every default: DEFAULT VALUES, or VALUES ()
// on MySQL and MariaDB (#383).
func TestLoadARowOfDefaults(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		_, err := target.DB.ExecContext(
			t.Context(),
			"CREATE TABLE settings (id "+fixture.Serials[target.Name]+", theme VARCHAR(20) NOT NULL DEFAULT 'light')",
		)
		require.NoError(t, err)

		app := fixture.OpenApp(t, target)

		anttest.Load(t, app, fstest.MapFS{"settings.json": {Data: []byte(`[{}]`)}}, "settings.json")

		var theme string

		require.NoError(
			t,
			target.DB.QueryRowContext(t.Context(), "SELECT theme FROM settings").Scan(&theme),
		)

		require.Equal(t, "light", theme)
	})
}

// A context from Isolate may outlive its test, as in a goroutine the test did
// not wait for. Its warnings then go nowhere: failing a test that has ended
// panics.
func TestConformanceIsolateAfterTheTestEnds(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		base := fixture.OpenApp(t, target)

		var app *fixture.AppDB

		t.Run("test", func(t *testing.T) {
			app = anttest.Isolate(t, base)
		})

		for range ant.DefaultRepeatLimit + 2 {
			_, _ = app.Users.Find(t.Context(), int64(1))
		}
	})
}

// A fixture decimal is stored as the file writes it, every digit, and
// a double column takes the same text (#567). SQLite loses the digits
// anyway (#460), so it is not in the list.
func TestConformanceAnttestLoadDecimal(t *testing.T) {
	testdb.ForOnly(
		t,
		[]string{"postgres", "mysql", "mariadb", "sqlserver"},
		func(t *testing.T, target testdb.Target) {
			double := map[string]string{
				"postgres":  "DOUBLE PRECISION",
				"mysql":     "DOUBLE",
				"mariadb":   "DOUBLE",
				"sqlserver": "FLOAT",
			}[target.Name]

			_, err := target.DB.ExecContext(
				t.Context(),
				"CREATE TABLE invoices (id "+fixture.Serials[target.Name]+
					", amount DECIMAL(30,10) NOT NULL, ratio "+double+" NOT NULL)",
			)
			require.NoError(t, err)

			app := fixture.OpenApp(t, target)
			rows := `[{"id": 1, "amount": 12345678901234567890.1234567891, "ratio": 0.1}]`
			anttest.Load(
				t,
				app,
				fstest.MapFS{"invoices.json": {Data: []byte(rows)}},
				"invoices.json",
			)

			var (
				amount string
				ratio  float64
			)
			require.NoError(
				t,
				target.DB.QueryRowContext(t.Context(), "SELECT amount, ratio FROM invoices").
					Scan(&amount, &ratio),
			)

			require.Equal(t, "12345678901234567890.1234567891", amount)
			require.InDelta(t, 0.1, ratio, 1e-9)
		},
	)
}

// A fixture named schema.table.json loads into that table in that schema, and
// the next generated key stays past the keys the file gave (#568). SQLite has
// no schemas of its own.
func TestConformanceAnttestLoadSchemaQualifiedFile(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if target.Name == "sqlite" {
			t.Skip("SQLite has no schemas")
		}

		ctx := t.Context()

		_, err := target.DB.ExecContext(ctx, "CREATE SCHEMA billing_load")
		require.NoError(t, err)

		t.Cleanup(func() {
			drop := "DROP SCHEMA billing_load"

			switch target.Name {
			case "postgres":
				drop += " CASCADE"
			case "sqlserver":
				return // the schema goes with the test's own database
			}

			_, err := target.DB.ExecContext(context.Background(), drop)
			require.NoError(t, err)
		})

		_, err = target.DB.ExecContext(
			ctx,
			"CREATE TABLE billing_load.items (id "+fixture.Serials[target.Name]+", name VARCHAR(20) NOT NULL)",
		)
		require.NoError(t, err)

		app := fixture.OpenApp(t, target)

		anttest.Load(
			t,
			app,
			fstest.MapFS{"billing_load.items.json": {Data: []byte(`[{"id": 5, "name": "a"}]`)}},
			"billing_load.items.json",
		)

		var name string

		require.NoError(
			t,
			target.DB.QueryRowContext(ctx, "SELECT name FROM billing_load.items WHERE id = 5").
				Scan(&name),
		)

		require.Equal(t, "a", name)

		_, err = target.DB.ExecContext(ctx, "INSERT INTO billing_load.items (name) VALUES ('b')")
		require.NoError(t, err)

		var id int64

		require.NoError(
			t,
			target.DB.QueryRowContext(ctx, "SELECT id FROM billing_load.items WHERE name = 'b'").
				Scan(&id),
		)

		require.Greater(t, id, int64(5), "past the key the file gave")
	})
}

type attachment struct {
	ID    int64
	Data  []byte
	Label *string
}

type attachmentDB struct {
	ant.Context
	Attachments ant.Table[attachment]
}

// A null loads into a column of any type, bytes on SQL Server too (#650).
func TestConformanceAnttestLoadNull(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[attachmentDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(t.Context()))

		tx := anttest.Isolate(t, db)
		anttest.Load(
			t,
			tx,
			fstest.MapFS{
				"attachments.json": {Data: []byte(`[{"id": 1, "data": null, "label": null}]`)},
			},
			"attachments.json",
		)

		got, err := tx.Attachments.Find(t.Context(), 1)
		require.NoError(t, err)
		require.Equal(t, &attachment{ID: 1}, got)
	})
}

type listing struct {
	ID    int64
	Tags  []string
	Sizes []int64
	Grid  string
	Extra ant.JSON[[]string]
	Note  string
}

type listingDB struct {
	ant.Context
	Listings ant.Table[listing]
}

// On PostgreSQL an array loads into an array column as well as a JSON or a text
// one, in a table with no model too, and the database's own form of an array
// still does (#650).
func TestAnttestLoadPostgresArrays(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(ctx, `
			CREATE TABLE listings (id BIGINT PRIMARY KEY, tags TEXT[], sizes BIGINT[], grid INT[][],
				extra JSONB, note TEXT NOT NULL DEFAULT '');
			CREATE TABLE "Odd Names" (id BIGINT PRIMARY KEY, "The Tags" TEXT[]);
			CREATE TABLE "name" (id BIGINT PRIMARY KEY, tags TEXT[])`)
		require.NoError(t, err)

		db, err := ant.Open[listingDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		schema, err := ant.Raw[string](db, "SELECT current_schema()").First(ctx)
		require.NoError(t, err)

		qualified := *schema + ".Odd Names.json"
		tx := anttest.Isolate(t, db)
		odd := []string{"go", "a,b", `quote"x`, `back\slash`, "", "NULL", "{}", "日本"}
		text, err := json.Marshal(odd)
		require.NoError(t, err)

		anttest.Load(
			t,
			tx,
			fstest.MapFS{
				"listings.json": {
					Data: []byte(`[
					{"id": 1, "tags": ` + string(text) + `, "sizes": [9007199254740993, 2], "extra": ["x", "y"], "note": ["n"]},
					{"id": 2, "tags": [], "sizes": null, "extra": []},
					{"id": 3, "tags": "{go,db}", "grid": [[1, 2], [3, 4]]}
				]`),
				},
				// A table named like a type of PostgreSQL's own.
				"name.json": {Data: []byte(`[{"id": 1, "tags": ["x"]}]`)},
				qualified:   {Data: []byte(`[{"id": 1, "The Tags": ["a", null]}]`)},
			},
			"listings.json",
			"name.json",
			qualified,
		)

		rows, err := tx.Listings.Query().Omit(&listings.Grid).Omit(&listings.Extra).
			OrderBy(&listings.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, odd, rows[0].Tags)
		require.Equal(t, []int64{9007199254740993, 2}, rows[0].Sizes)
		require.JSONEq(t, `["n"]`, rows[0].Note)
		require.Equal(t, []string{}, rows[1].Tags)
		require.Nil(t, rows[1].Sizes)
		require.Equal(t, []string{"go", "db"}, rows[2].Tags)

		texts, err := ant.Raw[string](tx, `SELECT text FROM (
			SELECT id AS place, extra::text AS text FROM listings WHERE id < 3
			UNION ALL SELECT 3, grid::text FROM listings WHERE id = 3
			UNION ALL SELECT 4, "The Tags"::text FROM "Odd Names"
			UNION ALL SELECT 5, tags::text FROM "name") AS texts ORDER BY place`).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{`["x", "y"]`, `[]`, `{{1,2},{3,4}}`, `{a,NULL}`, `{x}`}, texts)
	})
}

var listings = ant.Fields[listing]()

// The other columns of the table do not matter to an array: not one named like
// what ant writes around it, nor one whose type refuses NULL (#650).
func TestAnttestLoadPostgresArraysBesideOtherColumns(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(ctx, `
			CREATE DOMAIN title AS TEXT NOT NULL;
			CREATE DOMAIN tag_set AS TEXT[] CHECK (cardinality(VALUE) > 0);
			CREATE TABLE letters (t TEXT, r TEXT, v TEXT, tags TEXT[]);
			CREATE TABLE books (title title, tags TEXT[], extra JSONB, codes VARCHAR(3)[], kinds tag_set)`)
		require.NoError(t, err)

		db, err := ant.Open[listingDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		tx := anttest.Isolate(t, db)
		anttest.Load(
			t,
			tx,
			fstest.MapFS{
				"letters.json": {
					Data: []byte(`[{"t": "example", "r": "x", "v": "y", "tags": ["go"]}]`),
				},
				"books.json": {
					Data: []byte(
						`[{"title": "Go", "tags": ["go"], "extra": ["x"], "codes": ["abc"], "kinds": ["k"]}]`,
					),
				},
			},
			"letters.json",
			"books.json",
		)

		texts, err := ant.Raw[string](tx, `
			SELECT concat_ws(' ', t, r, v, tags) FROM letters
			UNION ALL SELECT concat_ws(' ', title, tags, extra, codes, kinds) FROM books`).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{`example x y {go}`, `Go {go} ["x"] {abc} {k}`}, texts)
	})
}

type bomDB struct{ ant.Context }

// A JSON fixture saved as "UTF-8 with BOM" loads like one without (#865).
func TestLoadSkipsAByteOrderMark(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlite"}, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[bomDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		_, err = target.DB.ExecContext(
			t.Context(),
			"CREATE TABLE plans (id INTEGER PRIMARY KEY, name TEXT)",
		)
		require.NoError(t, err)

		anttest.Load(
			t,
			db,
			fstest.MapFS{
				"plans.json": {Data: []byte("\ufeff[{\"id\": 1, \"name\": \"free\"}]")},
			},
			"plans.json",
		)

		name, err := ant.Raw[string](db, "SELECT name FROM plans WHERE id = 1").First(t.Context())
		require.NoError(t, err)
		require.Equal(t, "free", *name)
	})
}
