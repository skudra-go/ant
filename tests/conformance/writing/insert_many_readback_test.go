package writing

import (
	"context"
	"database/sql/driver"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// ImrTicket has a generated key, columns with a default, and a column the database
// computes.
type ImrTicket struct {
	ID       int64
	Title    string
	Status   string `ant:"default='open'"`
	Priority int    `ant:"default=3"`
	Qty      int
	Price    int
	Total    int `ant:"readonly"`
}

func (ImrTicket) Configure(b *ant.ModelBuilder[ImrTicket]) { b.Table("conf_imr_tickets") }

// ImrDoc has a text key the database fills with a default.
type ImrDoc struct {
	ID    string
	Title string
}

func (ImrDoc) Configure(b *ant.ModelBuilder[ImrDoc]) {
	b.Table("conf_imr_docs")
	b.Key(&ImrDocs.ID).NotGenerated()
	b.Column(&ImrDocs.ID).Default("gen_random_uuid()")
}

// ImrPlan has a key the application gives and a column with a default.
type ImrPlan struct {
	Code string
	Name string
	Tier int `ant:"default=3"`
}

func (ImrPlan) Configure(b *ant.ModelBuilder[ImrPlan]) {
	b.Table("conf_imr_plans")
	b.Key(&ImrPlans.Code).NotGenerated()
}

// ImrEvent has no key, so a stored row can't be found again.
type ImrEvent struct {
	Kind   string
	Status string `ant:"default='new'"`
}

func (ImrEvent) Configure(b *ant.ModelBuilder[ImrEvent]) {
	b.Table("conf_imr_events")
	b.NoKey()
}

// ImrSeat has a key of two columns the application gives.
type ImrSeat struct {
	Hall  string
	Num   int
	Class string `ant:"default='standard'"`
}

func (ImrSeat) Configure(b *ant.ModelBuilder[ImrSeat]) {
	b.Table("conf_imr_seats")
	b.CompositeKey(ant.F(&ImrSeats.Hall), ant.F(&ImrSeats.Num))
}

// ImrReading has a time for its key.
type ImrReading struct {
	At   time.Time
	Unit string `ant:"default='c'"`
}

func (ImrReading) Configure(b *ant.ModelBuilder[ImrReading]) {
	b.Table("conf_imr_readings")
	b.Key(&ImrReadings.At).NotGenerated()
}

// ImrBlob has a byte slice for its key.
type ImrBlob struct {
	Code []byte
	Tier int `ant:"default=3"`
}

func (ImrBlob) Configure(b *ant.ModelBuilder[ImrBlob]) {
	b.Table("conf_imr_blobs")
	b.Key(&ImrBlobs.Code).NotGenerated()
}

// ImrCode has a fixed-width string for its key, which the database pads.
type ImrCode struct {
	Code string
	Tier int `ant:"default=3"`
}

func (ImrCode) Configure(b *ant.ModelBuilder[ImrCode]) {
	b.Table("conf_imr_codes")
	b.Key(&ImrCodes.Code).NotGenerated()
	b.Column(&ImrCodes.Code).Fixed(5)
}

// lowerCode is written in lower case, whatever case the struct holds.
type lowerCode string

func (c lowerCode) Value() (driver.Value, error) { return strings.ToLower(string(c)), nil }

// ImrLower has a key its Valuer rewrites, ImrPad a key in a CHAR column the
// model doesn't declare fixed-width, and ImrToken a key a uuid column stores in
// its own form on PostgreSQL.
type (
	ImrLower struct {
		Code lowerCode
		Tier int `ant:"default=3"`
	}
	ImrPad struct {
		Code string
		Tier int `ant:"default=3"`
	}
	ImrToken struct {
		ID   string
		Tier int `ant:"default=3"`
	}
)

func (ImrLower) Configure(b *ant.ModelBuilder[ImrLower]) {
	b.Table("conf_imr_lowers")
	b.Key(&ImrLowers.Code).NotGenerated()
}

func (ImrPad) Configure(b *ant.ModelBuilder[ImrPad]) {
	b.Table("conf_imr_pads")
	b.Key(&ImrPads.Code).NotGenerated()
}

func (ImrToken) Configure(b *ant.ModelBuilder[ImrToken]) {
	b.Table("conf_imr_tokens")
	b.Key(&ImrTokens.ID).NotGenerated()
}

var (
	ImrLowers   = ant.Fields[ImrLower]()
	ImrPads     = ant.Fields[ImrPad]()
	ImrTokens   = ant.Fields[ImrToken]()
	ImrCodes    = ant.Fields[ImrCode]()
	ImrBlobs    = ant.Fields[ImrBlob]()
	ImrEvents   = ant.Fields[ImrEvent]()
	ImrSeats    = ant.Fields[ImrSeat]()
	ImrReadings = ant.Fields[ImrReading]()
	ImrTickets  = ant.Fields[ImrTicket]()
	ImrDocs     = ant.Fields[ImrDoc]()
	ImrPlans    = ant.Fields[ImrPlan]()
)

type InsertManyReadBackDB struct {
	ant.Context
	Tickets  ant.Table[ImrTicket]
	Docs     ant.Table[ImrDoc]
	Plans    ant.Table[ImrPlan]
	Events   ant.Table[ImrEvent]
	Seats    ant.Table[ImrSeat]
	Readings ant.Table[ImrReading]
	Blobs    ant.Table[ImrBlob]
	Codes    ant.Table[ImrCode]
	Lowers   ant.Table[ImrLower]
	Pads     ant.Table[ImrPad]
	Tokens   ant.Table[ImrToken]
}

// statementLog keeps the SQL of every statement.
type statementLog struct{ sql []string }

func (l *statementLog) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	l.sql = append(l.sql, s.SQL)

	return ctx, nil
}

