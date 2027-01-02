package dialect

import (
	"slices"
	"sync"

	"github.com/skudra-go/ant/internal/errs"
)

// Feature names something that not every database has.
type Feature string

// The features a dialect can lack. Render reports one with ant.ErrUnsupported,
// rather than leaving the database to refuse the SQL.
const (
	FullJoin        Feature = "FULL JOIN"
	LateralJoin     Feature = "lateral joins"
	Merge           Feature = "MERGE"
	RowLocks        Feature = "row locks"
	ShareLocks      Feature = "FOR SHARE"
	OnConflict      Feature = "ON CONFLICT"
	ConflictWhere   Feature = "a condition on an upsert"
	ReturningInsert Feature = "returning rows from INSERT"
	ReturningUpdate Feature = "returning rows from UPDATE"
	ReturningDelete Feature = "returning rows from DELETE"
	DefaultKeyword  Feature = "DEFAULT in a VALUES list"
	DateCast        Feature = "CAST to date with CURRENT_DATE"
	DatePart        Feature = "DATE_PART"
	SubqueryWith    Feature = "WITH inside a subquery"
	// ReadOnlyInTx is making a transaction read-only once it has begun, as a
	// Tx nested in another does.
	ReadOnlyInTx Feature = "READ ONLY inside a transaction"
	// ExplainPlan is a statement that returns a query's plan as rows, which SQL
	// Server has only as a session setting.
	ExplainPlan Feature = "EXPLAIN"
	// DistinctNullsOrder is NULLS FIRST or NULLS LAST that moves NULLs in a
	// SELECT DISTINCT, which emulating it puts outside the select list.
	DistinctNullsOrder Feature = "NULLS FIRST or NULLS LAST against the default order in a SELECT DISTINCT"
)

// JSONStyle is how a database reads inside a JSON document.
type JSONStyle int

// The ways of reading inside a JSON document.
const (
	// JSONOperators is PostgreSQL's ->, ->>, ?, @> and jsonb functions.
	JSONOperators JSONStyle = iota
	// JSONMySQL is MySQL's JSON_EXTRACT, JSON_VALUE ... RETURNING and
	// JSON_CONTAINS, from 8.0.21.
	JSONMySQL
	// JSONMariaDB is MariaDB's JSON_EXTRACT, JSON_VALUE and JSON_CONTAINS.
	JSONMariaDB
	// JSONSQLite is SQLite's json_extract, json_type and json_each.
	JSONSQLite
	// JSONSQLServer is SQL Server's JSON_VALUE, JSON_QUERY and OPENJSON.
	JSONSQLServer
)

