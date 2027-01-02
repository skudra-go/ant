// Package mysql holds the MySQL and MariaDB dialects. It imports the driver,
// which has no other way to expose its error numbers, so importing this package
// also registers it.
package mysql

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/errs"
	"github.com/skudra-go/ant/qb"
)

var (
	// Dialect is the MySQL dialect, for version 8.0 or later. Keys come from
	// LastInsertId, as MySQL has no RETURNING.
	Dialect dialect.Dialect = impl{name: "mysql", syntax: &mysqlSyntax}
	// MariaDB is the MariaDB dialect, for version 10.5 or later, which adds
	// INSERT and DELETE ... RETURNING.
	MariaDB dialect.Dialect = impl{name: "mariadb", returning: true, syntax: &mariaSyntax}
)

var (
	mysqlSyntax = selfReads(shared(dialect.ReturningInsert, dialect.ReturningDelete))
	mariaSyntax = noLockOf(shared(dialect.LateralJoin))
)

// noLockOf marks MariaDB, which has no FOR UPDATE OF. MySQL has. Its plan reads
// as JSON: MariaDB has no FORMAT=TREE, and its plain EXPLAIN is a table. It has
// no FOR SHARE either, only the older words for it.
func noLockOf(s dialect.Syntax) dialect.Syntax {
	s.NoLockOf = true
	s.LockInShareMode = true
	s.Explain = "EXPLAIN FORMAT=JSON"
	s.JSON = dialect.JSONMariaDB
	// MySQL takes the text of a decimal beside one as a decimal, and MariaDB doesn't.
	s.FloatText = true
	// RETURNING reports a failed insert while its rows are read.
	s.LateErrors = true

	return s
}

// selfReads marks MySQL, which refuses a write whose subquery reads the table
// being written (error 1093). MariaDB allows it. Its plan reads as a tree of
// text, as PostgreSQL's does, from MySQL 8.0.16. It takes a bare ? beside a
// DECIMAL as DECIMAL(65,30), where MariaDB takes the value's own type. Its
// default sql_mode refuses the 0000-00-00 the driver writes for a zero time,
// which MariaDB stores (decision 260). It loses rows of an EXCEPT (decision 370).
func selfReads(s dialect.Syntax) dialect.Syntax {
	s.WrapSelfReads = true
	s.CopyExcept = true
	s.Explain = "EXPLAIN FORMAT=TREE"
	s.CastIntegers = true
	s.ZeroTime = "0001-01-01 00:00:00"
	s.JSON = dialect.JSONMySQL
	s.KeyStep = keyStep

	return s
}

// keyStep reads the step between the keys of one INSERT. InnoDB reserves them all
// at once when the statement says how many rows it has, in every
// innodb_autoinc_lock_mode, so they are consecutive steps apart whatever other
// connections insert (decision 306). A BEFORE INSERT trigger can set the key
// itself, and another engine, or a view or a temporary table, which
// information_schema does not list as one of InnoDB's, promises less.
const keyStep = `SELECT @@auto_increment_increment FROM information_schema.TABLES t
WHERE t.TABLE_SCHEMA = COALESCE(NULLIF(?, ''), DATABASE()) AND t.TABLE_NAME = ? AND t.ENGINE = 'InnoDB'
AND NOT EXISTS (SELECT 1 FROM information_schema.TRIGGERS g
WHERE g.EVENT_OBJECT_SCHEMA = t.TABLE_SCHEMA AND g.EVENT_OBJECT_TABLE = t.TABLE_NAME
AND g.ACTION_TIMING = 'BEFORE' AND g.EVENT_MANIPULATION = 'INSERT')`

func shared(missing ...dialect.Feature) dialect.Syntax {
	return dialect.Syntax{
		Missing: append(
			missing,
			dialect.FullJoin,
			dialect.Merge,
			dialect.ConflictWhere,
			dialect.ReturningUpdate,
			dialect.DatePart,
			dialect.ReadOnlyInTx,
		),
		Unlimited:           "18446744073709551615",
		RetryEndsTx:         true,
		DuplicateHoldsShare: true,
		DuplicateKey:        true,
		EmptyValues:         true,
		NoILike:             true,
		NoFilter:            true,
		NoNullsOrder:        true,
		ValuesUnion:         true,
		UntypedValues:       true,
		NoEnumTypes:         true,
		GroupsBySelected:    true,
		IntegerDiv:          "DIV",
		WrapLimitedIn:       true,
		SetReadsWritten:     true,
		SetInOrder:          true,
		HintInSelect:        true,
		CharLength:          "CHAR_LENGTH(?)",
		FinishesCanceled:    true,
		Functions:           map[string]string{"RANDOM": "RAND"},
		NoArrayParams:       true,
		PlainValues:         true,
		BackslashEscapes:    true,
		BacktickNames:       true,
		HashComments:        true,
		NoDollarQuotes:      true,
		UTCTimes:            true,
		Now:                 "UTC_TIMESTAMP(6)",
		CurrentDate:         "UTC_DATE()",
	}
}

type impl struct {
	name      string
	returning bool
	syntax    *dialect.Syntax
}

