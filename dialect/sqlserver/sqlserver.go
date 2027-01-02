// Package sqlserver is the SQL Server dialect.
package sqlserver

import (
	"errors"
	"strings"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/errs"
	"github.com/skudra-go/ant/qb"
)

// Dialect is the SQL Server dialect, for version 2019 or later. Import a driver
// registered as "sqlserver". Rows return through OUTPUT, which SQL Server refuses
// on a table with triggers.
var Dialect dialect.Dialect = impl{}

type impl struct{}

var syntax = dialect.Syntax{
	JSON:           dialect.JSONSQLServer,
	BracketNames:   true,
	NestedComments: true,
	NoDollarQuotes: true,
	Missing: []dialect.Feature{
		dialect.LateralJoin,
		dialect.RowLocks,
		dialect.OnConflict,
		dialect.DateCast,
		dialect.DatePart,
		dialect.SubqueryWith,
		dialect.ReadOnlyInTx,
		dialect.ExplainPlan,
		dialect.DistinctNullsOrder,
	},
	OffsetFetch:        true,
	NoNestedOrder:      true,
	Output:             true,
	NoILike:            true,
	NoFilter:           true,
	FloatAvg:           true,
	NoNullsOrder:       true,
	NoBooleans:         true,
	NoRowIn:            true,
	MergeSemicolon:     true,
	MergeHoldLock:      true,
	MergeOnce:          true,
	TransactSavepoints: true,
	RetryEndsTx:        true,
	RecursiveUnionAll:  true,
	UTCTimes:           true,
	DateTimeSteps:      true,
	Now:                "SYSUTCDATETIME()",
	// A VALUES list takes 1000 rows at most (error 10738).
	MaxRows: 1000,
	// COLLATE takes a bare name: [Latin1_General_BIN] is a syntax error.
	BareCollation:   true,
	LateErrors:      true,
	SwapsGUIDs:      true,
	CharLength:      "LEN(REPLACE(?, ' ', '.'))",
	FixedCharLength: "LEN(?)",
	Functions:       map[string]string{"LENGTH": "LEN", "RANDOM": "NEWID"},
	MaxParameters:   2000, // 2100, less what the driver's sp_executesql call uses
	NoArrayParams:   true,
	PlainValues:     true,
	UntypedValues:   true,
	NoEnumTypes:     true,
	BindInt8AsInt64: true,
	TypedBytes:      true,
}

func (impl) Name() string       { return "sqlserver" }
func (impl) DriverName() string { return "sqlserver" }

func (impl) Placeholder(n int) string { return dialect.Numbered("@p", n) }

func (impl) Quote(ident string) string { return dialect.QuoteWith(ident, "[", "]") }

// AppendQuote and AppendPlaceholder are Quote and Placeholder written into a
// buffer, which Render uses.
func (impl) AppendQuote(dst []byte, ident string) []byte {
	return dialect.AppendQuoteWith(dst, ident, "[", "]")
}

func (impl) AppendPlaceholder(dst []byte, n int) []byte {
	return dialect.AppendNumbered(dst, "@p", n)
}

// SupportsReturning is true because OUTPUT does the same job.
func (impl) SupportsReturning() bool { return true }

func (impl) Syntax() *dialect.Syntax { return &syntax }

func (d impl) Render(stmt qb.Statement) (string, []any, error) {
	return dialect.Render(d, stmt)
}

func init() {
	dialect.RegisterErrors(state)
	dialect.RegisterViolations(violation)
}

// violation reads the constraint a statement broke from SQL Server's message,
// which is the only place it gives it. Each number has a fixed phrase before
// the name, and the duplicate value a unique failure quotes comes after it.
func violation(err error) (dialect.Violation, bool) {
	var e interface {
		SQLErrorNumber() int32
		SQLErrorMessage() string
	}

	if !errors.As(err, &e) {
		return dialect.Violation{}, false
	}

	msg := e.SQLErrorMessage()

	switch e.SQLErrorNumber() {
	case 2627:
		return dialect.Violation{Name: errs.Quoted(msg, "constraint '", "'")}, true
	case 2601:
		return dialect.Violation{Name: errs.Quoted(msg, "unique index '", "'")}, true
	case 547:
		return dialect.Violation{Name: errs.Quoted(msg, "constraint \"", "\"")}, true
	case 515:
		if column := errs.Quoted(msg, "into column '", "'"); column != "" {
			return dialect.Violation{Columns: []string{column}}, true
		}

		return dialect.Violation{}, true
	}

	return dialect.Violation{}, false
}

// state translates SQL Server's error numbers, read through an interface so that
// ant does not import the driver. Number 547 covers two kinds of constraint.
func state(err error) string {
	var e interface {
		SQLErrorNumber() int32
		SQLErrorMessage() string
	}

	if !errors.As(err, &e) {
		return ""
	}

	switch e.SQLErrorNumber() {
	case 2601, 2627:
		return "23505"
	case 547:
		if strings.Contains(e.SQLErrorMessage(), "CHECK") {
			return "23514"
		}

		return "23503"
	case 515:
		return "23502"
	case 1205:
		return "40P01"
	case 1222: // lock request timeout
		return "55P03"
	case 2628, 8152: // string or binary data would be truncated
		return "22001"
	case 220, 232, 8115: // arithmetic overflow
		return "22003"
	case 241: // conversion failed for a date or time string
		return "22007"
	case 8134: // divide by zero
		return "22012"
	case 245, 8114, 8169: // a value that will not convert to the column's type
		return "22018"
	case 242, 517: // a date or time value out of range
		return "22008"
	case 208: // invalid object name
		return "42P01"
	}

	return ""
}