// Syntax says where a dialect's SQL differs from what Render writes, which is
// PostgreSQL's. The zero value changes nothing, so a dialect states only its
// differences.
type Syntax struct {
	// Missing lists the features the database lacks.
	Missing []Feature

	// OffsetFetch writes OFFSET n ROWS FETCH NEXT m ROWS ONLY for paging, which
	// needs an ORDER BY, so one is added if the query has none.
	OffsetFetch bool
	// Unlimited is the LIMIT to write when a query has only an OFFSET, for a
	// database that cannot have one without the other.
	Unlimited string
	// Output writes OUTPUT INSERTED.x in place of RETURNING x.
	Output bool
	// DuplicateKey writes ON DUPLICATE KEY UPDATE in place of ON CONFLICT.
	DuplicateKey bool
	// EmptyValues writes VALUES () in place of DEFAULT VALUES.
	EmptyValues bool

	// NoILike turns ILIKE into a LIKE between lowered values.
	NoILike bool
	// NoFilter turns an aggregate's FILTER into a CASE inside it.
	NoFilter bool
	// FloatAvg casts the argument of AVG to a float, for a database whose AVG of
	// an integer column is an integer, with the fraction cut off.
	FloatAvg bool
	// NoNullsOrder turns NULLS FIRST and NULLS LAST into a CASE before the value,
	// for a database that sorts NULL below every value, as MySQL, MariaDB and SQL
	// Server do. Only an order that moves NULLs from there gets the CASE.
	NoNullsOrder bool
	// NoNestedOrder leaves the ORDER BY off a subquery, derived table or CTE with
	// no paging, for a database that refuses one there. It cannot change which
	// rows the nested query yields.
	NoNestedOrder bool
	// NoBooleans turns EXISTS used as a value into a CASE.
	NoBooleans bool
	// NoRowIn spells out multi-column IN as ORs.
	NoRowIn bool
	// IntegerDiv writes a division of integers that cuts the fraction off,
	// where / may not: "DIV" between the two (MySQL, MariaDB, where / divides
	// exactly), or "div" as a function of both (PostgreSQL, where the sum of a
	// bigint is a numeric, which / divides exactly). Empty writes /.
	IntegerDiv string
	// FloatDiv casts the left side of a division that is not of integers to a
	// float, for a database that keeps a whole decimal as an integer and divides
	// two integers as integers, with the fraction cut off (SQLite).
	FloatDiv bool
	// StoresFractions says an integer column keeps the fraction of a number
	// written to it, so one that can have a fraction is rounded first (SQLite).
	StoresFractions bool
	// CastIntegers writes a value bound in integer arithmetic as CAST(? AS
	// SIGNED), or UNSIGNED past the largest signed one, for MySQL, which takes
	// a bare ? beside a DECIMAL, such as a sum, as DECIMAL(65,30): the result
	// would come back with thirty zeros after the point.
	CastIntegers bool
	// FloatText says arithmetic reads text as a float, with the 15 digits that one
	// keeps, so a decimal bound as text is cast to a decimal there (MariaDB).
	FloatText bool
	// CastNumeric writes a bound decimal compared with an expression (a sum, a
	// max, arithmetic) as CAST(? AS NUMERIC), for a database that binds the
	// decimal's string Value as TEXT: a column's NUMERIC affinity converts the
	// text before comparing, but an expression's result has no affinity, and
	// the database orders every number before every text value (SQLite).
	CastNumeric bool
	// GroupsBySelected names a GROUP BY expression's copy in the select list by
	// its position in GROUP BY, and by its alias in HAVING and ORDER BY, for a
	// database whose placeholders are not numbered, as MySQL's and MariaDB's are
	// not: each copy binds its values apart, so the database sees different
	// expressions. Numbered placeholders need no flag: every copy is written with
	// the same ones. SQLite matches the copies by itself.
	GroupsBySelected bool
	// BareSets leaves the parentheses off UNION members.
	BareSets bool
	// ValuesUnion writes a VALUES source as SELECTs joined by UNION ALL, for a
	// database that cannot name its columns.
	ValuesUnion bool
	// UntypedValues leaves the casts off the bound values of a VALUES source,
	// for a database that takes their types from the values. PostgreSQL needs a
	// cast to the column's type on each, or it reads them as text.
	UntypedValues bool
	// UpdateFrom says an UPDATE can read other sources, as UPDATE t SET ... FROM
	// (VALUES ...) AS v WHERE t.id = v.id, so that SaveChanges writes changed
	// rows together.
	UpdateFrom bool
	// WrapLimitedIn puts a derived table around a subquery with a LIMIT or an
	// OFFSET inside IN, for a database that refuses it directly.
	WrapLimitedIn bool
	// CopyExcept reads the result of an EXCEPT through one more derived table, for
	// MySQL, which loses the row of a first side it knows to hold one row when it
	// looks a value up in the result. Unlimited keeps it from merging the two.
	CopyExcept bool
	// WrapSelfReads puts a derived table around a subquery of an UPDATE or DELETE
	// that reads the table being written, for a database that refuses such a read
	// but reads a derived table, which it materializes first.
	WrapSelfReads bool
	// SetReadsWritten says that a subquery in SET reads the rows the UPDATE has
	// changed already, rather than the rows as they were, so the values are
	// worked out before the first row is written.
	SetReadsWritten bool
	// SetInOrder says that SET runs from left to right, so that a value reads
	// what an earlier assignment gave a column. Those that read a column are
	// then written before the one that assigns it.
	SetInOrder bool
	// HintInSelect moves an optimizer hint to just after SELECT.
	HintInSelect bool
	// MergeSemicolon ends MERGE with the semicolon the database demands.
	MergeSemicolon bool
	// MergeHoldLock locks the key ranges a MERGE reads until it ends, for a
	// database whose MERGE otherwise lets two at once both find no row and
	// both insert it.
	MergeHoldLock bool
	// MergeOnce says that a MERGE takes one update and one delete of matched rows
	// at most. Several are then written as one, which picks its values by CASE.
	MergeOnce bool
	// NoLockOf leaves the OF table off a row lock, for a database that has no
	// such clause. It then locks the rows of every table the statement reads.
	NoLockOf bool
	// TransactSavepoints uses SAVE TRANSACTION, which has no release.
	TransactSavepoints bool
	// LocksDerived says that a row lock on a SELECT also locks the rows of the
	// tables that a derived table in its FROM reads. Without it, a lock there is
	// refused, since it would hold nothing.
	LocksDerived bool
	// LockInShareMode writes LOCK IN SHARE MODE in place of FOR SHARE.
	LockInShareMode bool
	// DuplicateHoldsShare says an insert that fails on a unique key leaves its
	// transaction a shared lock on the row that stopped it, as InnoDB does, even
	// past a rollback to a savepoint. Two transactions that both hold one
	// deadlock if they then lock the row for update.
	DuplicateHoldsShare bool
	// RetryEndsTx says a deadlock or serialization failure rolls back the whole
	// transaction, not only the statement, so a savepoint cannot recover from it.
	RetryEndsTx bool
	// RecursiveUnionAll writes a recursive WITH without RECURSIVE and joins its
	// members with UNION ALL, for a database that demands both. A CTE with a Key
	// then carries the path of keys that reached each row, which stops a cycle,
	// is read once per key, as UNION would leave it, and lifts the database's
	// limit on how deep the recursion goes.
	RecursiveUnionAll bool

	// RunsWhileStreaming says a connection can run a statement while it streams
	// the rows of another, as an Each loop does. Otherwise, on a transaction or
	// a context from UseConn, ant refuses a statement inside the loop with
	// ant.ErrQueryInEach, rather than leave the driver to fail or to wait for
	// rows nobody reads.
	RunsWhileStreaming bool

	// UTCTimes binds times in UTC, for a database whose columns drop the zone, so
	// that every stored time is on one clock. A time for a column that a model
	// declares date is bound as the day it shows in its own zone, at midnight: in
	// UTC, a midnight east of Greenwich is the day before.
	UTCTimes bool
	// Now, if set, is the current time as SQL, in the layout times are stored
	// in, for a database whose CURRENT_TIMESTAMP compares wrongly with them.
	// Without an override, SQLite binds the host clock in
	// TimeLayout; other dialects use CURRENT_TIMESTAMP.
	Now string
	// NowWithoutZone, if set, is the current time in UTC as SQL, for a column
	// that keeps no zone, on a database that also has a type that does. Compared
	// with such a column, CURRENT_TIMESTAMP is the clock of the session's zone.
	NowWithoutZone string
	// CurrentDate, if set, is the current date as SQL, on the clock times are
	// stored in, for a database whose CURRENT_DATE is on another one.
	CurrentDate string
	// TimeLayout, if set, binds a time as text in this layout, after UTCTimes
	// has put it in UTC, for a database that stores a time as text and whose
	// own date functions read only some layouts.
	TimeLayout string
	// ZeroTime, if set, is the text the zero time.Time binds as, for a database
	// that refuses what its driver writes for one: MySQL's driver writes
	// 0000-00-00, which the server's default sql_mode takes for no date. It
	// needs UTCTimes, which finds the time in whatever holds it.
	ZeroTime string
	// DecimalDigits, if set, refuses to bind a decimal.Decimal with more
	// significant digits than this, unless it is a whole number in int64's
	// range, for a database that stores a decimal as a float and would round
	// it with no error. The error is a *RangeError.
	DecimalDigits int
	// MaxRows, if set, is the most rows one VALUES list takes, which InsertMany
	// keeps its batches to.
	MaxRows int
	// BareCollation writes a collation's name as it is, for a database that
	// refuses a quoted one; a name of anything but letters, digits and
	// underscores is then refused, since it would be SQL.
	BareCollation bool
	// LateErrors says a write that returns rows can fail while they are read, as
	// MariaDB's RETURNING and SQL Server's OUTPUT do, rather than when the
	// statement is sent. ant then keeps the statement with its rows, to name it
	// in the error.
	LateErrors bool
	// SwapsGUIDs says the driver gives a UUID column's 16 bytes with the first
	// three groups byte-reversed, as SQL Server stores a uniqueidentifier. ant
	// then puts them in order for a type that keeps them as they come, such as
	// uuid.UUID.
	SwapsGUIDs bool
	// PlainValues says the driver writes and reads only what database/sql
	// converts, where pgx converts slices, maps and structs itself. Open then
	// refuses a field of a type database/sql can't pass or fill, naming it,
	// rather than leave the first write to fail with the driver's message.
	PlainValues bool

	// Explain is the command put before a query to read its plan, such as
	// EXPLAIN QUERY PLAN. The plan's text is in the last column of each row it
	// returns. Empty is EXPLAIN.
	Explain string
	// KeyStep is a query for the distance between the keys that one INSERT draws for
	// its rows, in their order, where LastInsertId is the first of them. It takes a
	// schema, empty for the current one, and a table, and gives no row for a table
	// whose keys may be others. It is set on a database that has no RETURNING and
	// reserves the keys of a statement together. Empty is a database where
	// LastInsertId gives the key of one row.
	KeyStep string
	// Truncate is the command put before a table name to empty it, such as
	// DELETE FROM for SQLite, which has no TRUNCATE TABLE statement. Empty is
	// TRUNCATE TABLE.
	Truncate string

	// JSON is how the database reads inside a JSON document.
	JSON JSONStyle
	// CharLength, if set, is the number of characters in a text as SQL, with ? for
	// the text, for a database whose LENGTH counts bytes or leaves some out.
	CharLength string
	// FixedCharLength, if set, is CharLength for a column of a fixed width, for a
	// database whose CharLength counts the spaces that pad it.
	FixedCharLength string
	// FinishesCanceled says the server finishes a statement whose context ended,
	// and commits it if it is outside a transaction, as the driver only closes
	// the connection.
	FinishesCanceled bool
	// WholeStatements says that a statement which fails, for whatever reason, leaves
	// nothing it wrote. Without it, a write of several rows gets a transaction even
	// if it is one statement: a trigger's RAISERROR on SQL Server, and RAISE(FAIL)
	// on SQLite, keep rows of a statement they fail.
	WholeStatements bool
	// Functions renames functions, such as LENGTH to LEN.
	Functions map[string]string
	// MaxParameters is the most bound values in one statement. The default is
	// PostgreSQL's 65535.
	MaxParameters int
	// NoArrayParams leaves an IN list that would pass MaxParameters as it is,
	// for a database that takes no array as a parameter. Otherwise such a list
	// of plain values of one type is bound as one array, = ANY(?).
	NoArrayParams bool
	// NoEnumTypes leaves off a cast to an enum type, for a database that holds
	// an enum in a column type of its own, as MySQL's ENUM, or as a string with
	// a check, so a value assigns to the column as it is.
	NoEnumTypes bool
	// TxSetting sets a database setting for the rest of the transaction, with a ?
	// for its name and for its value, as an expression a SELECT can hold. Without
	// it, ant.WithTxSetting is not supported.
	TxSetting string
	// ValueType names the type to cast a bound value to where no column or
	// expression beside it gives it one, as in a CASE whose results are all bound
	// values. It returns "" for a value that needs no cast. Nil casts none.
	// returned says the statement returns the value, so no column takes it or is
	// compared with it: a cast that depends on the session, as of a time, is only
	// right there.
	ValueType func(v any, returned bool) string
	// BackslashEscapes says a backslash inside a quoted string escapes the next
	// character, in both '...' and "...", as MySQL and MariaDB read strings
	// under the default sql_mode. Under NO_BACKSLASH_ESCAPES a backslash is an
	// ordinary character. The client cannot see sql_mode, so ant assumes the
	// default and misreads a string that ends in a backslash there (#480).
	BackslashEscapes bool
	// EStringBackslashEscapes says a backslash inside an E'...' or e'...'
	// string escapes the next character, as PostgreSQL reads them. A plain
	// '...' keeps the standard reading, where a backslash is an ordinary
	// character.
	EStringBackslashEscapes bool
	// BacktickNames says `...` quotes a name, as on MySQL, MariaDB and SQLite,
	// so raw SQL is not searched for arguments inside one.
	BacktickNames bool
	// BracketNames is the same for [...], as on SQL Server and SQLite. Elsewhere
	// a bracket is an array's, and holds arguments.
	BracketNames bool
	// NestedComments says a /* inside a comment opens another, as on PostgreSQL
	// and SQL Server.
	NestedComments bool
	// HashComments says # starts a comment that ends with the line, and that --
	// does only with a space after it, as on MySQL and MariaDB, where 5--1 is 6.
	HashComments bool
	// NoDollarQuotes says $tag$...$tag$ is not a string, as anywhere but on
	// PostgreSQL.
	NoDollarQuotes bool
	// BindInt8AsInt64 rewrites a Go int8 bound value (and a named type whose
	// kind is int8) to int64 before the driver sees it. go-mssqldb encodes a
	// one-byte int as an unsigned tinyint byte, so a negative value wraps
	// (-5 becomes 251) even though ant maps int8 to a signed smallint column.
	// int16 and wider encode with a signed width and are unaffected.
	BindInt8AsInt64 bool
	// TypedBytes binds a value whose Go type is bytes as what its column holds.
	// go-mssqldb sends bytes as varbinary and a NULL of no type as nvarchar, and
	// SQL Server reads varbinary put in an nvarchar column as UTF-16, so a
	// json.RawMessage came back as other characters, and refuses nvarchar in a
	// varbinary column, NULL or not (error 257). So text goes as a string, and a
	// NULL for a binary column as a binary one.
	TypedBytes bool
}