func (d impl) Name() string     { return d.name }
func (impl) DriverName() string { return "mysql" }

// CheckDSN requires parseTime for scanning time columns and a fixed UTC
// location for binding them.
func (impl) CheckDSN(dsn string) error {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return fmt.Errorf("ant: mysql: %w", err)
	}

	if !cfg.ParseTime {
		return errors.New(
			"ant: mysql: the data source name needs parseTime=true; " +
				"without it the driver returns time columns as []byte, " +
				"and every read of one fails to scan",
		)
	}

	if cfg.Loc != time.UTC {
		at := time.Unix(0, 0).In(cfg.Loc)
		_, offset := at.Zone()
		start, end := at.ZoneBounds()

		if cfg.Loc == time.Local || offset != 0 || !start.IsZero() || !end.IsZero() {
			return errors.New(
				"ant: mysql: omit loc or set loc=UTC in the data source name; " +
					"the driver uses this location to write and read time columns",
			)
		}
	}

	return nil
}

// CountsChangedRows reports that the driver counts the rows an UPDATE altered,
// not the rows it matched, which is what ant reads to tell a row left as it was
// from a row that is gone. A data source name that sets clientFoundRows changes
// that, and then the check never fires: the count is already nonzero. That is
// harmless here, but ant does not set the option and cannot see one an
// application set, since the dialect is given no data source name here.
func (impl) CountsChangedRows() bool { return true }

func (impl) Placeholder(n int) string { return "?" }

func (impl) Quote(ident string) string { return dialect.QuoteWith(ident, "`", "`") }

// AppendQuote and AppendPlaceholder are Quote and Placeholder written into a
// buffer, which Render uses.
func (impl) AppendQuote(dst []byte, ident string) []byte {
	return dialect.AppendQuoteWith(dst, ident, "`", "`")
}

func (impl) AppendPlaceholder(dst []byte, _ int) []byte { return append(dst, '?') }

func (d impl) SupportsReturning() bool { return d.returning }

func (d impl) Syntax() *dialect.Syntax { return d.syntax }

func (d impl) Render(stmt qb.Statement) (string, []any, error) {
	return dialect.Render(d, stmt)
}

func init() {
	dialect.RegisterErrors(state)
	dialect.RegisterViolations(violation)
}

// violation reads the constraint a statement broke from the driver's message,
// which is the only place MySQL and MariaDB give it. Each number has a fixed
// phrase before the name. The value a duplicate quotes comes before "for key",
// so the name is read after the last one.
func violation(err error) (dialect.Violation, bool) {
	var e *mysql.MySQLError
	if !errors.As(err, &e) {
		return dialect.Violation{}, false
	}

	msg := e.Message

	switch e.Number {
	case 1062:
		const marker = " for key '"

		i := strings.LastIndex(msg, marker)
		if i < 0 {
			return dialect.Violation{}, true
		}

		name := strings.TrimSuffix(msg[i+len(marker):], "'")

		// MySQL 8.0.19 and later write table.key; MariaDB writes key.
		if _, key, ok := strings.Cut(name, "."); ok {
			name = key
		}

		return dialect.Violation{Name: name}, true
	case 1216, 1217, 1451, 1452, 4025:
		return dialect.Violation{Name: errs.Quoted(msg, "CONSTRAINT `", "`")}, true
	case 3819:
		return dialect.Violation{Name: errs.Quoted(msg, "constraint '", "'")}, true
	case 1048:
		if column := errs.Quoted(msg, "Column '", "'"); column != "" {
			return dialect.Violation{Columns: []string{column}}, true
		}

		return dialect.Violation{}, true
	}

	return dialect.Violation{}, false
}

// state translates the driver's error numbers. Its SQLSTATE is too coarse: 23000
// covers every constraint.
func state(err error) string {
	// The connection went away while a statement ran on it. The statement may have
	// run, so this is no reason to run it again, which 08006 doesn't say.
	if errors.Is(err, mysql.ErrInvalidConn) {
		return "08006"
	}

	var e *mysql.MySQLError
	if !errors.As(err, &e) {
		return ""
	}

	switch e.Number {
	case 1062:
		return "23505"
	case 1216, 1217, 1451, 1452:
		return "23503"
	case 1048:
		return "23502"
	case 3819, 4025: // MySQL, MariaDB
		return "23514"
	case 1265, 1406: // data truncated or too long for column
		return "22001"
	case 1264: // out of range value
		return "22003"
	case 1292: // incorrect date/time value
		return "22007"
	case 1366, 1367: // incorrect value for column or type
		return "22P02"
	case 1205, 3572: // lock wait timeout; MySQL's NOWAIT on a locked row (#437)
		return "55P03"
	case 1213:
		return "40P01"
	case 1792: // a write in a read-only transaction
		return "25006"
	case 1146:
		return "42P01"
	case 1020:
		// MariaDB, from 11.6 with innodb_snapshot_isolation on by default: a
		// row changed since the transaction's snapshot. The transaction is
		// rolled back, as on a serialization failure.
		return "40001"
	}

	return ""
}
