package rawsql

import "github.com/skudra-go/ant"

// Statements here are right on at least one database ant supports, so antvet
// stays silent on them (#522).

// Report reads a view, which may have columns the model leaves out.
type Report struct { // want Report:"table unknown"
	ID int64
}

func (Report) Configure(b *ant.ModelBuilder[Report]) { b.View("reports") }

// Imported is a table ant's migrations leave alone, which may have columns
// the model leaves out.
type Imported struct { // want Imported:"table unknown"
	ID int64
}

func (Imported) Configure(b *ant.ModelBuilder[Imported]) { b.ExcludeFromMigrations() }

// Stat is no model, only a row that probes are taken of, so a table named
// stats is none of its.
type Stat struct {
	ID int64
}

var St = ant.Fields[Stat]() // want St:"probe of rawsql.Stat"

// Old's column is in mixed case, which MySQL, SQLite and SQL Server match in
// any case.
type Old struct {
	ID       int64
	UserName string `ant:"column=UserName"`
}

type Views struct {
	ant.Context
	Reports   ant.Table[Report]
	Importeds ant.Table[Imported]
	Olds      ant.Table[Old]
}

func silent(db *Views) {
	// PostgreSQL names an output after its function.
	ant.Raw[Customer](db, `SELECT name, count(*) FROM customers GROUP BY name ORDER BY count DESC`)
	ant.Raw[Customer](db, `SELECT lower(name) FROM customers ORDER BY lower`)

	// Every PostgreSQL table has system columns.
	ant.Raw[Customer](db, `SELECT ctid, id FROM customers WHERE xmin::text::bigint > 5`)
	ant.Raw[Customer](db, `SELECT c.tableoid::regclass FROM customers c`)

	// MySQL, MariaDB and SQLite take output names in HAVING and WHERE.
	ant.Raw[Customer](db, `SELECT name, count(*) n FROM customers GROUP BY name HAVING n > 1`)
	ant.Raw[Order](db, `SELECT total * 2 AS dbl FROM orders WHERE dbl > 5`)

	// A normalization form is no column.
	ant.Raw[Customer](db, `SELECT id FROM customers WHERE normalize(name, NFC) = ? OR name IS NFD NORMALIZED`)

	// Views, unmanaged tables and tables of rows that are no model.
	ant.Raw[Report](db, `SELECT id, total FROM reports`)
	ant.Raw[Imported](db, `SELECT id, extra FROM importeds`)
	ant.Raw[Stat](db, `SELECT s.id FROM stats s WHERE s.archived = false`)

	// A column tagged in mixed case, written as MySQL matches it.
	ant.Raw[Old](db, `SELECT id, username FROM olds`)
}