// Lacks reports whether the database is missing f.
func (s *Syntax) Lacks(f Feature) bool { return slices.Contains(s.Missing, f) }

// ParameterLimit returns the most bound values in one statement.
func (s *Syntax) ParameterLimit() int {
	if s.MaxParameters == 0 {
		return 65535
	}

	return s.MaxParameters
}

// ExplainCommand returns the command put before a query to read its plan.
func (s *Syntax) ExplainCommand() string {
	if s.Explain == "" {
		return "EXPLAIN "
	}

	return s.Explain + " "
}

// TruncateCommand returns the command put before a table name to empty it.
func (s *Syntax) TruncateCommand() string {
	if s.Truncate == "" {
		return "TRUNCATE TABLE "
	}

	return s.Truncate + " "
}

// SavepointCommands returns the commands that take a savepoint's name. An empty
// release means the database has no such command, and nothing needs running.
func (s *Syntax) SavepointCommands() (save, rollback, release string) {
	if s.TransactSavepoints {
		return "SAVE TRANSACTION ", "ROLLBACK TRANSACTION ", ""
	}

	return "SAVEPOINT ", "ROLLBACK TO SAVEPOINT ", "RELEASE SAVEPOINT "
}

// Syntactic is implemented by a dialect whose SQL differs from PostgreSQL's.
type Syntactic interface {
	Syntax() *Syntax
}

