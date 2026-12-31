package schema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
)

// ErrUnsupported reports a dialect with no migration support, one without the
// part of it a command needs, or a change its database cannot make.
var ErrUnsupported = errors.New("ant: not supported by the dialect's migrations")

// Typed is implemented by Go types that know their column type, such as
// ant.JSON. It is how a custom type joins migrations without configuration.
type Typed interface {
	ColumnType(dialect string) string
}

// Facets are the sizes configured on a column.
type Facets struct {
	Length    int
	Fixed     bool // Length is exact, not a limit
	Precision int
	Scale     int
	// Long asks for a string with no length to have no practical limit
	// either, as text: a database whose plain string has one, as MySQL's
	// varchar(255), gives a longer type.
	Long bool
}

// Failure is what a driver reports beyond its error message.
type Failure struct {
	Offset int    // where in the script it happened, in characters from 1, or 0
	Detail string // the database's explanation, such as the duplicated value
	Hint   string // the database's suggestion
}

// Querier runs read queries, on a pool, a connection, or a transaction.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Dialect is a database's migration support. It is made of parts, each a small
// interface, so that a database can be supported a part at a time, and a
// project can change one part of a built-in dialect and keep the rest:
//
//	m, err := schema.Of(sqlite.Dialect)
//	m.DDL = strictTables{m.DDL} // embeds the DDL it replaces, and overrides Statements
//	db, err := ant.Open[AppDB](ctx, sqlite.Dialect, dsn, ant.WithMigrations(m))
//
// Every method of a part, except those of Names, takes the whole dialect, and
// reaches the other parts, and its own, through it. So a replaced part is what
// every other part uses too: a table SQLite rebuilds is created by the DDL that
// replaced SQLite's.
//
// A part that is nil leaves out what needs it, and those commands report
// ErrUnsupported with the part named: a dialect with Names, Types and DDL can
// generate migrations, one with a Runner too can apply them, and one with an
// Inspector too can check a live database for drift and create tables with
// EnsureCreated.
type Dialect struct {
	// Name is the dialect's name, as dialect.Dialect gives it. Snapshots record
	// it, so a project that runs on several databases keeps them apart.
	Name string
	// Names quotes names and says how long they can be.
	Names Names
	// Types says which column type holds a Go type.
	Types Types
	// DDL writes the changes of a plan as SQL.
	DDL DDL
	// Inspector reads the schema of a live database.
	Inspector Inspector
	// Runner runs migration files and keeps their history.
	Runner Runner
}

// Names quotes names and says how long they can be. Its methods take no
// dialect, as they are what every other part builds on.
type Names interface {
	// Quote quotes a name, as dialect.Dialect does.
	Quote(name string) string
	// Placeholder returns the bind parameter for position n, counted from 1.
	Placeholder(n int) string
	// MaxIdentifier is the longest name the database keeps, in bytes, or 0 for
	// no limit. A longer name ant makes up is shortened with a hash, and one a
	// model gives is refused, since the database would cut it without a word.
	MaxIdentifier() int
}

// Types says which column type holds a Go type, and writes values as SQL.
type Types interface {
	// ColumnType maps a Go type to a column type. A pointer or a nullable
	// wrapper has already been removed. It reports false for a type with no
	// obvious column, which a model then names with ColumnBuilder.Type.
	ColumnType(d *Dialect, t reflect.Type, f Facets) (string, bool)
	// Zero returns the literal that fills a new NOT NULL column in existing
	// rows, or "" if the type has no obvious one.
	Zero(d *Dialect, columnType string) string
	// Literal writes a Go value as a SQL literal: a string, a bool, an integer,
	// or nil for NULL.
	Literal(d *Dialect, value any) string
	// Enum says how column holds one of an enum's values: as a type of its own
	// that the schema creates, as PostgreSQL's CREATE TYPE, as an inline type,
	// as MySQL's ENUM('a', 'b'), or as a string checked against the values.
	Enum(d *Dialect, column string, e *Enum) EnumColumn
	// NextValue returns the default that draws a column's value from a
	// sequence. A database with no sequences returns an error saying so.
	NextValue(d *Dialect, sequence string) (string, error)
}

