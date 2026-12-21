package migrate

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/skudra-go/ant/schema"
)

// unrecorded returns an error if the database already has a table that the
// first migration creates, and no record of any versioned migration: it had its
// schema before ant, or its history is gone. up would stop at that table, or
// drop it first where the file says so, as a baseline made from a MySQL dump did
// before adopt left that out, and empty every table (#469). What such a database
// needs is baseline. through is as up takes it.
func (e *engine) unrecorded(
	ctx context.Context,
	q schema.Querier,
	entries []Entry,
	rows []record,
	through string,
) error {
	if slices.ContainsFunc(rows, func(r record) bool { return r.Kind == Versioned }) {
		return nil
	}

	i := slices.IndexFunc(entries, func(entry Entry) bool {
		return entry.Kind == Versioned && entry.migration != nil
	})

	if i < 0 || entries[i].State != Pending || !within(*entries[i].migration, through) {
		return nil
	}

	made := e.creates(entries[i].migration.SQL)
	if len(made) == 0 {
		return nil
	}

	names, err := e.tableNames(ctx, q)
	if err != nil {
		return err
	}

	for _, table := range made {
		if !slices.ContainsFunc(names, func(name string) bool {
			return strings.EqualFold(name, lastName(table))
		}) {
			continue
		}

		// A table of that name can be in another schema than the file makes it
		// in, so the server says whether the name as the file writes it is there.
		found, err := q.QueryContext(ctx, "SELECT 1 FROM "+table+" WHERE 1 = 0")
		if err != nil {
			if ctx.Err() != nil {
				return err
			}

			continue
		}

		if err := found.Close(); err != nil {
			return err
		}

		return fmt.Errorf(
			"%w: %s creates %s, which the database already has. If this database has that "+
				"schema already, record the migration without running it: baseline %s",
			ErrNotBaselined,
			entries[i].ID,
			table,
			entries[i].migration.Version,
		)
	}

	return nil
}

// tableNames returns the names of the database's tables, in every schema it
// shows. A dialect of someone else's whose database has no such list gets none.
func (e *engine) tableNames(ctx context.Context, q schema.Querier) ([]string, error) {
	query := "SELECT table_name FROM information_schema.tables"

	if e.d.Name == "sqlite" {
		query = "SELECT name FROM sqlite_master WHERE type = 'table'"
	}

	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return nil, ctx.Err()
	}
	defer rows.Close()

	var out []string

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}

		out = append(out, name)
	}

	return out, rows.Err()
}

// creates returns the tables a script makes, each as the script writes its
// name. One it makes only if it is missing is left out, as it is no conflict.
func (e *engine) creates(script string) []string {
	var out []string

	for _, statement := range e.d.Runner.Split(e.d, script) {
		rest, ok := afterWords(unwrapped(statement), "CREATE", "TABLE")
		if !ok {
			continue
		}

		if _, ok := afterWords(rest, "IF"); ok {
			continue
		}

		if name := qualifiedName(rest); name != "" {
			out = append(out, name)
		}
	}

	return out
}

// afterWords returns what follows words at the start of text, in any case.
func afterWords(text string, words ...string) (string, bool) {
	for _, word := range words {
		text = strings.TrimSpace(text)

		if len(text) <= len(word) || !strings.EqualFold(text[:len(word)], word) ||
			!strings.ContainsRune(" \t\r\n", rune(text[len(word)])) {
			return "", false
		}

		text = text[len(word):]
	}

	return strings.TrimSpace(text), true
}

// qualifiedName returns the name at the start of text, quotes and schema
// included, up to the space or parenthesis after it.
func qualifiedName(text string) string {
	var closing byte

	for i := range len(text) {
		c := text[i]

		switch {
		case closing != 0:
			if c == closing {
				closing = 0
			}
		case c == '"' || c == '`':
			closing = c
		case c == '[':
			closing = ']'
		case strings.IndexByte(" \t\r\n(;", c) >= 0:
			return text[:i]
		}
	}

	if closing != 0 {
		return ""
	}

	return text
}

// lastName returns the last part of a qualified name, without its quotes.
func lastName(name string) string {
	start := 0

	var closing byte

	for i := range len(name) {
		c := name[i]

		switch {
		case closing != 0:
			if c == closing {
				closing = 0
			}
		case c == '"' || c == '`':
			closing = c
		case c == '[':
			closing = ']'
		case c == '.':
			start = i + 1
		}
	}

	last := name[start:]
	if len(last) < 2 {
		return last
	}

	inside := last[1 : len(last)-1]

	switch last[0] {
	case '"', '`':
		return strings.ReplaceAll(inside, last[:1]+last[:1], last[:1])
	case '[':
		return strings.ReplaceAll(inside, "]]", "]")
	}

	return last
}
