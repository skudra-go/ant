// Package sqlite is the SQLite dialect.
package sqlite

import (
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"unicode"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/errs"
	"github.com/skudra-go/ant/qb"
)

// Dialect is the SQLite dialect, for version 3.39 or later. Import a driver
// registered as "sqlite". SQLite locks the whole database for a write, so it has
// no row locks.
var Dialect dialect.Dialect = impl{}

type impl struct{}

var syntax = dialect.Syntax{
	JSON:           dialect.JSONSQLite,
	BacktickNames:  true,
	BracketNames:   true,
	NoDollarQuotes: true,
	Missing: []dialect.Feature{
		dialect.LateralJoin,
		dialect.Merge,
		dialect.RowLocks,
		dialect.DefaultKeyword,
		dialect.DateCast,
		dialect.DatePart,
		dialect.ReadOnlyInTx,
	},
	Unlimited:       "-1",
	Explain:         "EXPLAIN QUERY PLAN",
	Truncate:        "DELETE FROM",
	NoILike:         true,
	NoRowIn:         true,
	BareSets:        true,
	ValuesUnion:     true,
	UntypedValues:   true,
	UpdateFrom:      true,
	SetReadsWritten: true,
	NoEnumTypes:     true,
	UTCTimes:        true,
	// The layout SQLite's date(), julianday() and strftime() read, and the one
	// the driver writes with _time_format=sqlite. Without it the driver wrote
	// Go's time.String, which they read as NULL (#216).
	TimeLayout: timeLayout,
	// A NUMERIC column keeps a decimal as a REAL, which holds 15 significant
	// digits for sure (#460).
	DecimalDigits: 15,
	MaxParameters: 32766,
	// A statement on the connection steps its own cursor, beside the open one.
	RunsWhileStreaming: true,
	NoArrayParams:      true,
	PlainValues:        true,
	CastNumeric:        true,
}

// timeLayout is how ant writes a time on SQLite, in UTC: the layout SQLite's own
// date functions read, the same as the driver's _time_format=sqlite.
const timeLayout = "2006-01-02 15:04:05.999999999-07:00"

func (impl) Name() string       { return "sqlite" }
func (impl) DriverName() string { return "sqlite" }

// CheckDSN refuses a data source name that leaves foreign keys, busy_timeout,
// or the transaction lock mode implicit. Each setting has an explicit opt-out:
// foreign_keys(0), busy_timeout(0), and _txlock=deferred respectively.
func (impl) CheckDSN(dsn string) error {
	_, query, _ := strings.Cut(dsn, "?")

	values, err := url.ParseQuery(query)
	if err != nil {
		return fmt.Errorf("ant: sqlite: %w", err)
	}

	hasPragma := func(want string, withValue bool) bool {
		for _, pragma := range values["_pragma"] {
			name, value, parenthesized := strings.Cut(pragma, "(")
			if !parenthesized {
				name, value, _ = strings.Cut(pragma, "=")
			}

			if !strings.EqualFold(strings.TrimSpace(name), want) {
				continue
			}

			if !withValue || strings.TrimSpace(strings.TrimSuffix(value, ")")) != "" {
				return true
			}
		}

		return false
	}

	if !values.Has("_foreign_keys") && !values.Has("_fk") && !hasPragma("foreign_keys", false) {
		return errors.New(
			"ant: sqlite: the data source name needs _pragma=foreign_keys(1); " +
				"without it SQLite enforces no foreign key, and accepts a row that points at nothing. " +
				"Use _pragma=foreign_keys(0) to keep them off on purpose",
		)
	}

	var missing []string

	busyTimeout := values.Get("_busy_timeout")

	if values.Has("_timeout") {
		// The driver gives the alias precedence, including an empty value that
		// suppresses the primary key.
		busyTimeout = values.Get("_timeout")
	}

	if !hasPragma("busy_timeout", true) && busyTimeout == "" {
		missing = append(missing, "_pragma=busy_timeout(5000)")
	}

	if values.Get("_txlock") == "" {
		missing = append(missing, "_txlock=immediate")
	}

	if len(missing) > 0 {
		return errors.New(
			"ant: sqlite: the data source name needs " + strings.Join(missing, " and ") + "; " +
				"without them concurrent writes can fail with SQLITE_BUSY. " +
				"Use _pragma=busy_timeout(0) or _txlock=deferred to keep a default on purpose",
		)
	}

	return nil
}

// BeginLocks reports whether the DSN begins a writable transaction with BEGIN
// IMMEDIATE or BEGIN EXCLUSIVE, which take the write lock at once. The driver
// begins a read-only one with a plain BEGIN, whatever _txlock says.
func (impl) BeginLocks(dsn string) bool {
	_, query, _ := strings.Cut(dsn, "?")

	values, err := url.ParseQuery(query)
	if err != nil {
		return false
	}

	switch strings.ToLower(values.Get("_txlock")) {
	case "immediate", "exclusive":
		return true
	}

	return false
}

func (impl) Placeholder(n int) string { return "?" }

func (impl) Quote(ident string) string { return dialect.QuoteWith(ident, "\"", "\"") }

// AppendQuote and AppendPlaceholder are Quote and Placeholder written into a
// buffer, which Render uses.
func (impl) AppendQuote(dst []byte, ident string) []byte {
	return dialect.AppendQuoteWith(dst, ident, "\"", "\"")
}

func (impl) AppendPlaceholder(dst []byte, _ int) []byte { return append(dst, '?') }

func (impl) SupportsReturning() bool { return true }

func (impl) Syntax() *dialect.Syntax { return &syntax }

func (d impl) Render(stmt qb.Statement) (string, []any, error) {
	return dialect.Render(d, stmt)
}

func init() {
	dialect.RegisterErrors(state)
	dialect.RegisterViolations(violation)
}