// EnumColumn is how a database holds an enum in a column.
type EnumColumn struct {
	// Type is the column's type.
	Type string
	// Named says Type is the enum's own type, which the schema creates and
	// drops with CreateEnum and DropEnum.
	Named bool
	// Check, if set, is a check constraint's expression that keeps the column
	// to the enum's values.
	Check string
}

// DDL writes the changes of a plan as SQL.
type DDL interface {
	// Prepare returns the changes this database makes for the plan, in the
	// order it makes them. Most return p.Changes as they are. SQLite rebuilds a
	// table for the changes ALTER TABLE cannot make, and SQL Server drops what
	// depends on a column around a change to it. p.From and p.To give the two
	// schemas the plan was made from.
	Prepare(d *Dialect, p *Plan) ([]Change, error)
	// Statements returns the SQL for one change, without terminators. A change
	// the database cannot make is an error that says so, and one that is only a
	// warning, such as Repartition, has no statements.
	Statements(d *Dialect, c Change) ([]string, error)
}

// Inspector reads the schema of a live database.
type Inspector interface {
	// Inspect reads the tables of the live database in the given schemas. The
	// default schema is always included, and is reported with an empty name.
	Inspect(ctx context.Context, d *Dialect, q Querier, schemas []string) (*Schema, error)
	// Canonical returns target as the database itself would store it, which
	// removes differences of spelling, such as int and integer, when comparing
	// with Inspect's result. PostgreSQL creates the tables in a throwaway form
	// to see; a database that stores what it is given returns target with only
	// what it cannot store left out.
	Canonical(ctx context.Context, d *Dialect, conn *sql.Conn, target *Schema) (*Schema, error)
	// SameExpression reports whether two stored expressions mean the same, when
	// their text differs. Canonical settles most spelling, but a server can print
	// one expression in two ways, depending on how it got there.
	SameExpression(d *Dialect, a, b string) bool
	// DefaultSchema names the schema that a table with no schema is in, or ""
	// for a database with none.
	DefaultSchema(ctx context.Context, d *Dialect, q Querier) (string, error)
	// RelationColumns returns the columns of the table or view ref names, as a
	// query of it would find it, in their order. found is false if there is
	// none. drift compares them with the views that read-only models read.
	RelationColumns(
		ctx context.Context,
		d *Dialect,
		q Querier,
		ref Ref,
	) (columns []string, found bool, err error)
	// ExternalTypes returns the types that the columns of s use that neither s
	// nor the database itself makes, such as a domain or an extension's type: a
	// migration made from s alone fails on an empty database without them. A
	// database with no such types returns nil.
	ExternalTypes(ctx context.Context, d *Dialect, q Querier, s *Schema) ([]ExternalType, error)
	// Summary describes the connected database for a person.
	Summary(ctx context.Context, d *Dialect, q Querier) (*Summary, error)
}

