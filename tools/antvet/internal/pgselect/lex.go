package pgselect

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// kind is the kind of a token.
type kind int

const (
	tEOF    kind = iota
	tIdent       // a name, folded to lower case unless quoted
	tString      // a string constant of any form
	tNumber      // a numeric constant
	tParam       // $1, @name, or ? as ant's Bind takes them
	tOp          // an operator, such as =, ||, ::, or *
	tPunct       // ( ) [ ] , . ; :
)

// token is one token of a statement.
type token struct {
	kind   kind
	text   string // an identifier's name as PostgreSQL reads it, or the token's text
	quoted bool   // an identifier written in double quotes
}

// opChars are the characters PostgreSQL builds operators from, but the
// backquote, which PostgreSQL allows in an operator but which no built-in one
// has, and which is MySQL's quote for names: text with one is not read.
const opChars = "+-*/<>=~!@#%^&|"

// lex splits text into tokens as PostgreSQL does, or reports false for text it
// does not take apart with certainty, such as a Unicode escape.
func lex(text string) ([]token, bool) {
	var out []token

	for i := 0; i < len(text); {
		c := text[i]

		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case strings.HasPrefix(text[i:], "--"):
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				return append(out, token{kind: tEOF}), true
			}

			i += end
		case strings.HasPrefix(text[i:], "/*"):
			end, ok := blockComment(text, i)
			if !ok {
				return nil, false
			}

			i = end
		case c == '\'':
			end, ok := quoted(text, i, '\'', false)
			if !ok {
				return nil, false
			}

			out = append(out, token{kind: tString, text: text[i:end]})
			i = end
		case c == '"':
			end, ok := quoted(text, i, '"', false)
			if !ok || end-i == 2 {
				return nil, false // unterminated, or the zero-length name PostgreSQL refuses
			}

			name := strings.ReplaceAll(text[i+1:end-1], `""`, `"`)
			out = append(out, token{kind: tIdent, text: name, quoted: true})
			i = end
		case (c == 'e' || c == 'E') && i+1 < len(text) && text[i+1] == '\'':
			end, ok := quoted(text, i+1, '\'', true)
			if !ok {
				return nil, false
			}

			out = append(out, token{kind: tString, text: text[i:end]})
			i = end
		case (c == 'b' || c == 'B' || c == 'x' || c == 'X' || c == 'n' || c == 'N') &&
			i+1 < len(text) && text[i+1] == '\'':
			end, ok := quoted(text, i+1, '\'', false)
			if !ok {
				return nil, false
			}

			out = append(out, token{kind: tString, text: text[i:end]})
			i = end
		case (c == 'u' || c == 'U') && i+1 < len(text) && text[i+1] == '&':
			return nil, false // U&'...' and U&"...", with escapes this does not read
		case c == '$' && i+1 < len(text) && text[i+1] >= '0' && text[i+1] <= '9':
			end := i + 1
			for end < len(text) && text[end] >= '0' && text[end] <= '9' {
				end++
			}

			out = append(out, token{kind: tParam, text: text[i:end]})
			i = end
		case c == '$':
			end, ok := dollarQuoted(text, i)
			if !ok {
				return nil, false
			}

			out = append(out, token{kind: tString, text: text[i:end]})
			i = end
		case c == '@' && i+1 < len(text) && identStart(text[i+1:]):
			end := i + 1 + identLength(text[i+1:])
			out = append(out, token{kind: tParam, text: text[i:end]})
			i = end
		case c == '?':
			// ant's Bind reads every ? as a placeholder, so it is a token of its
			// own: in =? it follows an operator, not part of it.
			out = append(out, token{kind: tParam, text: "?"})
			i++
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(text) && text[i+1] >= '0' && text[i+1] <= '9':
			end := number(text, i)
			out = append(out, token{kind: tNumber, text: text[i:end]})
			i = end
		case identStart(text[i:]):
			end := i + identLength(text[i:])
			out = append(out, token{kind: tIdent, text: fold(text[i:end])})
			i = end
		case c == ':' && i+1 < len(text) && text[i+1] == ':':
			out = append(out, token{kind: tOp, text: "::"})
			i += 2
		case strings.IndexByte("()[],.;:", c) >= 0:
			out = append(out, token{kind: tPunct, text: text[i : i+1]})
			i++
		case strings.IndexByte(opChars, c) >= 0:
			end := operator(text, i)
			out = append(out, token{kind: tOp, text: text[i:end]})
			i = end
		default:
			return nil, false
		}
	}

	return append(out, token{kind: tEOF}), true
}

