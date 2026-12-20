package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	driver "github.com/go-sql-driver/mysql"

	"github.com/skudra-go/ant/schema"
)

const (
	// spellingTable is the temporary table that Canonical reads a model's
	// expressions back from.
	spellingTable = "ant_spelling"
	// spellingCheck begins the names of its checks, which MySQL keeps unique in
	// a whole database, temporary tables or not.
	spellingCheck = "ant_spelling_"
)

// spelled writes the expressions of t as the server does. Both servers rewrite a
// generated column, a check, an expression default and an index's expression:
// MariaDB keeps lower(a) as lcase(a), and MySQL position('a' in a) as
// locate('a',a). No list of those would be complete, so the table is made as a
// temporary one, which only this connection sees, and read back (#464).
//
// information_schema says nothing of temporary tables, so it is read from SHOW
// CREATE TABLE. If the server refuses the table, as it does without the CREATE
// TEMPORARY TABLES privilege, the expressions stay as the model spells them.
func (p parts) spelled(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
	t *schema.Table,
) error {
	if !hasExpressions(t) {
		return nil
	}

	statements, err := spellingStatements(d, t)
	if err != nil || len(statements) == 0 {
		// The DDL refuses the model, which diff says in its own words.
		return nil
	}

	created, err := createSpelling(ctx, d, conn, statements)

	var refused *driver.MySQLError

	switch {
	case errors.As(err, &refused):
		return nil
	case err != nil:
		return fmt.Errorf("%s: inspect model table %s: %w", d.Name, t.Ref(), err)
	}

	p.readSpelling(t, created)

	return nil
}

// hasExpressions reports whether t holds an expression the server may rewrite.
func hasExpressions(t *schema.Table) bool {
	if len(t.Checks) > 0 {
		return true
	}

	for _, c := range t.Columns {
		if c.Generated != "" || c.Default != "" && !constant(c.Default) {
			return true
		}
	}

	for _, i := range t.Indexes {
		for _, part := range i.Parts {
			if part.Expr != "" {
				return true
			}
		}
	}

	return false
}

// spellingStatements returns the statements that make t's expressions again in
// the temporary table, or none if the DDL makes a table in a way of its own.
func spellingStatements(d *schema.Dialect, t *schema.Table) ([]string, error) {
	temp := (&schema.Schema{Tables: []*schema.Table{t}}).Clone().Tables[0]
	temp.Schema, temp.Name, temp.Comment = "", spellingTable, ""
	temp.ForeignKeys, temp.Partition = nil, nil

	for i, c := range temp.Checks {
		c.Name = fmt.Sprintf("%s%d", spellingCheck, i)
	}

	out, err := d.Statements(schema.CreateTable{Table: temp})
	if err != nil {
		return nil, err
	}

	if len(out) == 0 || !strings.HasPrefix(out[0], "CREATE TABLE ") {
		return nil, nil
	}

	out[0] = "CREATE TEMPORARY TABLE " + strings.TrimPrefix(out[0], "CREATE TABLE ")

	for _, i := range t.Indexes {
		made, err := d.Statements(schema.CreateIndex{Table: temp.Ref(), Index: i, New: true})
		if err != nil {
			return nil, err
		}

		out = append(out, made...)
	}

	return out, nil
}

// createSpelling makes the temporary table, and returns what SHOW CREATE TABLE
// says of it.
func createSpelling(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
	statements []string,
) (created string, err error) {
	name := d.Quote(spellingTable)

	defer func() {
		// The connection goes back to a pool, so the table goes whatever happened.
		_, dropped := conn.ExecContext(
			context.WithoutCancel(ctx),
			"DROP TEMPORARY TABLE IF EXISTS "+name,
		)

		if err == nil {
			err = dropped
		}
	}()

	for _, statement := range statements {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			return "", err
		}
	}

	var table string

	err = conn.QueryRowContext(ctx, "SHOW CREATE TABLE "+name).Scan(&table, &created)

	return created, err
}