var standard Syntax

// SyntaxOf returns d's syntax.
func SyntaxOf(d Dialect) *Syntax {
	if s, ok := d.(Syntactic); ok {
		return s.Syntax()
	}

	return &standard
}

// Supports reports whether d's database has f.
func Supports(d Dialect, f Feature) bool { return !SyntaxOf(d).Lacks(f) }

var (
	statesMu sync.RWMutex
	states   []func(error) string
)

// RegisterErrors adds a function that turns a driver's error into a SQLSTATE
// code, or "" for an error it doesn't know. A dialect calls it when imported for
// the drivers ant knows. An app calls it, from an init function, for one ant
// doesn't:
//
//	dialect.RegisterErrors(func(err error) string {
//		if e, ok := errors.AsType[*otherdriver.Error](err); ok && e.Code == 1062 {
//			return "23505"
//		}
//
//		return ""
//	})
//
// Everything that asks what an error is then knows it: ant.KindOf,
// ant.IsUniqueViolation and the others, the retry of Attempts, and the migrate
// commands. The function registered last is asked first, so an app's answer
// comes before ant's own. It gets every error, the app's own too, and must answer
// "" for those. RegisterViolations does the same for ant.ConstraintName.
//
// This function, RegisterViolations and Violation are part of ant's stable API,
// although the rest of this package is not.
func RegisterErrors(state func(error) string) {
	statesMu.Lock()
	defer statesMu.Unlock()

	states = append(states, state)
}