// Runner runs migration files, and writes what the history needs.
type Runner interface {
	// Split separates a script into statements, understanding the database's
	// quotes, comments and blocks. up runs statements one at a time, to name
	// the one that fails.
	Split(d *Dialect, script string) []string
	// ImplicitCommit reports whether the database commits the transaction when
	// it runs statement, as MySQL does for DDL. A file with such a statement
	// runs without a transaction, as it would end one anyway.
	ImplicitCommit(d *Dialect, statement string) bool
	// Lock takes a lock that lasts until the release function runs, so that only
	// one migrator works at a time. It gives up when ctx ends.
	Lock(
		ctx context.Context,
		d *Dialect,
		conn *sql.Conn,
		name string,
	) (release func(context.Context) error, err error)
	// DeferForeignKeys turns off foreign key checks on conn, before a file's
	// transaction begins, for a file that says -- ant:defer-foreign-keys, as
	// SQLite's table rebuilds do. check runs in the transaction, after the
	// file, and fails if any row breaks a foreign key; restore runs after the
	// transaction. A database that cannot returns an error saying so.
	DeferForeignKeys(
		ctx context.Context,
		d *Dialect,
		conn *sql.Conn,
	) (check func(context.Context, Querier) error, restore func(context.Context) error, err error)
	// Explain returns what the driver knows about a failure in a script.
	Explain(d *Dialect, err error) Failure
	// IsMissingTable reports whether err says a table does not exist.
	IsMissingTable(d *Dialect, err error) bool
	// SessionReset returns a statement that undoes session settings a script
	// changed, or "". Connections carry settings past a commit, and a pg_dump
	// file clears search_path, which would break whatever runs next.
	SessionReset(d *Dialect) string
	// Database returns the name of the connected database.
	Database(ctx context.Context, d *Dialect, q Querier) (string, error)
	// Guarded returns a statement that runs the given scripts only if condition
	// is true, for idempotent exports. Each script can hold several statements.
	Guarded(d *Dialect, condition string, scripts ...string) (string, error)
	// Wipe returns statements that remove everything in the given schemas. An
	// empty name means the default schema. q reads what there is, for a
	// database that cannot drop a schema whole, as SQLite cannot. The
	// statements run in order on q's connection, so they can change a setting
	// of the session and put it back, as MySQL's turn foreign key checks off.
	Wipe(ctx context.Context, d *Dialect, q Querier, schemas []string) ([]string, error)
}

// LockWarner is implemented by a DDL that knows which changes keep others from a
// table while they run, as building an index does on PostgreSQL. It is apart
// from DDL so that a dialect without it still compiles.
type LockWarner interface {
	// LockWarning says what waits while the change runs, and how to avoid that
	// on a large table, or is "".
	LockWarning(d *Dialect, c Change) string
}

// LockTimeouter is implemented by a Runner that can limit how long a statement
// waits for a lock. While a change waits, so does every later query of its
// table, behind it, so up gives up rather than keep an application waiting. It
// is apart from Runner so that a dialect without it still compiles.
type LockTimeouter interface {
	// LockTimeout returns the statement that sets the limit on a connection,
	// and the one that takes it off again, which is "" if the transaction's end
	// does. With inTx, set runs first in the transaction, and restore once it
	// has ended.
	LockTimeout(d *Dialect, timeout time.Duration, inTx bool) (set, restore string)
}

// SchemaFinder is implemented by a Runner that can tell whether a schema exists.
// A database checks the right to create one before it looks whether it is there,
// even with IF NOT EXISTS, so a user who has only the rights it needs is refused.
// It is apart from Runner so that a dialect without it still compiles.
type SchemaFinder interface {
	// HasSchema reports whether the schema exists, or false if the user can't
	// see it.
	HasSchema(ctx context.Context, d *Dialect, q Querier, name string) (bool, error)
}

// Warning returns what could go wrong with a change: its own warning, and what
// the DDL knows of the locks it takes.
func (d *Dialect) Warning(c Change) string {
	out := c.Warning()

	if w, ok := d.DDL.(LockWarner); ok {
		if locks := w.LockWarning(d, c); locks != "" {
			out = strings.TrimSpace(out + " " + upperFirst(locks, out == ""))
		}
	}

	return out
}

