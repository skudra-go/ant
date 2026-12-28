package sqlserver

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/schema"
)

// Migrations returns SQL Server's migration support, which has every part.
// Each call returns a new one, which the caller may change: see
// schema.Dialect.
//
// SQL Server runs DDL in a transaction, as PostgreSQL does. It cannot change a
// column that an index, a key, a check or a default uses, so a migration drops
// those around the change and makes them again. A default is a constraint SQL
// Server names, which a migration finds by its column. An enum is nvarchar
// with a CHECK; a column cannot gain or lose IDENTITY, and an index is on
// columns, not expressions.
func (impl) Migrations() *schema.Dialect {
	p := parts{}

	return &schema.Dialect{
		Name:      "sqlserver",
		Names:     p,
		Types:     p,
		DDL:       p,
		Inspector: p,
		Runner:    p,
	}
}

// parts is every part of SQL Server's migration support.
type parts struct{}

func (parts) Quote(name string) string { return dialect.QuoteWith(name, "[", "]") }

func (parts) Placeholder(n int) string { return dialect.Numbered("@p", n) }

// MaxIdentifier is the longest name SQL Server keeps, in characters.
func (parts) MaxIdentifier() int { return 128 }

// ColumnType maps a Go type to a column type. A string is nvarchar, which holds
// any text: nvarchar(255) with no length, which an index can hold, and
// nvarchar(max) for a Long one. A time is datetime2, a bool bit, and a UUID
// char(36), its text, as the driver writes a [16]byte in an order of its own
// to uniqueidentifier.
func (parts) ColumnType(d *schema.Dialect, t reflect.Type, f schema.Facets) (string, bool) {
	if f.Precision > 0 {
		return fmt.Sprintf("decimal(%d,%d)", f.Precision, f.Scale), true
	}

	switch {
	case t == reflect.TypeFor[time.Time]():
		return "datetime2", true
	case t == reflect.TypeFor[time.Duration]():
		return "bigint", true
	case t == reflect.TypeFor[json.RawMessage]():
		return "nvarchar(max)", true
	case t == reflect.TypeFor[net.IP]():
		return "varbinary(16)", true // the driver writes its bytes, not its text
	case t == reflect.TypeFor[netip.Addr]():
		return "nvarchar(45)", true
	case t == reflect.TypeFor[netip.Prefix]():
		return "nvarchar(49)", true
	case t.Kind() == reflect.Map && t.Key().Kind() == reflect.String:
		return "nvarchar(max)", true // JSON
	case t.PkgPath() == "github.com/shopspring/decimal" && t.Name() == "Decimal":
		return "decimal(38,18)", true
	case valuer.Bytes16(t):
		return "binary(16)", true // such as oklog/ulid.ULID, which writes its bytes
	case t.Kind() == reflect.Array && t.Len() == 16 && t.Elem().Kind() == reflect.Uint8:
		return "char(36)", true // the shape of github.com/google/uuid.UUID, a Valuer of text
	case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8:
		return "varbinary(max)", true
	}

	switch t.Kind() {
	case reflect.Bool:
		return "bit", true
	case reflect.String:
		switch {
		case f.Length > 0 && f.Fixed:
			return fmt.Sprintf("nchar(%d)", f.Length), true
		case f.Length > 0:
			return fmt.Sprintf("nvarchar(%d)", f.Length), true
		case f.Long:
			return "nvarchar(max)", true
		}

		return "nvarchar(255)", true
	case reflect.Int8, reflect.Int16:
		return "smallint", true // tinyint holds 0 to 255
	case reflect.Int32:
		return "int", true
	case reflect.Int, reflect.Int64:
		return "bigint", true
	case reflect.Uint8:
		return "tinyint", true
	case reflect.Uint16:
		return "int", true
	case reflect.Uint32:
		return "bigint", true
	case reflect.Uint, reflect.Uint64:
		return "decimal(20,0)", true
	case reflect.Float32:
		return "real", true
	case reflect.Float64:
		return "float", true
	}

	return "", false
}

// Zero returns the value a new NOT NULL column gets in existing rows.
func (parts) Zero(d *schema.Dialect, columnType string) string {
	base, _, _ := strings.Cut(typeName(columnType), "(")

	switch base {
	case "tinyint", "smallint", "int", "bigint", "decimal", "numeric", "float", "real", "money",
		"smallmoney", "bit":
		return "0"
	case "char", "varchar", "nchar", "nvarchar", "text", "ntext":
		return "N''"
	case "binary", "varbinary":
		return "0x"
	case "datetime2", "datetime", "smalldatetime", "datetimeoffset", "date":
		return "SYSUTCDATETIME()"
	case "time":
		return "'00:00:00'"
	case "uniqueidentifier":
		return "'00000000-0000-0000-0000-000000000000'"
	}

	return ""
}

// Literal writes a string, bool, integer or nil as SQL Server reads it: a
// string as N'...', which holds any text, and a bool as 1 or 0, which is how a
// bit holds one.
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

func literal(text string) string { return "N'" + strings.ReplaceAll(text, "'", "''") + "'" }

// Enum holds an enum as nvarchar(255) that a CHECK keeps to its values.
func (parts) Enum(d *schema.Dialect, column string, e *schema.Enum) schema.EnumColumn {
	values := make([]string, len(e.Values))

	for i, value := range e.Values {
		values[i] = literal(value)
	}

	return schema.EnumColumn{
		Type:  "nvarchar(255)",
		Check: d.Quote(column) + " IN (" + strings.Join(values, ", ") + ")",
	}
}

// NextValue draws from a sequence, which a default may.
func (parts) NextValue(d *schema.Dialect, sequence string) (string, error) {
	return "NEXT VALUE FOR " + d.Quote(sequence), nil
}

func unsupported(what string) error {
	return fmt.Errorf("%w: SQL Server has no %s", schema.ErrUnsupported, what)
}

// typeName writes a column type the one way SQL Server reports it, so that the
// type a model asks for and the one the database holds compare: lower case,
// int for integer, no precision where it is the default, and a length of 1
// where none is given.
func typeName(t string) string {
	t = strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(t))), " ")
	t = strings.ReplaceAll(strings.ReplaceAll(t, " (", "("), ", ", ",")

	switch t {
	case "integer":
		return "int"
	case "double precision", "float(53)":
		return "float"
	case "float(24)":
		return "real"
	case "decimal", "dec":
		return "decimal(18,0)"
	case "numeric":
		return "numeric(18,0)"
	case "char", "varchar", "nchar", "nvarchar", "binary", "varbinary":
		return t + "(1)"
	case "datetime2(7)", "time(7)", "datetimeoffset(7)":
		return strings.TrimSuffix(t, "(7)")
	case "rowversion":
		return "timestamp"
	}

	for _, alias := range [][2]string{
		{"character varying(", "varchar("},
		{"national character varying(", "nvarchar("},
		{"dec(", "decimal("},
	} {
		if rest, ok := strings.CutPrefix(t, alias[0]); ok {
			t = alias[1] + rest
		}
	}

	return t
}
