package migrations

import (
	"context"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/schema"
)

// wipeCase is what a database holds before reset, which no order of "all views,
// then all tables" drops.
type wipeCase struct {
	name string
	// other says the case uses a second schema, whose name replaces OTHER, as
	// the default one's does HOME.
	other bool
	sql   []string
}

var wipeCases = map[string][]wipeCase{
	"postgres": {
		{
			name: "a function that a default, a check and a column use",
			sql: []string{
				"CREATE FUNCTION one() RETURNS int LANGUAGE sql IMMUTABLE AS 'SELECT 1'",
				"CREATE TYPE mood AS ENUM ('ok')",
				"CREATE SEQUENCE numbers",
				"CREATE TABLE a (id int DEFAULT one() CHECK (id >= one()), n int DEFAULT nextval('numbers'), m mood, twice int GENERATED ALWAYS AS (id * one()) STORED)",
				"CREATE VIEW va AS SELECT id FROM a",
				"CREATE VIEW vb AS SELECT id FROM va",
			},
		},
		{name: "keys between two schemas", other: true, sql: keysBetweenSchemas},
	},
	"sqlite": {
		{
			name: "views of views and triggers",
			sql: []string{
				"CREATE TABLE a (id int PRIMARY KEY, b_id int REFERENCES b (id))",
				"CREATE TABLE b (id int PRIMARY KEY, a_id int REFERENCES a (id))",
				"CREATE VIEW va AS SELECT id FROM a",
				"CREATE VIEW vb AS SELECT id FROM va",
				"CREATE TRIGGER ta AFTER INSERT ON a BEGIN UPDATE b SET a_id = new.id; END",
			},
		},
	},
	"mysql": mysqlWipes,
	"mariadb": append(
		[]wipeCase{{
			name: "a sequence a default uses",
			sql: []string{
				"CREATE SEQUENCE numbers",
				"CREATE TABLE a (id int DEFAULT (NEXT VALUE FOR numbers))",
			},
		}},
		mysqlWipes...,
	),
	"sqlserver": {
		{
			name: "a function that a default, a check and a column use",
			sql: []string{
				"CREATE FUNCTION one() RETURNS int AS BEGIN RETURN 1 END",
				"CREATE TABLE a (id int CONSTRAINT a_id DEFAULT dbo.one(), CONSTRAINT a_check CHECK (id >= dbo.one()), twice AS id * dbo.one())",
			},
		},
		{
			name: "views and functions bound to each other",
			sql: []string{
				"CREATE TYPE code FROM varchar(10)",
				"CREATE SEQUENCE numbers",
				"CREATE TABLE a (id int NOT NULL DEFAULT NEXT VALUE FOR numbers, c code)",
				"CREATE VIEW z_first WITH SCHEMABINDING AS SELECT id FROM dbo.a",
				"CREATE VIEW a_second WITH SCHEMABINDING AS SELECT id FROM dbo.z_first",
				"CREATE FUNCTION m_third() RETURNS TABLE WITH SCHEMABINDING AS RETURN SELECT id FROM dbo.a_second",
				"CREATE VIEW b_fourth WITH SCHEMABINDING AS SELECT id FROM dbo.m_third()",
				"CREATE FUNCTION a_fifth() RETURNS int WITH SCHEMABINDING AS BEGIN RETURN (SELECT max(id) FROM dbo.b_fourth) END",
				"CREATE PROCEDURE p AS SELECT id FROM dbo.a",
				"CREATE TRIGGER t ON a AFTER INSERT AS SELECT 1",
			},
		},
		{
			name: "a check whose function reads its table, history, a synonym",
			sql: []string{
				"CREATE TABLE a (id int NOT NULL)",
				"CREATE FUNCTION total() RETURNS int WITH SCHEMABINDING AS BEGIN RETURN (SELECT count(id) FROM dbo.a) END",
				"ALTER TABLE a ADD CHECK (dbo.total() < 10)",
				"CREATE TABLE h (id int PRIMARY KEY, f datetime2 GENERATED ALWAYS AS ROW START, u datetime2 GENERATED ALWAYS AS ROW END, PERIOD FOR SYSTEM_TIME (f, u)) WITH (SYSTEM_VERSIONING = ON (HISTORY_TABLE = dbo.h_old))",
				"CREATE SYNONYM other_a FOR dbo.a",
			},
		},
		{name: "keys between two schemas", other: true, sql: keysBetweenSchemas},
		{
			name:  "a function of the other schema",
			other: true,
			sql: []string{
				"CREATE SCHEMA OTHER",
				"CREATE FUNCTION one() RETURNS int AS BEGIN RETURN 1 END",
				"CREATE TABLE OTHER.a (id int CHECK (id >= dbo.one()))",
				"CREATE FUNCTION OTHER.two() RETURNS int AS BEGIN RETURN 2 END",
				"CREATE TABLE b (id int DEFAULT OTHER.two())",
			},
		},
	},
}