// upperFirst starts a sentence that follows another with a capital letter. A
// warning that stands alone follows "WARNING:", so it starts with a small one.
func upperFirst(s string, alone bool) string {
	if alone {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}

// ExternalType is a type that columns use and the schema does not create.
type ExternalType struct {
	// Name is the type as the columns name it, without an array's brackets.
	Name string
	// Kind says what it is: "a domain", "a composite type", or the like.
	Kind string
	// Extension is the extension that makes it, or "".
	Extension string
	// Columns are the columns that use it, as table.column.
	Columns []string
}

// Summary is a short description of a live database.
type Summary struct {
	Version           string
	Name              string
	Size              string
	Tables            []TableSummary
	MaterializedViews []TableSummary
}

// TableSummary is one table or materialized view in a Summary. Rows is the
// database's estimate.
type TableSummary struct {
	Name string
	Rows int64
	Size string
}

// FillNull returns the statement that gives every row of table that holds NULL
// in column the value of an SQL expression, for a column that becomes NOT NULL.
func (d *Dialect) FillNull(table Ref, column, value string) string {
	name := d.Quote(column)

	return "UPDATE " + d.Table(table) + " SET " + name + " = " + value +
		" WHERE " + name + " IS NULL"
}

// Provider is implemented by a dialect.Dialect that has migration support. It
// returns a new Dialect on each call, which the caller may change.
type Provider interface {
	Migrations() *Dialect
}

// Of returns d's migration support, which d provides through Provider, or
// ErrUnsupported. It takes any so that this package need not import package
// dialect.
func Of(d any) (*Dialect, error) {
	if p, ok := d.(Provider); ok {
		if out := p.Migrations(); out != nil {
			return out, nil
		}
	}

	if named, ok := d.(interface{ Name() string }); ok {
		return nil, fmt.Errorf("%w: %s has no migration support", ErrUnsupported, named.Name())
	}

	return nil, ErrUnsupported
}

// Part names one part of a Dialect.
type Part string

// The parts of a Dialect.
const (
	PartNames     Part = "Names"
	PartTypes     Part = "Types"
	PartDDL       Part = "DDL"
	PartInspector Part = "Inspector"
	PartRunner    Part = "Runner"
)

// Need returns an error wrapping ErrUnsupported if d is nil or lacks one of the
// parts, naming what is missing and what wanted it.
func (d *Dialect) Need(what string, parts ...Part) error {
	if d == nil {
		return fmt.Errorf("%w: %s needs migration support", ErrUnsupported, what)
	}

	var missing []string

	for _, p := range parts {
		var has bool

		switch p {
		case PartNames:
			has = d.Names != nil
		case PartTypes:
			has = d.Types != nil
		case PartDDL:
			has = d.DDL != nil
		case PartInspector:
			has = d.Inspector != nil
		case PartRunner:
			has = d.Runner != nil
		}

		if !has {
			missing = append(missing, string(p))
		}
	}

	if len(missing) == 0 {
		return nil
	}

	return fmt.Errorf(
		"%w: %s has no %s, which %s needs",
		ErrUnsupported,
		d.Name,
		strings.Join(missing, " or "),
		what,
	)
}

// Quote quotes a name with d's Names.
func (d *Dialect) Quote(name string) string { return d.Names.Quote(name) }

// MaxIdentifier is the longest name d keeps, or 0 for no limit.
func (d *Dialect) MaxIdentifier() int {
	if d == nil || d.Names == nil {
		return 0
	}

	return d.Names.MaxIdentifier()
}

// Statements returns the SQL for one change, with d's DDL.
func (d *Dialect) Statements(c Change) ([]string, error) { return d.DDL.Statements(d, c) }

// Literal writes a Go value as a SQL literal, with d's Types.
func (d *Dialect) Literal(value any) string { return d.Types.Literal(d, value) }

// Table writes a table's name, quoted, with its schema if it has one.
func (d *Dialect) Table(ref Ref) string {
	if ref.Schema == "" {
		return d.Quote(ref.Name)
	}

	return d.Quote(ref.Schema) + "." + d.Quote(ref.Name)
}

// List writes names quoted and separated by commas.
func (d *Dialect) List(names []string) string {
	quoted := make([]string, len(names))

	for i, name := range names {
		quoted[i] = d.Quote(name)
	}

	return strings.Join(quoted, ", ")
}

// NoDeferral is the error of DeferForeignKeys on a database that cannot turn
// foreign key checks off for a file. It wraps ErrUnsupported.
func NoDeferral(d *Dialect) error {
	return fmt.Errorf(
		"%w: %s cannot defer foreign key checks, which -- ant:defer-foreign-keys asks for",
		ErrUnsupported,
		d.Name,
	)
}