func (*statementLog) After(context.Context, *ant.Statement, ant.Outcome) {}

func insertManyReadBackDDL(name string) []string {
	key := fixture.Serials[name]

	total := "INT GENERATED ALWAYS AS (qty * price) STORED"
	uuid := "VARCHAR(36) DEFAULT (UUID())"
	at := "DATETIME(6)"
	blob := "VARBINARY(16)"
	token := "VARCHAR(36)"

	switch name {
	case "postgres":
		uuid = "TEXT DEFAULT gen_random_uuid()::text"
		at = "TIMESTAMPTZ"
		blob = "BYTEA"
		token = "UUID"
	case "sqlite":
		uuid = "TEXT DEFAULT (lower(hex(randomblob(16))))"
		at = "TIMESTAMP"
		blob = "BLOB"
	case "sqlserver":
		total = "AS (qty * price) PERSISTED"
		uuid = "NVARCHAR(36) DEFAULT CAST(NEWID() AS NVARCHAR(36))"
		at = "DATETIME2"
	}

	return []string{
		`CREATE TABLE conf_imr_tickets (id ` + key + `, title VARCHAR(50) NOT NULL UNIQUE,
			status VARCHAR(20) NOT NULL DEFAULT 'open', priority INT NOT NULL DEFAULT 3,
			qty INT NOT NULL, price INT NOT NULL, total ` + total + `)`,
		`CREATE TABLE conf_imr_docs (id ` + uuid + ` NOT NULL PRIMARY KEY,
			title VARCHAR(50) NOT NULL)`,
		`CREATE TABLE conf_imr_plans (code VARCHAR(20) NOT NULL PRIMARY KEY,
			name VARCHAR(50) NOT NULL, tier INT NOT NULL DEFAULT 3)`,
		`CREATE TABLE conf_imr_events (kind VARCHAR(20) NOT NULL,
			status VARCHAR(20) NOT NULL DEFAULT 'new')`,
		`CREATE TABLE conf_imr_seats (hall VARCHAR(20) NOT NULL, num INT NOT NULL,
			class VARCHAR(20) NOT NULL DEFAULT 'standard', PRIMARY KEY (hall, num))`,
		`CREATE TABLE conf_imr_readings (at ` + at + ` NOT NULL PRIMARY KEY,
			unit VARCHAR(5) NOT NULL DEFAULT 'c')`,
		`CREATE TABLE conf_imr_blobs (code ` + blob + ` NOT NULL PRIMARY KEY,
			tier INT NOT NULL DEFAULT 3)`,
		`CREATE TABLE conf_imr_codes (code CHAR(5) NOT NULL PRIMARY KEY,
			tier INT NOT NULL DEFAULT 3)`,
		`CREATE TABLE conf_imr_lowers (code VARCHAR(5) NOT NULL PRIMARY KEY,
			tier INT NOT NULL DEFAULT 3)`,
		`CREATE TABLE conf_imr_pads (code CHAR(5) NOT NULL PRIMARY KEY,
			tier INT NOT NULL DEFAULT 3)`,
		`CREATE TABLE conf_imr_tokens (id ` + token + ` NOT NULL PRIMARY KEY,
			tier INT NOT NULL DEFAULT 3)`,
	}
}