// readSpelling gives t the expressions of the table that created makes. Each
// column, check and index is on a line of its own, as the server writes a line
// break in a string as \n.
func (p parts) readSpelling(t *schema.Table, created string) {
	for line := range strings.Lines(created) {
		line = strings.TrimSpace(line)
		list := place(line)

		if len(list) < 2 {
			continue
		}

		switch {
		case list[0].kind == quoted:
			if c := t.Column(unquotedName(list[0].raw)); c != nil {
				p.readColumnSpelling(c, line, list)
			}
		case list[0].upper() == "CONSTRAINT":
			for i, c := range t.Checks {
				if unquotedName(list[1].raw) != fmt.Sprintf("%s%d", spellingCheck, i) {
					continue
				}

				if expr, ok := group(line, list); ok {
					c.Expr = expr
				}
			}
		case list[0].upper() == "KEY", list[0].upper() == "UNIQUE":
			readIndexSpelling(t, line, list)
		}
	}
}

func (p parts) readColumnSpelling(c *schema.Column, line string, list []placed) {
	depth := 0

	for i, at := range list {
		switch {
		case at.raw == "(":
			depth++
		case at.raw == ")":
			depth--
		case depth > 0:
		case at.upper() == "AS" && c.Generated != "":
			if expr, ok := group(line, list[i:]); ok {
				c.Generated = expr
			}

			return
		case at.upper() == "DEFAULT" && c.Default != "" && i+1 < len(list):
			switch {
			case p.maria:
				if expr := line[list[i+1].at:defaultEnd(line, list[i+1:])]; expr != "NULL" {
					c.Default = expr
				}
			case list[i+1].raw == "(":
				// MySQL puts an expression in parentheses here. What has none
				// is a value, which information_schema spells another way.
				if expr, ok := group(line, list[i+1:]); ok {
					c.Default = expr
				}
			}

			return
		}
	}
}

// defaultEnd returns where the default that begins list ends: before what can
// come after it on a column, or at the line's end.
func defaultEnd(line string, list []placed) int {
	depth := 0
	end := len(strings.TrimSuffix(line, ","))

	for _, at := range list {
		switch at.raw {
		case "(":
			depth++
		case ")":
			depth--
		}

		if depth > 0 {
			continue
		}

		switch at.upper() {
		case "ON", "COMMENT", "CHECK", "INVISIBLE":
			return len(strings.TrimSpace(line[:at.at]))
		}
	}

	return end
}

func readIndexSpelling(t *schema.Table, line string, list []placed) {
	var index *schema.Index

	for _, at := range list {
		if at.kind != quoted {
			continue
		}

		for _, i := range t.Indexes {
			if i.Name == unquotedName(at.raw) {
				index = i
			}
		}

		break
	}

	if index == nil {
		return
	}

	// The parts are in one pair of parentheses, and an expression in one more.
	depth, part := 0, 0

	for i, at := range list {
		switch at.raw {
		case "(":
			depth++

			if depth == 2 && part < len(index.Parts) && index.Parts[part].Expr != "" &&
				(list[i-1].raw == "(" || list[i-1].raw == ",") {
				if expr, ok := group(line, list[i:]); ok {
					index.Parts[part].Expr = expr
				}
			}
		case ")":
			depth--

			if depth == 0 {
				return
			}
		case ",":
			if depth == 1 {
				part++
			}
		}
	}
}

// placed is a token and where it starts.
type placed struct {
	token
	at int
}

// place returns the tokens of a line with their places in it.
func place(line string) []placed {
	var out []placed

	from := 0

	for _, t := range tokens(line, true) {
		at := from + strings.Index(line[from:], t.raw)
		out = append(out, placed{t, at})
		from = at + len(t.raw)
	}

	return out
}

// group returns what is in the first pair of parentheses of list.
func group(line string, list []placed) (string, bool) {
	depth, start := 0, 0

	for _, t := range list {
		switch t.raw {
		case "(":
			if depth++; depth == 1 {
				start = t.at + 1
			}
		case ")":
			if depth--; depth == 0 {
				return line[start:t.at], true
			}
		}
	}

	return "", false
}

// unquotedName reads a name in backticks.
func unquotedName(name string) string {
	if len(name) < 2 || name[0] != '`' {
		return name
	}

	return strings.ReplaceAll(name[1:len(name)-1], "``", "`")
}
