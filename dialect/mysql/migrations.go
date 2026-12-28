package mysql

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/schema"
)

// Migrations returns the migration support of MySQL, or MariaDB, which has
// every part. Each call returns a new one, which the caller may change: see
// schema.Dialect.
//
// MySQL and MariaDB commit each statement that changes a table as they run
// it, so a migration with one runs without a transaction: a file that fails
// partway leaves the statements before the failing one applied, and up stops
// until repair. An enum is the column type ENUM('a', 'b'). There are no
// sequences, and an index has no WHERE; MariaDB's has no expression either.
func (d impl) Migrations() *schema.Dialect {
	p := parts{maria: d.name == "mariadb"}

	return &schema.Dialect{
		Name:      d.name,
		Names:     p,
		Types:     p,
		DDL:       p,
		Inspector: p,
		Runner:    p,
	}
}

// parts is every part of MySQL's or MariaDB's migration support.
type parts struct {
	maria bool
}

// maxIdentifier is the longest name MySQL and MariaDB keep.
const maxIdentifier = 64

func (parts) Quote(name string) string { return dialect.QuoteWith(name, "`", "`") }

func (parts) Placeholder(int) string { return "?" }

func (parts) MaxIdentifier() int { return maxIdentifier }

// ColumnType maps a Go type to a column type. A string with no length is
// varchar(255), which an index or a unique key can hold, unlike text, and a
// Long one longtext. A time
// keeps microseconds, as datetime(6). A UUID is char(36), its text.
func (parts) ColumnType(d *schema.Dialect, t reflect.Type, f schema.Facets) (string, bool) {
	if f.Precision > 0 {
		return fmt.Sprintf("decimal(%d,%d)", f.Precision, f.Scale), true
	}

	switch {
	case t == reflect.TypeFor[time.Time]():
		return "datetime(6)", true
	case t == reflect.TypeFor[time.Duration]():
		return "bigint", true
	case t == reflect.TypeFor[json.RawMessage]():
		return "json", true
	case t == reflect.TypeFor[net.IP]():
		return "varbinary(16)", true // the driver writes its bytes, not its text
	case t == reflect.TypeFor[netip.Addr]():
		return "varchar(45)", true
	case t == reflect.TypeFor[netip.Prefix]():
		return "varchar(49)", true
	case t.Kind() == reflect.Map && t.Key().Kind() == reflect.String:
		return "json", true
	case t.PkgPath() == "github.com/shopspring/decimal" && t.Name() == "Decimal":
		return "decimal(65,30)", true
	case valuer.Bytes16(t):
		return "binary(16)", true // such as oklog/ulid.ULID, which writes its bytes
	case t.Kind() == reflect.Array && t.Len() == 16 && t.Elem().Kind() == reflect.Uint8:
		return "char(36)", true // the shape of github.com/google/uuid.UUID, a Valuer of text
	case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8:
		return "longblob", true
	}

	switch t.Kind() {
	case reflect.Bool:
		return "tinyint(1)", true
	case reflect.String:
		switch {
		case f.Length > 0 && f.Fixed:
			return fmt.Sprintf("char(%d)", f.Length), true
		case f.Length > 0:
			return fmt.Sprintf("varchar(%d)", f.Length), true
		case f.Long:
			return "longtext", true
		}

		return "varchar(255)", true
	case reflect.Int8:
		return "tinyint", true
	case reflect.Int16:
		return "smallint", true
	case reflect.Int32:
		return "int", true
	case reflect.Int, reflect.Int64:
		return "bigint", true
	case reflect.Uint8:
		return "tinyint unsigned", true
	case reflect.Uint16:
		return "smallint unsigned", true
	case reflect.Uint32:
		return "int unsigned", true
	case reflect.Uint, reflect.Uint64:
		return "bigint unsigned", true
	case reflect.Float32:
		return "float", true
	case reflect.Float64:
		return "double", true
	}

	return "", false
}

