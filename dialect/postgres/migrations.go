package postgres

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/schema"
)

// Migrations returns PostgreSQL's migration support, which has every part. Each
// call returns a new one, which the caller may change: see schema.Dialect.
func (impl) Migrations() *schema.Dialect {
	p := parts{}

	return &schema.Dialect{
		Name:      "postgres",
		Names:     p,
		Types:     p,
		DDL:       p,
		Inspector: p,
		Runner:    p,
	}
}

// parts is every part of PostgreSQL's migration support.
type parts struct{}

func (parts) Quote(name string) string { return dialect.QuoteWith(name, `"`, `"`) }

func (parts) Placeholder(n int) string { return dialect.Numbered("$", n) }

// Literal writes a string, bool, integer or nil as PostgreSQL reads it.
func (parts) Literal(d *schema.Dialect, value any) string {
	switch v := value.(type) {
	case nil:
		return "NULL"
	case string:
		return literal(v)
	case bool:
		if v {
			return "true"
		}

		return "false"
	}

	return fmt.Sprint(value)
}

// Enum stores an enum as a type of its own, which CREATE TYPE makes. Its name
// is quoted where a column uses it, as CREATE TYPE quoted it: PostgreSQL folds
// a name without quotes to lower case, so a column of type UserStatus looked for
// userstatus, which did not exist (#100). A lower-case name stays as it is, as
// the database gives it back.
func (parts) Enum(d *schema.Dialect, column string, e *schema.Enum) schema.EnumColumn {
	return schema.EnumColumn{Type: typeName(d, e.Name), Named: true}
}

// NextValue draws from the sequence with nextval.
func (parts) NextValue(d *schema.Dialect, sequence string) (string, error) {
	return "nextval(" + literal(typeName(d, sequence)) + ")", nil
}

// typeName writes the name of an enum or a sequence where a column uses it, as
// CREATE TYPE and CREATE SEQUENCE named it.
func typeName(d *schema.Dialect, name string) string {
	plain := name != ""

	for i, r := range name {
		plain = plain && (r == '_' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9')
	}

	if plain {
		return name
	}

	return d.Quote(name)
}

// Prepare keeps the plan as it is: PostgreSQL makes every change in place.
func (parts) Prepare(d *schema.Dialect, p *schema.Plan) ([]schema.Change, error) {
	return p.Changes, nil
}

// ImplicitCommit is false: PostgreSQL runs DDL in a transaction.
func (parts) ImplicitCommit(d *schema.Dialect, statement string) bool { return false }

// DeferForeignKeys is not supported: ant makes foreign keys that are not
// deferrable, and PostgreSQL turns off only those that are.
func (parts) DeferForeignKeys(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
) (func(context.Context, schema.Querier) error, func(context.Context) error, error) {
	return nil, nil, schema.NoDeferral(d)
}

