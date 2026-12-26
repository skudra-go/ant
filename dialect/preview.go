package dialect

import (
	"database/sql/driver"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"unicode"
)

// SQLPreview is SQL for display, with its argument visibility when substitution
// was requested.
type SQLPreview struct {
	Text           string
	HidesArguments bool
}

// PreviewSQL formats a one-line preview of query. When literal is non-nil it
// substitutes bound arguments into the dialect's placeholders. literal returns
// false for unsupported values. HidesArguments reports an argument that was
// redacted or could not be substituted, including an unknown placeholder layout.
func PreviewSQL(d Dialect, query string, args []any, literal func(any) (string, bool)) SQLPreview {
	if literal == nil || len(args) == 0 {
		return SQLPreview{Text: oneLineSQL(d, query)}
	}

	literals := make([]argumentPreview, len(args))
	hidden := false

	for i, arg := range args {
		literals[i] = inlineLiteral(arg, literal)
		hidden = hidden || literals[i].kind != visibleArgument
	}

	text := inlineSQL(d, query, literals)

	return SQLPreview{Text: oneLineSQL(d, text), HidesArguments: hidden || text == query}
}

func oneLineSQL(d Dialect, query string) string {
	if !strings.Contains(query, "  ") && strings.IndexFunc(query, sqlControl) < 0 {
		return query
	}

	if strings.ContainsRune(strings.ReplaceAll(query, "\r\n", "\n"), '\r') {
		return "-- escaped SQL: " + strconv.QuoteToGraphic(query)
	}

	var out strings.Builder

	esc := lexis(d)
	multiline := strings.ContainsRune(query, '\n')

	for i := 0; i < len(query); {
		if end := skipQuoted(query, i, esc); end > i {
			region := query[i:end]
			if lineComment(region, esc) && end < len(query) {
				previewSpace(&out)
			} else if strings.IndexFunc(region, sqlControl) >= 0 ||
				(multiline && region[0] == '\'' && strings.HasSuffix(strings.TrimRight(out.String(), " "), "'")) {
				return "-- escaped SQL: " + strconv.QuoteToGraphic(query)
			} else {
				out.WriteString(region)
			}

			i = end

			continue
		}

		switch query[i] {
		case ' ', '\r', '\n', '\t':
			previewSpace(&out)
		default:
			out.WriteByte(query[i])
		}

		i++
	}

	text := out.String()
	if strings.IndexFunc(text, sqlControl) >= 0 {
		return "-- escaped SQL: " + strconv.QuoteToGraphic(query)
	}

	return strings.TrimSpace(text)
}

func previewSpace(out *strings.Builder) {
	if out.Len() != 0 && out.String()[out.Len()-1] != ' ' {
		out.WriteByte(' ')
	}
}

func sqlControl(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Bidi_Control)
}

type argumentPreview struct {
	text string
	kind argumentVisibility
}

type argumentVisibility uint8

const (
	opaqueArgument argumentVisibility = iota
	visibleArgument
	redactedArgument
)

func inlineLiteral(arg any, literal func(any) (string, bool)) argumentPreview {
	for range maxDepth {
		rv := reflect.ValueOf(arg)
		if arg == nil || rv.Kind() == reflect.Pointer && rv.IsNil() {
			return formatArgument(nil, literal)
		}

		if _, ok := arg.(slog.LogValuer); ok {
			return argumentPreview{text: "[redacted]", kind: redactedArgument}
		}

		if _, ok := arg.(driver.Valuer); ok {
			if hidesSecret(rv, &trail{}) {
				return argumentPreview{text: "[redacted]", kind: redactedArgument}
			}

			rv = reflect.Indirect(rv)

			t := rv.Type()
			if t.PkgPath() != "database/sql" || t.Kind() != reflect.Struct ||
				!strings.HasPrefix(t.Name(), "Null") {
				return argumentPreview{}
			}

			if !rv.FieldByName("Valid").Bool() {
				return formatArgument(nil, literal)
			}

			arg = rv.Field(0).Interface()

			continue
		}

		if rv.Kind() != reflect.Pointer {
			return formatArgument(arg, literal)
		}

		arg = rv.Elem().Interface()
	}

	return argumentPreview{}
}

func formatArgument(value any, literal func(any) (string, bool)) argumentPreview {
	if text, ok := literal(value); ok {
		return argumentPreview{text: text, kind: visibleArgument}
	}

	return argumentPreview{}
}

func inlineSQL(d Dialect, query string, literals []argumentPreview) string {
	if len(literals) == 0 {
		return query
	}

	mark := d.Placeholder(1)
	prefix := ""

	if numbered(d) {
		prefix = strings.TrimSuffix(mark, "1")
		if prefix == "" || d.Placeholder(2) != prefix+"2" {
			return query
		}
	}

	esc := lexis(d)
	used := make([]bool, len(literals))

	var out strings.Builder

	next, copied := 0, 0

	for i := 0; i < len(query); {
		if end := skipQuoted(query, i, esc); end > i {
			i = end

			continue
		}

		end, arg := inlineMark(query, i, mark, prefix, next)
		if end == i {
			i++

			continue
		}

		if arg < 0 || arg >= len(literals) {
			return query
		}

		out.WriteString(query[copied:i])

		literal := literals[arg]

		switch {
		case literal.kind == opaqueArgument:
			out.WriteString(query[i:end])
		case i > 0 && query[i-1] == '-' && strings.HasPrefix(literal.text, "-"):
			out.WriteByte('(')
			out.WriteString(literal.text)
			out.WriteByte(')')
		default:
			out.WriteString(literal.text)
		}

		used[arg] = true
		next++
		i, copied = end, end
	}

	for _, ok := range used {
		if !ok {
			return query
		}
	}

	out.WriteString(query[copied:])

	return out.String()
}

func inlineMark(query string, i int, mark, prefix string, next int) (end, arg int) {
	if prefix == "" {
		if !strings.HasPrefix(query[i:], mark) || mark == "" {
			return i, 0
		}

		end = i + len(mark)
		if end < len(query) && '0' <= query[end] && query[end] <= '9' {
			return end, -1
		}

		return end, next
	}

	if !strings.HasPrefix(query[i:], prefix) || i > 0 && nameEnds(query[i-1]) {
		return i, 0
	}

	start := i + len(prefix)

	end = start
	for end < len(query) && '0' <= query[end] && query[end] <= '9' {
		end++
	}

	if end == start || (end < len(query) && nameEnds(query[end])) {
		return i, 0
	}

	n, err := strconv.Atoi(query[start:end])
	if err != nil || n == 0 || query[start] == '0' {
		return end, -1
	}

	return end, n - 1
}
