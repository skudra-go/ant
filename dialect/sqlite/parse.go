package sqlite

import (
	"strings"
)

// SQLite keeps each table and index as the CREATE statement that made it, in
// sqlite_master, and its pragmas leave out constraint names, CHECK expressions,
// collations and generated expressions. So the inspector reads those from the
// statement, with the tokenizer and parser below. They understand SQLite's
// syntax for CREATE TABLE and CREATE INDEX, as https://www.sqlite.org/lang_createtable.html
// gives it, well enough to find each part; they do not check it.

type tokenKind int

const (
	word   tokenKind = iota // a keyword or a bare name
	quoted                  // a name in "", `` or []
	text                    // a string in ''
	number                  // a number, or a blob literal
	symbol                  // anything else, one character, or an operator
)

type token struct {
	kind       tokenKind
	raw        string
	start, end int
}

// upper is the token in upper case, for comparing it with a keyword. A quoted
// name is never a keyword.
func (t token) upper() string {
	if t.kind != word {
		return ""
	}

	return strings.ToUpper(t.raw)
}

// name is the name a word or a quoted token stands for.
func (t token) name() string {
	switch t.kind {
	case quoted:
		body := t.raw[1 : len(t.raw)-1]

		switch t.raw[0] {
		case '"':
			return strings.ReplaceAll(body, `""`, `"`)
		case '`':
			return strings.ReplaceAll(body, "``", "`")
		}

		return body
	case text:
		// SQLite takes a string where a name goes as the name.
		return strings.ReplaceAll(t.raw[1:len(t.raw)-1], "''", "'")
	}

	return t.raw
}

// tokens splits SQL into tokens, leaving out comments and white space.
func tokens(sql string) []token {
	var out []token

	for i := 0; i < len(sql); {
		c := sql[i]
		start := i

		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++

			continue
		case strings.HasPrefix(sql[i:], "--"):
			i = skipLine(sql, i)

			continue
		case strings.HasPrefix(sql[i:], "/*"):
			i = skipBlock(sql, i)

			continue
		case c == '\'':
			i = skipQuoted(sql, i, '\'')
			out = append(out, token{text, sql[start:i], start, i})
		case c == '"' || c == '`':
			i = skipQuoted(sql, i, c)
			out = append(out, token{quoted, sql[start:i], start, i})
		case c == '[':
			end := strings.IndexByte(sql[i:], ']')
			if end < 0 {
				i = len(sql)
			} else {
				i += end + 1
			}

			out = append(out, token{quoted, sql[start:i], start, i})
		case (c == 'x' || c == 'X') && i+1 < len(sql) && sql[i+1] == '\'':
			i = skipQuoted(sql, i+1, '\'')
			out = append(out, token{number, sql[start:i], start, i})
		case isDigit(c) || c == '.' && i+1 < len(sql) && isDigit(sql[i+1]):
			for i < len(sql) && (isWord(sql[i]) || sql[i] == '.' ||
				(sql[i] == '+' || sql[i] == '-') && (sql[i-1] == 'e' || sql[i-1] == 'E')) {
				i++
			}

			out = append(out, token{number, sql[start:i], start, i})
		case isWord(c):
			for i < len(sql) && isWord(sql[i]) {
				i++
			}

			out = append(out, token{word, sql[start:i], start, i})
		default:
			i++

			for _, op := range []string{"||", "<=", ">=", "<>", "!=", "==", "<<", ">>", "->>", "->"} {
				if strings.HasPrefix(sql[start:], op) {
					i = start + len(op)

					break
				}
			}

			out = append(out, token{symbol, sql[start:i], start, i})
		}
	}

	return out
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isWord(c byte) bool {
	return c == '_' || c == '$' || isDigit(c) || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
		c >= 0x80
}

// skipQuoted returns the index after the quote that closes the one at i. A
// doubled quote is part of the text.
func skipQuoted(s string, i int, quote byte) int {
	for i++; i < len(s); i++ {
		if s[i] != quote {
			continue
		}

		if i+1 < len(s) && s[i+1] == quote {
			i++

			continue
		}

		return i + 1
	}

	return len(s)
}

func skipLine(s string, i int) int {
	if end := strings.IndexByte(s[i:], '\n'); end >= 0 {
		return i + end + 1
	}

	return len(s)
}

// skipBlock skips a /* */ comment. SQLite's do not nest.
func skipBlock(s string, i int) int {
	if end := strings.Index(s[i+2:], "*/"); end >= 0 {
		return i + 2 + end + 2
	}

	return len(s)
}

// cursor walks the tokens of one statement.
type cursor struct {
	sql    string
	tokens []token
	at     int
}

func (c *cursor) done() bool { return c.at >= len(c.tokens) }

func (c *cursor) peek() token {
	if c.done() {
		return token{kind: symbol}
	}

	return c.tokens[c.at]
}

func (c *cursor) next() token {
	t := c.peek()
	c.at++

	return t
}

