// want package:"models Customer=customers Order=orders Region=geo.regions Legacy=old_legacy"

// Package rawsql passes SELECT statements to ant.Raw and ant.FromRaw, which
// are checked against the models (#522).
package rawsql

import (
	"context"
	"time"

	"github.com/skudra-go/ant"

	"models"
)

type Customer struct {
	ID        int64
	Name      string
	Email     string
	Mail      string `ant:"column=e_mail"`
	Secret    string `ant:"-"`
	CreatedAt time.Time
	Orders    []Order
	Audit
	Address Address `ant:"embedded,prefix=addr_"`
}

type Audit struct {
	UpdatedBy string
}

type Address struct {
	City string
}

type Order struct {
	ID         int64
	CustomerID int64
	Total      float64
}

type DB struct {
	ant.Context
	Customers ant.Table[Customer]
	Orders    ant.Table[Order]
	Regions   ant.Table[models.Region]
	Legacies  ant.Table[Legacy]
	Shifties  ant.Table[Shifty]
}

// Legacy's table is named in Configure.
type Legacy struct { // want Legacy:"table old_legacy"
	ID   int64
	Code string
}

func (Legacy) Configure(b *ant.ModelBuilder[Legacy]) { b.Table("old_legacy") }

// Shifty's table depends on a branch, so the analyzer does not know it.
type Shifty struct { // want Shifty:"table unknown"
	ID int64
}

var archived bool

func (Shifty) Configure(b *ant.ModelBuilder[Shifty]) {
	if archived {
		b.Table("archived_shifties")
	}
}

// CustomerRow is no model: a row a raw query fills.
type CustomerRow struct {
	ID         int64
	Name       string
	OrderCount int
}

const base = "SELECT id, emial "

const joined = `
	SELECT c.*
	FROM customers c
	JOIN orders o ON o.customer_id = c.id
	WHERE o.totl > 100`