// InsertMany reads back what the database filled, as Insert does: keys and
// columns with a default that a row left zero, and computed columns (#371).
func TestConformanceInsertManyReadsBackWhatTheDatabaseFilled(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		// SQLite refuses DEFAULT in a VALUES list, so InsertMany can't leave a
		// column to its default there yet (#372).
		leavesDefaults := func(t *testing.T) {
			t.Helper()

			if target.Name == "sqlite" {
				t.Skip("#372: SQLite refuses DEFAULT in a VALUES list")
			}
		}

		for _, stmt := range insertManyReadBackDDL(target.Name) {
			_, err := target.DB.ExecContext(ctx, stmt)
			require.NoError(t, err)
		}

		t.Cleanup(func() {
			for _, table := range []string{
				"conf_imr_tickets",
				"conf_imr_docs",
				"conf_imr_plans",
				"conf_imr_events",
				"conf_imr_seats",
				"conf_imr_readings",
				"conf_imr_blobs",
				"conf_imr_codes",
				"conf_imr_lowers",
				"conf_imr_pads",
				"conf_imr_tokens",
			} {
				_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE "+table)
			}
		})

		db, err := ant.Open[InsertManyReadBackDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		// matches checks each ticket against its stored row, found by title.
		matches := func(t *testing.T, tickets []*ImrTicket) {
			t.Helper()

			for _, e := range tickets {
				stored, err := db.Tickets.Where(ant.Eq(&ImrTickets.Title, e.Title)).Single(ctx)
				require.NoError(t, err)
				require.Equal(t, *stored, *e, "the struct holds what was stored")
			}
		}

		tickets := func(prefix string, n int) []*ImrTicket {
			out := make([]*ImrTicket, n)

			for i := range out {
				out[i] = &ImrTicket{Title: fmt.Sprintf("%s-%d", prefix, i), Qty: i + 1, Price: 10}
			}

			return out
		}

		t.Run("generated key, defaults and a computed column", func(t *testing.T) {
			leavesDefaults(t)

			rows := tickets("plain", 3)
			rows[2].Status = "closed"
			rows[2].Priority = 1

			n, err := db.Tickets.InsertMany(ctx, rows)
			require.NoError(t, err)
			require.EqualValues(t, 3, n)
			require.Equal(t, "open", rows[0].Status)
			require.Equal(t, 3, rows[1].Priority)
			require.Equal(t, "closed", rows[2].Status)
			require.Equal(t, 30, rows[2].Total)
			matches(t, rows)
		})

		t.Run("across batches", func(t *testing.T) {
			leavesDefaults(t)

			rows := tickets("batched", 5)
			rows[1].Status = "closed"

			_, err := db.Tickets.InsertMany(ctx, rows, ant.BatchSize(2))
			require.NoError(t, err)
			matches(t, rows)
		})

		t.Run("inside Tx", func(t *testing.T) {
			leavesDefaults(t)

			rows := tickets("tx", 2)

			err := db.Tx(ctx, func(tx *InsertManyReadBackDB) error {
				_, err := tx.Tickets.InsertMany(ctx, rows)

				return err
			})
			require.NoError(t, err)
			matches(t, rows)
		})

		t.Run("a failed call leaves the structs as they were", func(t *testing.T) {
			leavesDefaults(t)

			rows := tickets("failed", 3)
			rows[2].Title = rows[0].Title // unique violation in the second batch

			_, err := db.Tickets.InsertMany(ctx, rows, ant.BatchSize(2))
			require.Error(t, err)

			for _, e := range rows {
				require.Zero(t, e.ID)
				require.Empty(t, e.Status)
				require.Zero(t, e.Priority)
				require.Zero(t, e.Total)
			}
		})

		t.Run("a key given, a default left", func(t *testing.T) {
			leavesDefaults(t)

			log := &statementLog{}
			logged, err := ant.Open[InsertManyReadBackDB](
				ctx,
				target.Dialect,
				target.DSN,
				ant.WithInterceptor(log),
			)
			require.NoError(t, err)
			t.Cleanup(func() { logged.Close() })

			plans := []*ImrPlan{
				{Code: "free", Name: "Free"},
				{Code: "pro", Name: "Pro", Tier: 1},
				{Code: "team", Name: "Team"},
			}

			_, err = logged.Plans.InsertMany(ctx, plans)
			require.NoError(t, err)
			require.Equal(t, []int{3, 1, 3}, []int{plans[0].Tier, plans[1].Tier, plans[2].Tier})

			inserts := 0

			for _, sql := range log.sql {
				if strings.HasPrefix(sql, "INSERT") {
					inserts++
				}
			}

			// Two statements: the rows leaving Tier to its default, and the one
			// that sets it.
			require.Equal(t, 2, inserts, "the rows go in batches, not one by one: %q", log.sql)
		})

		t.Run("every default given, a computed column", func(t *testing.T) {
			rows := tickets("given", 3)

			for _, e := range rows {
				e.Status, e.Priority = "open", 2
			}

			_, err := db.Tickets.InsertMany(ctx, rows)
			require.NoError(t, err)
			require.Equal(t, 30, rows[2].Total)
			matches(t, rows)
		})

		t.Run("a model with no key", func(t *testing.T) {
			leavesDefaults(t)

			events := []*ImrEvent{{Kind: "a"}, {Kind: "b"}}

			_, err := db.Events.InsertMany(ctx, events)
			require.NoError(t, err)

			if target.Dialect.SupportsReturning() {
				require.Equal(t, "new", events[1].Status)
			} else {
				require.Empty(t, events[1].Status, "with no key, there is no row to read it from")
			}
		})

		t.Run("a key of two columns", func(t *testing.T) {
			leavesDefaults(t)

			seats := []*ImrSeat{
				{Hall: "a", Num: 2},
				{Hall: "a", Num: 1, Class: "vip"},
				{Hall: "b", Num: 1},
			}

			_, err := db.Seats.InsertMany(ctx, seats)
			require.NoError(t, err)

			require.Equal(
				t,
				[]string{"standard", "vip", "standard"},
				[]string{seats[0].Class, seats[1].Class, seats[2].Class},
			)
		})

		t.Run("a time key outside UTC", func(t *testing.T) {
			leavesDefaults(t)

			zone := time.FixedZone("UTC+2", 2*60*60)
			readings := []*ImrReading{
				{At: time.Date(2026, 12, 8, 10, 0, 0, 0, zone)},
				{At: time.Date(2026, 12, 8, 11, 0, 0, 0, zone), Unit: "f"},
				// Finer than any database stores: the stored key differs from
				// the struct's.
				{At: time.Date(2026, 12, 8, 12, 0, 0, 123456789, zone)},
			}

			_, err := db.Readings.InsertMany(ctx, readings)
			require.NoError(t, err)

			require.Equal(
				t,
				[]string{"c", "f", "c"},
				[]string{readings[0].Unit, readings[1].Unit, readings[2].Unit},
			)
		})

		t.Run("a fixed-width key shorter than its column", func(t *testing.T) {
			leavesDefaults(t)

			codes := []*ImrCode{{Code: "ab"}, {Code: "cd", Tier: 1}, {Code: "ef"}}

			_, err := db.Codes.InsertMany(ctx, codes)
			require.NoError(t, err)
			require.Equal(t, []int{3, 1, 3}, []int{codes[0].Tier, codes[1].Tier, codes[2].Tier})
		})

		// The database compares the keys, as it stored them: what a Valuer
		// wrote, a CHAR padded, a uuid in its own form.
		t.Run("a key the database stores in another form", func(t *testing.T) {
			leavesDefaults(t)

			lowers := []*ImrLower{{Code: "AB"}, {Code: "Cd", Tier: 1}}
			_, err := db.Lowers.InsertMany(ctx, lowers)
			require.NoError(t, err)
			require.Equal(t, []int{3, 1}, []int{lowers[0].Tier, lowers[1].Tier})

			pads := []*ImrPad{{Code: "ab"}, {Code: "cd", Tier: 1}}
			_, err = db.Pads.InsertMany(ctx, pads)
			require.NoError(t, err)
			require.Equal(t, []int{3, 1}, []int{pads[0].Tier, pads[1].Tier})

			tokens := []*ImrToken{
				{ID: "AAAAAAAA-AAAA-AAAA-AAAA-AAAAAAAAAAAA"},
				{ID: "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", Tier: 1},
			}
			_, err = db.Tokens.InsertMany(ctx, tokens)
			require.NoError(t, err)
			require.Equal(t, []int{3, 1}, []int{tokens[0].Tier, tokens[1].Tier})
		})

		t.Run("a byte slice key", func(t *testing.T) {
			leavesDefaults(t)

			blobs := []*ImrBlob{
				{Code: []byte("a")},
				{Code: []byte("b"), Tier: 1},
				{Code: []byte("c")},
			}

			_, err := db.Blobs.InsertMany(ctx, blobs)
			require.NoError(t, err)
			require.Equal(t, []int{3, 1, 3}, []int{blobs[0].Tier, blobs[1].Tier, blobs[2].Tier})
		})

		t.Run("a key the database fills", func(t *testing.T) {
			leavesDefaults(t)

			docs := []*ImrDoc{{Title: "a"}, {Title: "b"}, {Title: "c"}}

			_, err := db.Docs.InsertMany(ctx, docs)

			if !target.Dialect.SupportsReturning() {
				require.ErrorIs(t, err, ant.ErrUnsupported, "as Insert refuses it")

				n, err := db.Docs.Count(ctx)
				require.NoError(t, err)
				require.Zero(t, n, "refused before it was written")

				return
			}

			require.NoError(t, err)

			for _, d := range docs {
				require.NotEmpty(t, d.ID)

				stored, err := db.Docs.Find(ctx, d.ID)
				require.NoError(t, err)
				require.Equal(t, d.Title, stored.Title)
			}

			docs[0].Title = "published"
			n, err := db.Docs.UpdateMany(ctx, docs[:1], ant.F(&ImrDocs.Title))
			require.NoError(t, err)
			require.EqualValues(t, 1, n, "the key read back finds the row")
		})
	})
}