// StateOf returns the SQLSTATE code of err, or "": the one a function given to
// RegisterErrors finds, the last registered first, or else the one the driver's
// error reports with a method SQLState() string. It is the only place that reads a
// code, so what an app registers holds everywhere.
func StateOf(err error) string {
	if err == nil {
		return ""
	}

	// Registering only appends, so what is here stays as it is without the lock,
	// and a function may call StateOf itself.
	statesMu.RLock()

	registered := states

	statesMu.RUnlock()

	for _, state := range slices.Backward(registered) {
		if code := state(err); code != "" {
			return code
		}
	}

	code := ""

	errs.Find(err, func(e error) bool {
		if s, ok := e.(interface{ SQLState() string }); ok {
			code = s.SQLState()
		}

		return code != ""
	})

	return code
}

// Violation is what a driver's error says about the constraint a statement
// broke, without the values the database may quote in its message: the
// constraint's or unique index's name, and the columns where the database
// lists them instead of a name, or for a NOT NULL failure.
type Violation struct {
	Name    string
	Columns []string
}

var (
	violationsMu sync.RWMutex
	violations   []func(error) (Violation, bool)
)

// RegisterViolations adds a function that reads a driver's error for the
// constraint it broke, which is what ant.ConstraintName and
// ant.ConstraintColumns return. ok is false for an error it doesn't know. A
// dialect calls it when imported, and an app for a driver ant doesn't know, as
// with RegisterErrors.
func RegisterViolations(read func(error) (Violation, bool)) {
	violationsMu.Lock()
	defer violationsMu.Unlock()

	violations = append(violations, read)
}

// ViolationOf returns what a function given to RegisterViolations finds in err
// about the constraint it broke, the last registered first. ok is false if none
// recognizes err.
func ViolationOf(err error) (v Violation, ok bool) {
	if err == nil {
		return Violation{}, false
	}

	violationsMu.RLock()

	registered := violations

	violationsMu.RUnlock()

	for _, read := range slices.Backward(registered) {
		if v, ok := read(err); ok {
			return v, true
		}
	}

	return Violation{}, false
}