// Zero returns the value a new NOT NULL column gets in existing rows.
func (parts) Zero(d *schema.Dialect, columnType string) string {
	t := typeName(columnType)
	base, _, _ := strings.Cut(t, "(")
	base, _, _ = strings.Cut(base, " ")

	switch base {
	case "tinyint", "smallint", "mediumint", "int", "bigint", "decimal", "float", "double", "bit",
		"year":
		return "0"
	case "char", "varchar", "tinytext", "text", "mediumtext", "longtext",
		"binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob":
		return "''"
	case "json":
		return "'null'"
	case "datetime", "timestamp":
		return "CURRENT_TIMESTAMP" + strings.TrimPrefix(t, base)
	case "date":
		return "'1970-01-01'"
	case "time":
		return "'00:00:00'"
	case "enum":
		if values := enumValues(t); len(values) > 0 {
			return literal(values[0])
		}
	}

	return ""
}

// enumValues reads the values of an enum('a','b') type.
func enumValues(t string) []string {
	body, ok := strings.CutPrefix(t, "enum(")
	if !ok {
		return nil
	}

	var out []string

	for _, tok := range tokens(strings.TrimSuffix(body, ")"), false) {
		if tok.kind == text {
			out = append(out, tok.value())
		}
	}

	return out
}

// Literal writes a string, bool, integer or nil as MySQL reads it. A string
// with a backslash is written in hexadecimal, as MySQL reads a backslash in
// quotes as an escape unless sql_mode has NO_BACKSLASH_ESCAPES. A bool is 1 or
// 0, which is how a tinyint(1) holds one.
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

func literal(text string) string {
	if strings.Contains(text, `\`) {
		return "_utf8mb4 X'" + hex.EncodeToString([]byte(text)) + "'"
	}

	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}

// Enum holds an enum in the column type ENUM('a','b'), as MySQL writes it.
func (parts) Enum(d *schema.Dialect, column string, e *schema.Enum) schema.EnumColumn {
	values := make([]string, len(e.Values))

	for i, value := range e.Values {
		values[i] = literal(value)
	}

	return schema.EnumColumn{Type: "enum(" + strings.Join(values, ",") + ")"}
}

// NextValue is an error: MySQL has no sequences, and ant does not use
// MariaDB's.
func (p parts) NextValue(d *schema.Dialect, sequence string) (string, error) {
	return "", p.unsupported("sequences, so sequence " + sequence + " cannot fill a column")
}

func (p parts) unsupported(what string) error {
	name := "MySQL"

	if p.maria {
		name = "MariaDB"
	}

	return fmt.Errorf("%w: %s has no %s", schema.ErrUnsupported, name, what)
}

// typeName writes a column type the one way MySQL and MariaDB report it, so
// that the type a model asks for and the one the database holds compare: lower
// case, int for integer, tinyint(1) for a bool, and no display width on an
// integer, which MySQL 8 drops and MariaDB still shows.
func typeName(t string) string {
	t = strings.TrimSpace(t)

	// The values of an enum or a set keep their case and spaces.
	if base, body, ok := strings.Cut(t, "("); ok && strings.Contains(body, "'") {
		return strings.ToLower(strings.TrimSpace(base)) + "(" + body
	}

	t = strings.Join(strings.Fields(strings.ToLower(t)), " ")

	switch t {
	case "bool", "boolean":
		return "tinyint(1)"
	case "integer":
		return "int"
	case "real", "double precision":
		return "double"
	case "numeric", "decimal", "dec":
		return "decimal(10,0)"
	}

	for _, alias := range [][2]string{
		{"integer", "int"},
		{"numeric(", "decimal("},
		{"dec(", "decimal("},
		{"character varying(", "varchar("},
		{"double precision", "double"},
	} {
		if rest, ok := strings.CutPrefix(t, alias[0]); ok {
			t = alias[1] + rest
		}
	}

	base, rest, found := strings.Cut(t, "(")
	if !found || t == "tinyint(1)" || strings.HasPrefix(t, "tinyint(1) ") {
		return strings.ReplaceAll(t, ", ", ",")
	}

	switch base {
	case "tinyint", "smallint", "mediumint", "int", "bigint":
		if _, after, ok := strings.Cut(rest, ")"); ok {
			if _, err := strconv.Atoi(
				strings.TrimSuffix(rest[:len(rest)-len(after)], ")"),
			); err == nil {
				return strings.TrimSpace(base + after)
			}
		}
	}

	return strings.ReplaceAll(t, ", ", ",")
}