var keysBetweenSchemas = []string{
	"CREATE SCHEMA OTHER",
	"CREATE TABLE OTHER.parents (id int NOT NULL PRIMARY KEY)",
	"CREATE TABLE children (id int NOT NULL PRIMARY KEY, parent_id int, FOREIGN KEY (parent_id) REFERENCES OTHER.parents (id))",
	"CREATE TABLE OTHER.grandchildren (id int, child_id int, FOREIGN KEY (child_id) REFERENCES HOME.children (id))",
}

var mysqlWipes = []wipeCase{
	{
		name: "tables in a circle, views, routines and events",
		sql: []string{
			"CREATE TABLE a (id int PRIMARY KEY, b_id int)",
			"CREATE TABLE b (id int PRIMARY KEY, a_id int, FOREIGN KEY (a_id) REFERENCES a (id))",
			"ALTER TABLE a ADD FOREIGN KEY (b_id) REFERENCES b (id)",
			"CREATE VIEW va AS SELECT id FROM a",
			"CREATE VIEW vb AS SELECT id FROM va",
			"CREATE FUNCTION one() RETURNS int DETERMINISTIC RETURN 1",
			"CREATE PROCEDURE p() SELECT 1",
			"CREATE EVENT e ON SCHEDULE EVERY 1 YEAR DO SELECT 1",
			"CREATE TRIGGER t BEFORE INSERT ON a FOR EACH ROW SET new.id = 1",
		},
	},
	{name: "keys between two schemas", other: true, sql: keysBetweenSchemas},
}

// Reset leaves nothing behind, whatever was there and whatever used it: the same
// script runs again after it. A model can name the default schema, which is then
// in the list twice.
func TestWipeLeavesNothing(t *testing.T) {
	defaultSchema := map[string]string{
		"postgres":  "SELECT current_schema()",
		"mysql":     "SELECT DATABASE()",
		"mariadb":   "SELECT DATABASE()",
		"sqlserver": "SELECT SCHEMA_NAME()",
	}

	for _, database := range []string{"postgres", "sqlite", "mysql", "mariadb", "sqlserver"} {
		for _, c := range wipeCases[database] {
			t.Run(c.name, func(t *testing.T) {
				testdb.ForOnly(t, []string{database}, func(t *testing.T, target testdb.Target) {
					ctx := t.Context()

					m, err := schema.Of(target.Dialect)
					require.NoError(t, err)

					conn, err := target.DB.Conn(ctx)
					require.NoError(t, err)

					defer conn.Close()

					schemas := []string{""}

					var home string

					if query := defaultSchema[target.Name]; query != "" {
						require.NoError(t, conn.QueryRowContext(ctx, query).Scan(&home))

						schemas = append(schemas, home)
					}

					other := "wiped_" + strings.ToLower(rand.Text())
					names := strings.NewReplacer("OTHER", other, "HOME", home)

					if c.other {
						schemas = append(schemas, other)

						t.Cleanup(func() { dropSchema(t, target, other) })
					}

					run := func(statements []string) {
						t.Helper()

						for _, statement := range statements {
							_, err := conn.ExecContext(ctx, statement)
							require.NoError(t, err, statement)
						}
					}

					for round := range 2 {
						for _, statement := range c.sql {
							if round > 0 && statement == "CREATE SCHEMA OTHER" {
								continue // Wipe keeps the schema
							}

							run([]string{names.Replace(statement)})
						}

						statements, err := m.Runner.Wipe(ctx, m, conn, schemas)
						require.NoError(t, err)

						run(statements)
					}
				})
			})
		}
	}
}

// dropSchema removes a schema that is not in the test's own database, or is
// outside its schema, so that nothing stays on the server.
func dropSchema(t *testing.T, target testdb.Target, name string) {
	t.Helper()

	drop := "DROP SCHEMA IF EXISTS " + name

	switch target.Name {
	case "sqlserver":
		return // it goes with the database
	case "postgres":
		drop += " CASCADE"
	}

	_, err := target.DB.ExecContext(context.Background(), drop)
	require.NoError(t, err)
}