// is reports whether the next tokens are the keywords, and takes them if so.
func (c *cursor) is(keywords ...string) bool {
	for n, k := range keywords {
		if c.at+n >= len(c.tokens) || c.tokens[c.at+n].upper() != k {
			return false
		}
	}

	c.at += len(keywords)

	return true
}

// group takes a parenthesized group at the cursor and returns the text inside
// it, trimmed, and its tokens. It takes nothing if the cursor is not at "(".
func (c *cursor) group() (string, []token, bool) {
	if c.peek().raw != "(" {
		return "", nil, false
	}

	open := c.next()
	first := c.at

	for depth := 1; !c.done(); {
		t := c.next()

		switch t.raw {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				return strings.TrimSpace(c.sql[open.end:t.start]), c.tokens[first : c.at-1], true
			}
		}
	}

	return strings.TrimSpace(c.sql[open.end:]), c.tokens[first:], true
}

// split separates tokens at the commas outside parentheses.
func split(list []token) [][]token {
	var (
		out   [][]token
		start int
		depth int
	)

	for i, t := range list {
		switch {
		case t.raw == "(":
			depth++
		case t.raw == ")":
			depth--
		case t.raw == "," && depth == 0:
			out = append(out, list[start:i])
			start = i + 1
		}
	}

	if start < len(list) {
		out = append(out, list[start:])
	}

	return out
}

// names returns the column name each item of a list starts with: a key's
// columns, which may each have COLLATE or ASC after them.
func names(list []token) []string {
	var out []string

	for _, item := range split(list) {
		if len(item) > 0 {
			out = append(out, item[0].name())
		}
	}

	return out
}

// parsedTable is what a CREATE TABLE statement says.
type parsedTable struct {
	columns    []*parsedColumn
	primaryKey *parsedKey
	uniques    []*parsedKey
	checks     []parsedCheck
	keys       []*parsedForeignKey
	strict     bool
}

type parsedColumn struct {
	name      string
	typ       string
	notNull   bool
	def       string
	collation string
	generated string
	identity  bool
}

type parsedKey struct {
	name    string
	columns []string
}

type parsedCheck struct {
	name string
	expr string
}

type parsedForeignKey struct {
	name       string
	columns    []string
	refTable   string
	refColumns []string
	onDelete   string
	onUpdate   string
}

func (p *parsedTable) column(name string) *parsedColumn {
	for _, c := range p.columns {
		if strings.EqualFold(c.name, name) {
			return c
		}
	}

	return nil
}

// starts are the keywords that start a column's constraint, and so end its
// type.
var starts = map[string]bool{
	"CONSTRAINT": true,
	"PRIMARY":    true,
	"NOT":        true,
	"NULL":       true,
	"UNIQUE":     true,
	"CHECK":      true,
	"DEFAULT":    true,
	"COLLATE":    true,
	"REFERENCES": true,
	"GENERATED":  true,
	"AS":         true,
}

// parseTable reads a CREATE TABLE statement.
func parseTable(sql string) *parsedTable {
	c := &cursor{sql: sql, tokens: tokens(sql)}
	out := &parsedTable{}

	// CREATE [TEMP] TABLE [IF NOT EXISTS] name (
	for !c.done() && c.peek().raw != "(" {
		c.next()
	}

	_, body, ok := c.group()
	if !ok {
		return out
	}

	for !c.done() {
		if t := c.next(); t.upper() == "STRICT" {
			out.strict = true
		}
	}

	for _, def := range split(body) {
		if len(def) == 0 {
			continue
		}

		switch def[0].upper() {
		case "CONSTRAINT", "PRIMARY", "UNIQUE", "CHECK", "FOREIGN":
			out.tableConstraint(&cursor{sql: sql, tokens: def})
		default:
			out.columnDef(&cursor{sql: sql, tokens: def})
		}
	}

	return out
}

func (p *parsedTable) columnDef(c *cursor) {
	col := &parsedColumn{name: c.next().name()}
	p.columns = append(p.columns, col)

	first, last := c.at, c.at

	for depth := 0; !c.done(); {
		t := c.peek()
		if depth == 0 && starts[t.upper()] {
			break
		}

		switch t.raw {
		case "(":
			depth++
		case ")":
			depth--
		}

		c.next()
		last = c.at
	}

	if last > first {
		col.typ = c.sql[c.tokens[first].start:c.tokens[last-1].end]
	}

	for !c.done() {
		name := ""

		if c.is("CONSTRAINT") {
			name = c.next().name()
		}

		switch {
		case c.is("PRIMARY", "KEY"):
			c.is("ASC")
			c.is("DESC")
			skipConflict(c)

			col.identity = c.is("AUTOINCREMENT")
			p.primaryKey = &parsedKey{name: name, columns: []string{col.name}}
		case c.is("NOT", "NULL"):
			col.notNull = true

			skipConflict(c)
		case c.is("NULL"):
			skipConflict(c)
		case c.is("UNIQUE"):
			skipConflict(c)

			p.uniques = append(p.uniques, &parsedKey{name: name, columns: []string{col.name}})
		case c.is("CHECK"):
			expr, _, _ := c.group()
			p.checks = append(p.checks, parsedCheck{name: name, expr: expr})
		case c.is("DEFAULT"):
			col.def = defaultValue(c)
		case c.is("COLLATE"):
			col.collation = c.next().name()
		case c.peek().upper() == "REFERENCES":
			key := references(c)
			key.name = name
			key.columns = []string{col.name}
			p.keys = append(p.keys, key)
		case c.is("GENERATED", "ALWAYS", "AS"), c.is("AS"):
			col.generated, _, _ = c.group()
			c.is("STORED")
			c.is("VIRTUAL")
		default:
			c.next()
		}
	}
}

