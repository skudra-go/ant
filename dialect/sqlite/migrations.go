package sqlite

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/schema"
)

// Migrations returns SQLite's migration support, which has every part. Each
// call returns a new one, which the caller may change: see schema.Dialect.
//
// SQLite's ALTER TABLE adds, drops and renames columns and renames tables, and
// nothing else. A plan that changes a column or a constraint rebuilds the
// table, as https://www.sqlite.org/lang_altertable.html#otheralter describes:
// a new table is made, the rows are copied into it, the old one is dropped,
// and the new one takes its name. Such a file runs with foreign keys off, and
// checks them before it commits. SQLite has no schemas, sequences, comments or
// enum types: an enum is text with a CHECK, and comments are left out.
func (impl) Migrations() *schema.Dialect {
	p := parts{}

	return &schema.Dialect{
		Name:      "sqlite",
		Names:     p,
		Types:     p,
		DDL:       p,
		Inspector: p,
		Runner:    p,
	}
}

// parts is every part of SQLite's migration support.
type parts struct{}

func (parts) Quote(name string) string { return dialect.QuoteWith(name, `"`, `"`) }

func (parts) Placeholder(int) string { return "?" }

// MaxIdentifier is 0: SQLite keeps names of any length.
func (parts) MaxIdentifier() int { return 0 }

// ColumnType maps a Go type to a column type whose name gives SQLite the
// affinity that keeps its values, and that the driver reads back into it: a
// time is datetime, which the driver parses into a time.Time, and a bool is
// boolean. A string with a length is varchar(n), which SQLite does not enforce
// but documents. A UUID is text, as it writes itself as text.
func (parts) ColumnType(d *schema.Dialect, t reflect.Type, f schema.Facets) (string, bool) {
	if f.Precision > 0 {
		return fmt.Sprintf("numeric(%d,%d)", f.Precision, f.Scale), true
	}

	switch {
	case t == reflect.TypeFor[time.Time]():
		return "datetime", true
	case t == reflect.TypeFor[time.Duration]():
		return "integer", true
	case t == reflect.TypeFor[json.RawMessage]():
		return "text", true
	case t == reflect.TypeFor[net.IP](), t == reflect.TypeFor[netip.Addr](),
		t == reflect.TypeFor[netip.Prefix]():
		return "text", true
	case t.Kind() == reflect.Map && t.Key().Kind() == reflect.String:
		return "text", true // JSON
	case t.PkgPath() == "github.com/shopspring/decimal" && t.Name() == "Decimal":
		return "numeric", true
	case t.Kind() == reflect.Array && t.Len() == 16 && t.Elem().Kind() == reflect.Uint8:
		return "text", true // the shape of github.com/google/uuid.UUID, a Valuer of text
	case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8:
		return "blob", true
	}

	switch t.Kind() {
	case reflect.Bool:
		return "boolean", true
	case reflect.String:
		switch {
		case f.Length > 0 && f.Fixed:
			return fmt.Sprintf("char(%d)", f.Length), true
		case f.Length > 0:
			return fmt.Sprintf("varchar(%d)", f.Length), true
		}

		return "text", true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		// integer, exactly, is what makes a primary key the rowid, and what
		// AUTOINCREMENT accepts.
		return "integer", true
	case reflect.Float32, reflect.Float64:
		return "real", true
	}

	return "", false
}

// Zero returns the value a new NOT NULL column gets in existing rows, by the
// type's affinity, as https://www.sqlite.org/datatype3.html#determination_of_column_affinity
// gives it.
func (parts) Zero(d *schema.Dialect, columnType string) string {
	t := strings.ToUpper(columnType)

	switch {
	case strings.Contains(t, "INT"), t == "BOOLEAN", t == "BOOL":
		return "0"
	case strings.HasPrefix(t, "DATE"), strings.HasPrefix(t, "TIMESTAMP"):
		return "CURRENT_TIMESTAMP"
	case strings.HasPrefix(t, "TIME"):
		return "'00:00:00'"
	case t == "JSON":
		return "'null'"
	case strings.Contains(t, "CHAR"), strings.Contains(t, "CLOB"), strings.Contains(t, "TEXT"):
		return "''"
	case t == "" || strings.Contains(t, "BLOB"):
		return "X''"
	case strings.Contains(t, "REAL"), strings.Contains(t, "FLOA"), strings.Contains(t, "DOUB"),
		strings.HasPrefix(t, "NUMERIC"), strings.HasPrefix(t, "DECIMAL"):
		return "0"
	}

	return ""
}

// Literal writes a string, bool, integer or nil as SQLite reads it. A bool is
// 1 or 0, which is how SQLite stores one.
func (parts) Literal(d *schema.Dialect, value any) string {
	switch v := value.(type) {
	case nil:
		return "NULL"
	case string:
		return literal(v)
	case bool:
		if v {
			return "1"
		}

		return "0"
	}

	return fmt.Sprint(value)
}

func literal(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

// Enum stores an enum as text that a CHECK keeps to its values.
func (parts) Enum(d *schema.Dialect, column string, e *schema.Enum) schema.EnumColumn {
	values := make([]string, len(e.Values))

	for i, value := range e.Values {
		values[i] = literal(value)
	}

	return schema.EnumColumn{
		Type:  "text",
		Check: d.Quote(column) + " IN (" + strings.Join(values, ", ") + ")",
	}
}

// NextValue is an error: SQLite has no sequences.
func (parts) NextValue(d *schema.Dialect, sequence string) (string, error) {
	return "", unsupported("sequences, so sequence " + sequence + " cannot fill a column")
}

// unsupported is the error for what SQLite does not have.
func unsupported(what string) error {
	return fmt.Errorf("%w: SQLite has no %s", schema.ErrUnsupported, what)
}
