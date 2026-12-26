package mysql

import (
	"strconv"
	"strings"

	"github.com/skudra-go/ant/schema"
)

type tokenKind int

const (
	word   tokenKind = iota // a keyword or a bare name
	quoted                  // a name in ``
	text                    // a string in '' or ""
	number                  // a number
	symbol                  // anything else
)

type token struct {
	kind tokenKind
	raw  string
}

func (t token) upper() string {
	if t.kind != word {
		return ""
	}

	return strings.ToUpper(t.raw)
}

// value is what a string token holds, without its quotes and escapes.
func (t token) value() string {
	if len(t.raw) < 2 {
		return t.raw
	}

	quote := t.raw[0]
	body := t.raw[1 : len(t.raw)-1]

	var b strings.Builder

	for i := 0; i < len(body); i++ {
		switch {
		case body[i] == '\\' && i+1 < len(body):
			i++

			switch body[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			default:
				b.WriteByte(body[i])
			}
		case body[i] == quote && i+1 < len(body) && body[i+1] == quote:
			b.WriteByte(quote)

			i++
		default:
			b.WriteByte(body[i])
		}
	}

	return b.String()
}

// tokens splits SQL into tokens, without comments and white space. In MySQL a
// backslash escapes the next character in a string, unless sql_mode has
// NO_BACKSLASH_ESCAPES, which escapes says.
func tokens(sql string, escapes bool) []token {
	var out []token

	for i := 0; i < len(sql); {
		c := sql[i]
		start := i

		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++

			continue
		case isComment(sql, i):
			i = skipLine(sql, i)

			continue
		case strings.HasPrefix(sql[i:], "/*"):
			i = skipBlock(sql, i)

			continue
		case c == '\'' || c == '"':
			i = skipQuoted(sql, i, c, escapes)
			out = append(out, token{text, sql[start:i]})
		case c == '`':
			i = skipQuoted(sql, i, c, false)
			out = append(out, token{quoted, sql[start:i]})
		case c >= '0' && c <= '9':
			for i < len(sql) && (isWord(sql[i]) || sql[i] == '.') {
				i++
			}

			out = append(out, token{number, sql[start:i]})
		case isWord(c):
			for i < len(sql) && isWord(sql[i]) {
				i++
			}

			out = append(out, token{word, sql[start:i]})
		default:
			i++
			out = append(out, token{symbol, sql[start:i]})
		}
	}

	return out
}

func isWord(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' ||
		c >= 'A' && c <= 'Z' ||
		c >= 0x80
}

// isComment reports a comment to the end of the line at i: # or --, which in
// MySQL needs a space or control character after it.
func isComment(s string, i int) bool {
	if s[i] == '#' {
		return true
	}

	return strings.HasPrefix(s[i:], "--") && (i+2 == len(s) || s[i+2] <= ' ')
}

func skipQuoted(s string, i int, quote byte, escapes bool) int {
	for i++; i < len(s); i++ {
		switch {
		case escapes && s[i] == '\\':
			i++
		case s[i] == quote && i+1 < len(s) && s[i+1] == quote:
			i++
		case s[i] == quote:
			return i + 1
		}
	}

	return len(s)
}

func skipLine(s string, i int) int {
	if end := strings.IndexByte(s[i:], '\n'); end >= 0 {
		return i + end + 1
	}

	return len(s)
}

func skipBlock(s string, i int) int {
	if end := strings.Index(s[i+2:], "*/"); end >= 0 {
		return i + 2 + end + 2
	}

	return len(s)
}

// Split separates a script into statements at the semicolons outside quotes,
// comments, and the BEGIN ... END body of a stored routine, trigger or event.
// A DELIMITER line, which the mysql client reads, sets the terminator until the
// next one, as a routine's dump uses ";;", and the line itself is not sent. Such a
// terminator ends a statement wherever it stands, as it does for the client: in a
// routine's body, and next to a word, as in END$$.
//
// What is only comments is no statement, as the server answers one with error
// 1065. A version comment such as /*!50001 CREATE VIEW ...*/, which mysqldump
// writes, is one where the server runs it.
func (p parts) Split(d *schema.Dialect, script string) []string {
	var out []string

	start := 0
	delim := ";"
	// depth counts the BEGIN blocks and CASE statements that are open, and
	// the expressions a CASE ... END holds, as each END closes the last.
	routine, depth, words := false, 0, 0
	last := ""
	// dot reports that the last token read was a dot, past white space, so
	// a word after it is a column or table name, as end in NEW.end.
	dot, qualified := false, false

	flush := func(end int) {
		statement := strings.TrimSpace(script[start:end])
		if len(tokens(p.executed(statement), true)) > 0 {
			out = append(out, statement)
		}

		routine, depth, words, last = false, 0, 0, ""
	}

	for i := 0; i < len(script); {
		c := script[i]
		qualified, dot = dot, false

		switch {
		case c == '\'' || c == '"':
			i = skipQuoted(script, i, c, true)
		case c == '`':
			i = skipQuoted(script, i, c, false)
		case isComment(script, i):
			i = skipLine(script, i)
		case strings.HasPrefix(script[i:], "/*"):
			i = skipBlock(script, i)
		case strings.HasPrefix(script[i:], delim) && (depth == 0 || delim != ";"):
			flush(i)
			i += len(delim)
			start = i
		case isWord(c):
			if next, end, ok := delimiterLine(script, i); ok && depth == 0 &&
				len(tokens(p.executed(strings.TrimSpace(script[start:i])), true)) == 0 {
				delim, i, start = next, end, end

				continue
			}

			end := i + 1
			for end < len(script) && isWord(script[end]) &&
				!strings.HasPrefix(script[end:], delim) {
				end++
			}

			word := strings.ToUpper(script[i:end])
			words++

			switch {
			case qualified:
				// A column or table named as in NEW.end is no keyword.
			case words <= 6 && (word == "PROCEDURE" || word == "FUNCTION" || word == "TRIGGER" ||
				word == "EVENT"):
				routine = true
			case routine && word == "BEGIN":
				depth++
			case depth > 0 && word == "CASE" && last != "END":
				depth++
			case depth > 0 && last == "END":
				// The word after END is what the END closes, as the CASE
				// in END CASE: it is not a new CASE.
			case depth > 0 && word == "END":
				// Each END closes the last BEGIN or CASE opened. END IF,
				// END LOOP, END WHILE and END REPEAT close constructs that
				// are not counted.
				switch nextWord(script, end) {
				case "IF", "LOOP", "WHILE", "REPEAT":
				default:
					depth--
				}
			}

			last = word
			i = end
		default:
			switch {
			case c == '.' || (qualified && (c == ' ' || c == '\t' || c == '\n' || c == '\r')):
				dot = true
			case c == ';':
				last = ""
			}

			i++
		}
	}

	flush(len(script))

	return out
}