// defaultValue reads what follows DEFAULT: an expression in parentheses, which
// it returns without them, a signed number, or one literal or keyword.
func defaultValue(c *cursor) string {
	if expr, _, ok := c.group(); ok {
		return expr
	}

	t := c.next()

	if (t.raw == "-" || t.raw == "+") && c.peek().kind == number {
		n := c.next()

		return c.sql[t.start:n.end]
	}

	return t.raw
}

// skipConflict skips ON CONFLICT and its resolution.
func skipConflict(c *cursor) {
	if c.is("ON", "CONFLICT") {
		c.next()
	}
}

// references reads a foreign key clause, from REFERENCES on.
func references(c *cursor) *parsedForeignKey {
	c.next() // REFERENCES

	key := &parsedForeignKey{refTable: c.next().name()}

	if _, list, ok := c.group(); ok {
		key.refColumns = names(list)
	}

	for !c.done() {
		switch {
		case c.is("ON", "DELETE"):
			key.onDelete = action(c)
		case c.is("ON", "UPDATE"):
			key.onUpdate = action(c)
		case c.is("MATCH"):
			c.next()
		case c.is("NOT", "DEFERRABLE"), c.is("DEFERRABLE"):
			if c.is("INITIALLY") {
				c.next()
			}
		default:
			return key
		}
	}

	return key
}

func action(c *cursor) string {
	switch {
	case c.is("SET", "NULL"):
		return "SET NULL"
	case c.is("SET", "DEFAULT"):
		return "SET DEFAULT"
	case c.is("NO", "ACTION"):
		return ""
	}

	return c.next().upper() // CASCADE or RESTRICT
}

func (p *parsedTable) tableConstraint(c *cursor) {
	name := ""

	if c.is("CONSTRAINT") {
		name = c.next().name()
	}

	switch {
	case c.is("PRIMARY", "KEY"):
		_, list, _ := c.group()
		p.primaryKey = &parsedKey{name: name, columns: names(list)}
	case c.is("UNIQUE"):
		_, list, _ := c.group()
		p.uniques = append(p.uniques, &parsedKey{name: name, columns: names(list)})
	case c.is("CHECK"):
		expr, _, _ := c.group()
		p.checks = append(p.checks, parsedCheck{name: name, expr: expr})
	case c.is("FOREIGN", "KEY"):
		_, list, _ := c.group()
		columns := names(list)

		if c.peek().upper() == "REFERENCES" {
			key := references(c)
			key.name = name
			key.columns = columns
			p.keys = append(p.keys, key)
		}
	}
}

// parsedIndex is what a CREATE INDEX statement says.
type parsedIndex struct {
	unique bool
	parts  []parsedPart
	where  string
}

type parsedPart struct {
	column string
	expr   string
	desc   bool
}

// parseIndex reads a CREATE INDEX statement.
func parseIndex(sql string) parsedIndex {
	c := &cursor{sql: sql, tokens: tokens(sql)}

	var out parsedIndex

	c.is("CREATE")
	out.unique = c.is("UNIQUE")

	// INDEX [IF NOT EXISTS] name ON table (
	for !c.done() && c.peek().raw != "(" {
		c.next()
	}

	_, list, _ := c.group()

	for _, item := range split(list) {
		if len(item) == 0 {
			continue
		}

		var part parsedPart

		switch item[len(item)-1].upper() {
		case "DESC":
			part.desc = true
			item = item[:len(item)-1]
		case "ASC":
			item = item[:len(item)-1]
		}

		if len(item) == 1 && (item[0].kind == word || item[0].kind == quoted) {
			part.column = item[0].name()
		} else if len(item) > 0 {
			part.expr = unwrap(sql[item[0].start:item[len(item)-1].end])
		}

		out.parts = append(out.parts, part)
	}

	if c.is("WHERE") && !c.done() {
		out.where = strings.TrimSpace(sql[c.peek().start:])
	}

	return out
}

// unwrap removes the parentheses around the whole of an expression, if there
// are some.
func unwrap(expr string) string {
	expr = strings.TrimSpace(expr)

	for len(expr) > 1 && expr[0] == '(' && expr[len(expr)-1] == ')' {
		c := &cursor{sql: expr, tokens: tokens(expr)}

		inside, _, _ := c.group()

		if !c.done() {
			return expr // (a) + (b)
		}

		expr = inside
	}

	return expr
}
