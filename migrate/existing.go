package migrate

import (
	"context"
	"errors"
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

	made := e.creates(entries[i].migration.body())
	if len(made) == 0 {
		return nil
	}

	names, err := e.tableNames(ctx, q)
	if err != nil {
		return err
	}

	table, err := e.present(ctx, q, names, made)
	if err != nil || table == "" {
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

// foreign reports whether the history is another program's: migrations ran, none
// of them is one of these files, and none of the tables these files create is
// here. Two programs that migrate one database and leave Config.HistoryTable as
// it is share a history, and each reads the other's rows as its own files,
// edited or gone. Repair, which is what those need, then recorded a file as
// applied that never ran, or removed the other program's history (#404).
//
// A project whose only migration was edited has its tables, so it is not taken
// for one.
func (e *engine) foreign(ctx context.Context, q schema.Querier, entries []Entry) (bool, error) {
	var made []string

	ran := false

	for _, entry := range entries {
		if entry.Kind != Versioned {
			continue
		}

		switch entry.State {
		case Changed, Missing:
			ran = true
		case Pending, Late, Skipped:
		default:
			return false, nil
		}

		if m := entry.migration; m != nil && m.run == nil {
			made = append(made, e.creates(m.body())...)
		}
	}

	if !ran || len(made) == 0 {
		return false, nil
	}

	// The history is a table itself, so no names means a database that does not
	// list them, and nothing to judge by.
	names, err := e.tableNames(ctx, q)
	if err != nil || len(names) == 0 {
		return false, err
	}

	table, err := e.present(ctx, q, names, made)

	return err == nil && table == "", err
}

// foreignAdvice is what to do about a history that is another program's.
const foreignAdvice = "none of the migrations that ran on this database is one of these files, " +
	"and none of the tables these files create is here. If another program migrates this " +
	"database, give each program a Config.HistoryTable of its own. If none does and there is " +
	"no data to keep, run reset"

// notOurs is the error for a history that foreign finds to be another program's.
// Each migration that ran is named without the advice for one of this program's
// own.
func notOurs(entries []Entry) error {
	var problems []error

	for _, entry := range entries {
		switch {
		case entry.State == Changed && entry.appliedAs != "":
			problems = append(
				problems,
				fmt.Errorf("%w: %s was applied as %s", ErrChecksum, entry.ID, entry.appliedAs),
			)
		case entry.State == Changed:
			problems = append(problems, fmt.Errorf("%w: %s", ErrChecksum, entry.ID))
		case entry.State == Missing:
			problems = append(problems, fmt.Errorf("%w: %s", ErrMissing, entry.ID))
		}
	}

	return errors.Join(append(problems, errors.New("ant: "+foreignAdvice))...)
}

// present returns the first of tables, each as a script writes its name, that
// the database has, or "". names are those tableNames gives.
func (e *engine) present(
	ctx context.Context,
	q schema.Querier,
	names, tables []string,
) (string, error) {
	for _, table := range tables {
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
				return "", err
			}

			continue
		}

		if err := found.Close(); err != nil {
			return "", err
		}

		return table, nil
	}

	return "", nil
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