// executed returns a statement as the server reads it: with the text of each
// version comment it runs in place, and the others gone.
func (p parts) executed(statement string) string {
	if !strings.Contains(statement, "/*") {
		return statement
	}

	var b strings.Builder

	for i := 0; i < len(statement); {
		start := i

		switch c := statement[i]; {
		case c == '\'' || c == '"':
			i = skipQuoted(statement, i, c, true)
		case c == '`':
			i = skipQuoted(statement, i, c, false)
		case isComment(statement, i):
			i = skipLine(statement, i)
		case strings.HasPrefix(statement[i:], "/*"):
			i = skipBlock(statement, i)

			b.WriteString(" " + p.version(statement[start:i]) + " ")

			continue
		default:
			i++
		}

		b.WriteString(statement[start:i])
	}

	return b.String()
}

// version returns the SQL in a version comment that the server runs, and "" for
// any other comment. The number is the oldest version that runs it. MariaDB's
// start at 100000, and it skips 50700 to 99999, which are MySQL's alone, and
// runs /*M! ones, which MySQL does not. 999999 is the one mariadb-dump starts
// with, for the client to read and no server to run.
func (p parts) version(comment string) string {
	inside := strings.TrimSuffix(strings.TrimPrefix(comment, "/*"), "*/")

	inside, only := strings.CutPrefix(inside, "M!")
	if !only {
		var runs bool
		if inside, runs = strings.CutPrefix(inside, "!"); !runs {
			return ""
		}
	}

	digits := 0
	for digits < len(inside) && digits < 6 && inside[digits] >= '0' && inside[digits] <= '9' {
		digits++
	}

	number, _ := strconv.Atoi(inside[:digits])

	switch {
	case number == 999999, only && !p.maria:
		return ""
	case !p.maria && number >= 99999:
		return ""
	case p.maria && !only && number >= 50700 && number <= 99999:
		return ""
	}

	return inside[digits:]
}

// delimiterLine reads a DELIMITER line at i, a word the mysql client reads: the
// terminator it sets, and where the line ends, past its newline.
func delimiterLine(s string, i int) (string, int, bool) {
	const keyword = "DELIMITER"

	if len(s)-i < len(keyword) || !strings.EqualFold(s[i:i+len(keyword)], keyword) {
		return "", 0, false
	}

	j := i + len(keyword)
	if j < len(s) && isWord(s[j]) {
		return "", 0, false
	}

	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}

	k := j
	for k < len(s) && !strings.ContainsRune(" \t\r\n", rune(s[k])) {
		k++
	}

	if k == j {
		return "", 0, false
	}

	delim := s[j:k]

	for k < len(s) && (s[k] == ' ' || s[k] == '\t' || s[k] == '\r') {
		k++
	}

	if k < len(s) && s[k] != '\n' {
		return "", 0, false
	}

	if k < len(s) {
		k++
	}

	return delim, k, true
}

// nextWord returns the word after i, in upper case, past white space.
func nextWord(s string, i int) string {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}

	end := i
	for end < len(s) && isWord(s[end]) {
		end++
	}

	return strings.ToUpper(s[i:end])
}

// implicit are the statements MySQL commits the transaction before and after,
// by their first word: https://dev.mysql.com/doc/refman/8.4/en/implicit-commit.html
var implicit = map[string]bool{
	"CREATE":   true,
	"ALTER":    true,
	"DROP":     true,
	"RENAME":   true,
	"TRUNCATE": true,
	"GRANT":    true,
	"REVOKE":   true,
	"LOCK":     true,
	"UNLOCK":   true,
	"ANALYZE":  true,
	"OPTIMIZE": true,
	"REPAIR":   true,
	"INSTALL":  true,
}

// ImplicitCommit reports a statement that commits the transaction it runs in:
// one that changes a table, a routine or a user. CREATE TEMPORARY TABLE and
// DROP TEMPORARY TABLE do not.
func (p parts) ImplicitCommit(d *schema.Dialect, statement string) bool {
	list := tokens(p.executed(statement), true)
	if len(list) == 0 || !implicit[list[0].upper()] {
		return false
	}

	return len(list) < 2 || list[1].upper() != "TEMPORARY"
}