// violation reads the constraint a statement broke from SQLite's message.
// SQLite names no unique or primary key constraint, only its columns, as
// "UNIQUE constraint failed: users.org, users.handle", and says nothing about
// a foreign key. A named CHECK is "CHECK constraint failed: name".
func violation(err error) (v dialect.Violation, ok bool) {
	// The message is the driver's own, without what wraps it: an error with
	// WithDetailedErrors has the SQL after it.
	driverErrors(err, func(code int, e error) bool {
		v, ok = violationOfCode(code, e.Error())

		return ok
	})

	return v, ok
}

func violationOfCode(code int, msg string) (dialect.Violation, bool) {
	switch code {
	case 1555, 2067: // primary key, unique
		const marker = "UNIQUE constraint failed: "

		// A unique index on an expression is reported by its name, as
		// index 'users_lower_email', having no columns to list.
		text := failedText(msg, marker)
		if name, ok := strings.CutPrefix(text, "index '"); ok && strings.HasSuffix(name, "'") {
			return dialect.Violation{Name: strings.TrimSuffix(name, "'")}, true
		}

		return dialect.Violation{Columns: failedColumns(msg, marker)}, true
	case 1299:
		return dialect.Violation{Columns: failedColumns(msg, "NOT NULL constraint failed: ")}, true
	case 275:
		name := failedText(msg, "CHECK constraint failed: ")

		// A CHECK with no name is reported by its expression.
		if !identifier(name) {
			name = ""
		}

		return dialect.Violation{Name: name}, true
	case 787:
		return dialect.Violation{}, true
	}

	return dialect.Violation{}, false
}

// failedText is what follows marker in msg, up to the " (code)" the driver
// appends.
func failedText(msg, marker string) string {
	_, after, ok := strings.Cut(msg, marker)
	if !ok {
		return ""
	}

	if i := strings.LastIndex(after, " ("); i >= 0 && strings.HasSuffix(after, ")") {
		after = after[:i]
	}

	return after
}

// failedColumns reads a list of table.column after marker, without the table.
func failedColumns(msg, marker string) []string {
	text := failedText(msg, marker)
	if text == "" {
		return nil
	}

	var columns []string

	for part := range strings.SplitSeq(text, ", ") {
		_, column, ok := strings.Cut(part, ".")
		if !ok {
			column = part
		}

		columns = append(columns, column)
	}

	return columns
}

// identifier reports whether s is a plain SQL name.
func identifier(s string) bool {
	if s == "" {
		return false
	}

	for _, r := range s {
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}

	return true
}

func state(err error) string {
	code := ""

	driverErrors(err, func(number int, e error) bool {
		code = stateOfCode(number, e)

		return code != ""
	})

	return code
}

// driverErrors calls read with each error in err's chain that comes from a SQLite
// driver, and its extended result code, until read returns true.
//
// Drivers agree on the codes, which are SQLite's own, and on little else:
// modernc.org/sqlite has a method Code() int, mattn/go-sqlite3 a field
// ExtendedCode, ncruces/go-sqlite3 a method ExtendedCode, each of another type. So
// both names are looked for, as a method and as a field, but only on a type whose
// package is named after SQLite: an app's own error may have a Code too, and
// reading its 5 as SQLite's "busy" would run a transaction again.
func driverErrors(err error, read func(code int, e error) bool) {
	errs.Find(err, func(e error) bool {
		v := reflect.ValueOf(e)
		if !fromDriver(v.Type()) || v.Kind() == reflect.Pointer && v.IsNil() {
			return false
		}

		code := resultCode(v)

		return code != 0 && read(code, e)
	})
}

// fromDriver reports whether t, or what it points to, is of a package named after
// SQLite, as sqlite and sqlite3 are. The name counts and not the path, which holds
// that of the repository, and forks change it.
func fromDriver(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	pkg, _, ok := strings.Cut(t.String(), ".")

	return ok && t.PkgPath() != "" && strings.Contains(strings.ToLower(pkg), "sqlite")
}

// resultCode returns the extended code of a driver's error, its plain code if it
// has no extended one, or 0. Some drivers return the code itself as an error.
//
// Each method is looked up by a constant name (decision 283).
func resultCode(v reflect.Value) int {
	for _, code := range []reflect.Value{
		called(v.MethodByName("ExtendedCode")),
		field(v, "ExtendedCode"),
		called(v.MethodByName("Code")),
		field(v, "Code"),
		v,
	} {
		switch {
		case !code.IsValid():
		case code.CanInt() && code.Int() != 0:
			return int(code.Int())
		case code.CanUint() && code.Uint() != 0:
			return int(code.Uint())
		}
	}

	return 0
}

// called returns the one result of a method without parameters, or no value.
func called(method reflect.Value) reflect.Value {
	if !method.IsValid() || method.Type().NumIn() != 0 || method.Type().NumOut() != 1 {
		return reflect.Value{}
	}

	return method.Call(nil)[0]
}

// field returns a field of v, or of the struct it points to, or no value.
func field(v reflect.Value, name string) reflect.Value {
	v = reflect.Indirect(v)
	if v.Kind() != reflect.Struct {
		return reflect.Value{}
	}

	return v.FieldByName(name)
}

func stateOfCode(code int, err error) string {
	switch code {
	case 1555, 2067: // primary key, unique
		return "23505"
	case 787:
		return "23503"
	case 1299:
		return "23502"
	case 275:
		return "23514"
	case 5, 261, 517, 773: // busy
		return "40001"
	case 1: // SQLITE_ERROR, a code for many errors
		// SQLite gives a missing table no code of its own, only this text.
		if strings.Contains(err.Error(), "no such table") {
			return "42P01"
		}
	}

	return ""
}