func queries(ctx context.Context, db *DB, table string) {
	ant.Raw[Customer](db, `SELECT id, emial FROM customers`) // want `column emial is not in customers \(Customer\); did you mean Customer\.Email \(email\)\?`
	ant.Raw[Customer](db, `SELECT c.id, c.nmae FROM customers AS c`) // want `column nmae is not in customers \(Customer\); did you mean Customer\.Name \(name\)\?`
	ant.Raw[Customer](db, `SELECT id FROM customers WHERE email = ? AND name = $2`)

	// A table no model maps to may be a view or a table of its own: silent,
	// even when it looks like a model's table misspelled.
	ant.Raw[Customer](db, `SELECT id, emial FROM customer`)
	ant.Raw[Customer](db, `SELECT anything FROM report_view`)

	// Joins: each column is looked up on the table its alias names.
	ant.Raw[Customer](db, joined) // want `column totl is not in orders \(Order\); did you mean Order\.Total \(total\)\?`
	ant.Raw[Customer](db, `SELECT c.* FROM customers c JOIN orders o ON o.customer_id = c.id WHERE totl > 1`) // want `column totl is not in customers \(Customer\) or orders \(Order\); did you mean Order\.Total \(total\)\?`

	// A row type that is no model is filled by name, and ant leaves a column
	// with no field out, so only the columns read from tables are checked.
	ant.Raw[CustomerRow](db, `SELECT c.id, count(o.id) AS order_cnt FROM customers c LEFT JOIN orders o ON o.customer_id = c.id GROUP BY c.id`)
	ant.Raw[CustomerRow](db, `SELECT id, emial FROM customers`) // want `column emial is not in customers`
	ant.Raw[struct {
		Day time.Time
		N   int
	}](db, `SELECT date_trunc('day', created_at)::date AS day, count(*) AS n FROM customers WHERE email ILIKE ? GROUP BY 1`)
	ant.Raw[int](db, `SELECT count(*) FROM customers WHERE created_at > now() - interval '1 day'`)
	ant.Raw[any](db, `SELECT id, emial FROM customers`) // want `column emial is not in customers`
	ant.Raw[CustomerRow](db, `SELECT * FROM customers`)

	// Subqueries see their own tables and those of the queries around them.
	ant.Raw[Customer](db, `SELECT id FROM customers c WHERE EXISTS (SELECT 1 FROM orders o WHERE o.customer_id = c.id AND o.totl > 1)`) // want `column totl is not in orders`
	ant.Raw[Customer](db, `SELECT id FROM customers WHERE id IN (SELECT customer_id FROM orders WHERE total > 1 AND name <> '')`)
	ant.Raw[Customer](db, `SELECT id FROM customers c, (SELECT 1 AS emial) s WHERE emial = 1`)

	// A CTE's name hides a table, and its columns are its own.
	ant.Raw[Customer](db, `WITH customers AS (SELECT 1 AS emial) SELECT emial FROM customers`)
	ant.Raw[Customer](db, `WITH recent AS (SELECT id, emial FROM customers) SELECT id FROM recent`) // want `column emial is not in customers`

	// Quoted names keep their case: one in lower case is checked, one in mixed
	// case could only come from a naming the analyzer cannot see.
	ant.Raw[Customer](db, `SELECT c."emial" FROM customers c`) // want `column emial is not in customers`
	ant.Raw[Customer](db, `SELECT c."Email" FROM customers c`)

	// A quoted name with no table before it may be a string on MySQL and
	// SQLite, so it is not checked.
	ant.Raw[Customer](db, `SELECT id FROM customers WHERE name = "bob"`)
	ant.Raw[Customer](db, `SELECT "Email" FROM customers`)
	ant.Raw[Customer](db, `SELECT ID, Name FROM Customers`)

	// Tags rename, embed, prefix, and leave out columns.
	ant.Raw[Customer](db, `SELECT e_mail, updated_by, addr_city FROM customers`)
	ant.Raw[Customer](db, `SELECT mail FROM customers`)   // want `column mail is not in customers \(Customer\); did you mean Customer\.Mail \(e_mail\)\?`
	ant.Raw[Customer](db, `SELECT secret FROM customers`) // want `column secret is not in customers \(Customer\)`

	// A hint comes only for a near name: rank is two edits from name, too
	// many for a name of four letters.
	ant.Raw[Customer](db, `SELECT rank FROM customers`) // want `column rank is not in customers \(Customer\)$`

	// Configure names a table, here and in another package.
	ant.Raw[Legacy](db, `SELECT id, cod FROM old_legacy`) // want `column cod is not in old_legacy \(Legacy\); did you mean Legacy\.Code \(code\)\?`
	ant.Raw[Legacy](db, `SELECT id, cod FROM legacies`)
	ant.Raw[models.Region](db, `SELECT id, label FROM geo.regions`)
	ant.Raw[models.Region](db, `SELECT id, name AS label FROM geo.regions`) // want `column name is not in geo\.regions \(Region\)`
	ant.Raw[models.Region](db, `SELECT id, name FROM regions`)
	ant.Raw[Shifty](db, `SELECT nope FROM shifties`)

	// Constants and their concatenations are read; anything else is not.
	ant.Raw[Customer](db, base+"FROM customers") // want `column emial is not in customers`
	ant.Raw[Customer](db, "SELECT emial FROM "+table)

	// FromRaw's statement must name real columns, and may return more than
	// the model's, which ant's own SELECT leaves out.
	ant.FromRaw[Customer](db, `SELECT *, rank() OVER (ORDER BY created_at) AS rnk FROM customers WHERE nmae = ?`) // want `column nmae is not in customers`
	ant.FromRaw[Customer](db, `SELECT *, 1 AS extra FROM customers`)

	// What is no SELECT, or not read for sure, is left alone.
	ant.Raw[any](db, `UPDATE customers SET emial = ?`)
	ant.Raw[Customer](db, "SELECT `emial` FROM customers")
	ant.Raw[Customer](db, `SELECT TOP 1 emial FROM customers`)

	// A report can be silenced.
	//antvet:ignore the column is added by a migration in this release
	ant.Raw[Customer](db, `SELECT id, nickname FROM customers`)
	ant.Raw[Customer](db, `SELECT id, nickname FROM customers`) //antvet:ignore added by a migration
}

// rows is generic: its row type is known only where it is instantiated.
func rows[T any](db *DB) {
	ant.Raw[T](db, `SELECT id, emial AS mail FROM customers`) // want `column emial is not in customers`
}
