package sqlserver

import (
	"slices"
	"strconv"
	"strings"

	"github.com/skudra-go/ant/schema"
)

type tokenKind int

const (
	word   tokenKind = iota // a keyword, a bare name or a @variable
	quoted                  // a name in [] or ""
	text                    // a string in '' or N''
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

// value is what a string holds, without its N, its quotes and their doubling.
func (t token) value() string {
	body := strings.TrimLeft(t.raw, "Nn")
	if len(body) < 2 {
		return body
	}

	return strings.ReplaceAll(body[1:len(body)-1], "''", "'")
}

// name is what a quoted name holds.
func (t token) name() string {
	if len(t.raw) < 2 {
		return t.raw
	}

	if t.raw[0] == '[' {
		return strings.ReplaceAll(t.raw[1:len(t.raw)-1], "]]", "]")
	}

	return strings.ReplaceAll(t.raw[1:len(t.raw)-1], `""`, `"`)
}

// tokens splits T-SQL into tokens, without comments and white space.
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
		case (c == 'N' || c == 'n') && i+1 < len(sql) && sql[i+1] == '\'':
			i = skipQuoted(sql, i+1, '\'')
			out = append(out, token{text, sql[start:i]})
		case c == '\'':
			i = skipQuoted(sql, i, '\'')
			out = append(out, token{text, sql[start:i]})
		case c == '[':
			i = skipQuoted(sql, i, ']')
			out = append(out, token{quoted, sql[start:i]})
		case c == '"':
			i = skipQuoted(sql, i, '"')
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
	return c == '_' || c == '@' || c == '#' || c == '$' || c >= 'a' && c <= 'z' ||
		c >= 'A' && c <= 'Z' ||
		c >= '0' && c <= '9' ||
		c >= 0x80
}

// skipQuoted returns the index after the quoted text that starts at i, where a
// closing quote written twice is one inside it.
func skipQuoted(s string, i int, end byte) int {
	for j := i + 1; j < len(s); j++ {
		if s[j] != end {
			continue
		}

		if j+1 < len(s) && s[j+1] == end {
			j++

			continue
		}

		return j + 1
	}

	return len(s)
}

func skipLine(s string, i int) int {
	if end := strings.IndexByte(s[i:], '\n'); end >= 0 {
		return i + end + 1
	}

	return len(s)
}

// skipBlock returns the index after a block comment, which in T-SQL nests.
func skipBlock(s string, i int) int {
	depth := 0

	for j := i; j < len(s)-1; j++ {
		switch {
		case s[j] == '/' && s[j+1] == '*':
			depth++
			j++
		case s[j] == '*' && s[j+1] == '/':
			depth--
			j++

			if depth == 0 {
				return j + 1
			}
		}
	}

	return len(s)
}

// goLine reports whether the line that starts at i is GO, the batch separator
// of SQL Server's tools, and returns where the next line starts and how many
// times the batch runs. A trailing -- comment is allowed, and so is a repeat
// count: GO runs the batch once, GO 3 runs it three times, GO 0 drops it. A count
// over 65535 is no count, so that a typing error does not fill the memory.
func goLine(s string, i int) (next int, count int, ok bool) {
	end := strings.IndexByte(s[i:], '\n')
	if end < 0 {
		end = len(s) - i
	}

	line, _, _ := strings.Cut(s[i:i+end], "--")

	fields := strings.Fields(line)
	if len(fields) == 0 || len(fields) > 2 || !strings.EqualFold(fields[0], "GO") {
		return 0, 0, false
	}

	count = 1

	if len(fields) == 2 {
		n, err := strconv.ParseUint(fields[1], 10, 16)
		if err != nil {
			return 0, 0, false
		}

		count = int(n)
	}

	return min(i+end+1, len(s)), count, true
}

// Split separates a script into statements at the semicolons outside strings,
// names, comments and BEGIN ... END blocks, and at GO lines, whose count repeats
// every statement since the last one. A procedure,
// function, trigger or view runs to the next GO, or to the end, as SQL Server
// takes the rest of the batch as its body. T-SQL needs no semicolon between
// statements, so the statements ant writes that need a variable are written
// without one, and are one statement here.
func (parts) Split(d *schema.Dialect, script string) []string {
	var out []string

	start, batch := 0, 0 // batch is where the statements since the last GO start in out
	body, cases, words := 0, 0, 0
	module := false

	var first []string

	flush := func(end int) {
		statement := strings.TrimSpace(script[start:end])
		if len(tokens(statement)) > 0 {
			out = append(out, statement)
		}

		body, cases, words, module, first = 0, 0, 0, false, nil
	}

	lineStart := true

	for i := 0; i < len(script); {
		c := script[i]

		if lineStart {
			if next, count, ok := goLine(script, i); ok {
				flush(i)

				statements := slices.Clone(out[batch:])
				out = out[:batch]

				for range count {
					out = append(out, statements...)
				}

				i = next
				start = i
				batch = len(out)

				continue
			}
		}

		lineStart = c == '\n'

		switch {
		case (c == 'N' || c == 'n') && i+1 < len(script) && script[i+1] == '\'':
			i = skipQuoted(script, i+1, '\'')
		case c == '\'':
			i = skipQuoted(script, i, '\'')
		case c == '[':
			i = skipQuoted(script, i, ']')
		case c == '"':
			i = skipQuoted(script, i, '"')
		case strings.HasPrefix(script[i:], "--"):
			i = skipLine(script, i)
			lineStart = true
		case strings.HasPrefix(script[i:], "/*"):
			i = skipBlock(script, i)
		case c == ';' && body == 0 && !module:
			flush(i)
			i++
			start = i
		case isWord(c):
			end := i
			for end < len(script) && isWord(script[end]) {
				end++
			}

			word := strings.ToUpper(script[i:end])
			words++

			if words <= 4 {
				first = append(first, word)
				module = module || startsModule(first)
			}

			switch word {
			case "BEGIN":
				switch nextWord(script, end) {
				case "TRAN", "TRANSACTION", "DISTRIBUTED", "DIALOG", "CONVERSATION":
				default:
					body++
				}
			case "CASE":
				cases++
			case "END":
				switch {
				case cases > 0 && nextWord(script, end) != "TRY" && nextWord(script, end) != "CATCH":
					cases--
				case body > 0:
					body--
				}
			}

			i = end
		default:
			i++
		}
	}

	flush(len(script))

	return out
}

// startsModule reports whether the first words of a statement create or alter
// a procedure, function, trigger or view, whose body is the rest of the batch.
func startsModule(words []string) bool {
	if len(words) < 2 || words[0] != "CREATE" && words[0] != "ALTER" {
		return false
	}

	rest := words[1:]
	if len(rest) >= 2 && rest[0] == "OR" && rest[1] == "ALTER" {
		rest = rest[2:]
	}

	if len(rest) == 0 {
		return false
	}

	switch rest[0] {
	case "PROC", "PROCEDURE", "FUNCTION", "TRIGGER", "VIEW":
		return true
	}

	return false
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

// ImplicitCommit is false: SQL Server runs DDL in a transaction.
func (parts) ImplicitCommit(d *schema.Dialect, statement string) bool { return false }