// blockComment returns the end of the comment at i. PostgreSQL nests them.
func blockComment(text string, i int) (int, bool) {
	depth := 0

	for i < len(text) {
		switch {
		case strings.HasPrefix(text[i:], "/*"):
			depth++
			i += 2
		case strings.HasPrefix(text[i:], "*/"):
			depth--
			i += 2

			if depth == 0 {
				return i, true
			}
		default:
			i++
		}
	}

	return 0, false
}

// quoted returns the end of the quoted text at i, where a doubled quote stands
// for one, and, if backslashes escape, a backslash escapes what follows it.
func quoted(text string, i int, quote byte, backslashes bool) (int, bool) {
	for j := i + 1; j < len(text); j++ {
		switch {
		case backslashes && text[j] == '\\':
			j++
		case text[j] == quote && j+1 < len(text) && text[j+1] == quote:
			j++
		case text[j] == quote:
			return j + 1, true
		}
	}

	return 0, false
}

// dollarQuoted returns the end of the dollar-quoted string at i, as $$...$$ or
// $tag$...$tag$.
func dollarQuoted(text string, i int) (int, bool) {
	end := strings.IndexByte(text[i+1:], '$')
	if end < 0 {
		return 0, false
	}

	tag := text[i : i+end+2]
	if inner := tag[1 : len(tag)-1]; inner != "" &&
		(!identStart(inner) || identLength(inner) != len(inner) || strings.Contains(inner, "$")) {
		return 0, false
	}

	close := strings.Index(text[i+len(tag):], tag)
	if close < 0 {
		return 0, false
	}

	return i + len(tag) + close + len(tag), true
}

// identStart reports whether s starts with a letter or an underscore.
func identStart(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)

	return r == '_' || unicode.IsLetter(r)
}

// identLength returns the length of the unquoted identifier s starts with.
func identLength(s string) int {
	for i, r := range s {
		if r != '_' && r != '$' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return i
		}
	}

	return len(s)
}

// fold lowers the ASCII letters of an unquoted identifier, as PostgreSQL does.
func fold(s string) string {
	return strings.Map(
		func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + 'a' - 'A'
			}

			return r
		},
		s,
	)
}

// number returns the end of the numeric constant at i: digits, a point, an
// exponent, underscores between digits, or a 0x, 0o, or 0b prefix.
func number(text string, i int) int {
	j := i
	for j < len(text) {
		c := text[j]

		switch {
		case c >= '0' && c <= '9', c == '_', c == '.' && !strings.HasPrefix(text[j:], ".."):
			j++
		case c == 'e' || c == 'E':
			j++
			if j < len(text) && (text[j] == '+' || text[j] == '-') {
				j++
			}
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j++ // a hexadecimal digit or prefix; a letter after a number is no name
		default:
			return j
		}
	}

	return j
}

// operator returns the end of the operator at i. As in PostgreSQL, -- and /*
// start a comment within one, and an operator of several characters ends in +
// or - only if it holds one of ~!@#%^&|`?.
func operator(text string, i int) int {
	j := i
	for j < len(text) && strings.IndexByte(opChars, text[j]) >= 0 {
		if strings.HasPrefix(text[j:], "--") || strings.HasPrefix(text[j:], "/*") {
			break
		}

		j++
	}

	if j == i {
		return i + 1 // a comment start, which the caller does not reach here
	}

	op := text[i:j]
	if len(op) > 1 && !strings.ContainsAny(op, "~!@#%^&|`?") {
		for len(op) > 1 && (op[len(op)-1] == '+' || op[len(op)-1] == '-') {
			op = op[:len(op)-1]
		}
	}

	return i + len(op)
}
