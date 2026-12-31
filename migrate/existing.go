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
// needs is baseline.
func (e *engine) unrecorded(
	ctx context.Context,
	q schema.Querier,
	entries []Entry,
	rows []record,
) error {
	if slices.ContainsFunc(rows, func(r record) bool { return r.Kind == Versioned }) {
		return nil
	}

	i := slices.IndexFunc(entries, func(entry Entry) bool {
		return entry.Kind == Versioned && entry.migration != nil
	})

	if i < 0 || entries[i].State != Pending {
		return nil
	}

	made := e.creates(entries[i].migration.body(), false)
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
			"schema already, record the migration without running it: baseline %s. If an "+
			"earlier run failed and left the table behind, remove what it made first",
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
	var made []createdTable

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
			made = append(made, e.creates(m.body(), false)...)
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
	names []string,
	tables []createdTable,
) (string, error) {
	for _, table := range tables {
		if !slices.ContainsFunc(names, func(name string) bool {
			return strings.EqualFold(name, lastName(table.name))
		}) {
			continue
		}

		// A table of that name can be in another schema than the file makes it
		// in, so the server says whether the name as the file writes it is there.
		exists, err := e.hasTable(ctx, q, table)
		if err != nil {
			return "", err
		}

		if !exists {
			continue
		}

		return table.name, nil
	}

	return "", nil
}

// tableNames returns the names of the database's tables, in every schema it
// shows. A dialect of someone else's whose database has no such list gets nil, and
// a database without tables an empty list.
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

	out := []string{}

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}

		out = append(out, name)
	}

	return out, rows.Err()
}

// createdTable is a table a script makes: its name as the script writes it,
// the schemas a SET search_path in the script puts before it when the name is
// not qualified, and the schemas the script created before it. A nil path means
// the script set none, so the connection's search path decides.
type createdTable struct {
	name    string
	path    []string
	created []string
	// unsure takes a table that the server refuses to read, for another reason
	// than that it isn't there, as there.
	unsure bool
	// at is the place of its statement in the script.
	at int
}

// creates returns the tables a script makes, each as the script writes its
// name. One it makes only if it is missing is no conflict, and is there with every.
func (e *engine) creates(script string, every bool) []createdTable {
	var (
		out     []createdTable
		path    []string
		created []string
	)

	for at, statement := range e.d.Runner.Split(e.d, script) {
		statement = unwrapped(statement)

		if p, ok := searchPath(statement); ok {
			path = p

			continue
		}

		if name, ok := createdSchema(statement); ok {
			if !slices.Contains(created, name) {
				created = append(created, name)
			}

			continue
		}

		rest, ok := afterWords(statement, "CREATE", "TABLE")
		if !ok {
			continue
		}

		if _, ok := afterWords(rest, "IF"); ok {
			rest, ok = afterWords(rest, "IF", "NOT", "EXISTS")
			if !ok || !every {
				continue
			}
		}

		if name := qualifiedName(rest); name != "" {
			if hasSchema(name) {
				out = append(
					out,
					createdTable{name: name, created: slices.Clone(created), at: at},
				)
			} else {
				out = append(
					out,
					createdTable{
						name:    name,
						path:    path,
						created: slices.Clone(created),
						at:      at,
					},
				)
			}
		}
	}

	return out
}

// createdSchema returns the schema a CREATE SCHEMA statement makes.
func createdSchema(statement string) (string, bool) {
	rest, ok := afterWords(statement, "CREATE", "SCHEMA")
	if !ok {
		return "", false
	}

	if after, ok := afterWords(rest, "IF"); ok {
		after, ok = afterWords(after, "NOT")
		if !ok {
			return "", false
		}

		after, ok = afterWords(after, "EXISTS")
		if !ok {
			return "", false
		}

		rest = after
	}

	if after, ok := afterWords(rest, "AUTHORIZATION"); ok {
		rest = after
	}

	name := qualifiedName(rest)
	if name == "" {
		return "", false
	}

	return normalizeIdentifier(name), true
}

// hasTable reports whether the database has the table as the script makes it.
// A table the script does not qualify is looked for in the first schema its
// SET search_path names that exists or that the script creates, as PostgreSQL
// resolves it; otherwise the connection's search path decides.
func (e *engine) hasTable(ctx context.Context, q schema.Querier, table createdTable) (bool, error) {
	name := table.name

	if table.path != nil && !hasSchema(table.name) {
		schema, ok, err := e.resolveSchema(ctx, q, table)
		if err != nil {
			return false, err
		}

		if !ok {
			return false, nil
		}

		name = e.d.Quote(schema) + "." + table.name
	}

	found, err := q.QueryContext(ctx, "SELECT 1 FROM "+name+" WHERE 1 = 0")
	if err != nil {
		if ctx.Err() != nil {
			return false, err
		}

		return table.unsure && !e.d.Runner.IsMissingTable(e.d, err), nil
	}

	if err := found.Close(); err != nil {
		return false, err
	}

	return true, nil
}

// resolveSchema returns the schema a table made without one goes to: the first
// in the script's SET search_path that exists or that the script creates. A
// later schema is not where PostgreSQL puts the table when an earlier one is
// there.
func (e *engine) resolveSchema(
	ctx context.Context,
	q schema.Querier,
	table createdTable,
) (string, bool, error) {
	existing, err := e.schemaNames(ctx, q)
	if err != nil {
		return "", false, err
	}

	if existing == nil {
		existing = map[string]bool{}
	}

	for _, name := range table.created {
		existing[name] = true
	}

	user := ""

	if slices.Contains(table.path, "$user") {
		user, err = e.currentUser(ctx, q)
		if err != nil {
			return "", false, err
		}
	}

	schema, ok := resolveSearchPath(table.path, existing, user)

	return schema, ok, nil
}

// resolveSearchPath returns the first schema in path that exists, with $user
// standing for the current user's schema. existing is the database's schemas.
func resolveSearchPath(path []string, existing map[string]bool, user string) (string, bool) {
	for _, name := range path {
		if name == "$user" {
			if user == "" {
				continue
			}

			name = user
		}

		if existing[name] {
			return name, true
		}
	}

	return "", false
}

// schemaNames returns the names of the database's schemas. A dialect of
// someone else's whose database has no such list gets none.
func (e *engine) schemaNames(ctx context.Context, q schema.Querier) (map[string]bool, error) {
	if e.d.Name == "sqlite" {
		return map[string]bool{}, nil
	}

	query := "SELECT schema_name FROM information_schema.schemata"

	if e.d.Name == "postgres" {
		query = "SELECT nspname FROM pg_catalog.pg_namespace"
	}

	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		return map[string]bool{}, nil
	}
	defer rows.Close()

	out := map[string]bool{}

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}

		out[name] = true
	}

	return out, rows.Err()
}

// currentUser returns the database's current user, which a $user in
// search_path stands for.
func (e *engine) currentUser(ctx context.Context, q schema.Querier) (string, error) {
	query := "SELECT current_user"

	if e.d.Name == "mysql" || e.d.Name == "mariadb" {
		query = "SELECT CURRENT_USER()"
	}

	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return "", ctx.Err()
	}
	defer rows.Close()

	if !rows.Next() {
		return "", rows.Err()
	}

	var name string
	if err := rows.Scan(&name); err != nil {
		return "", err
	}

	return name, rows.Err()
}

// searchPath returns the schemas a SET search_path statement names, and
// reports whether the statement is one. A reset to the default gives a nil
// path and true.
func searchPath(statement string) ([]string, bool) {
	text := strings.TrimSpace(statement)

	if strings.EqualFold(text, "RESET search_path") || strings.EqualFold(text, "RESET ALL") {
		return nil, true
	}

	rest, ok := afterWords(text, "SET")
	if !ok {
		return nil, false
	}

	for _, modifier := range []string{"LOCAL", "SESSION"} {
		if after, ok := afterWords(rest, modifier); ok {
			rest = after

			break
		}
	}

	const word = "search_path"

	rest = strings.TrimSpace(rest)
	if len(rest) < len(word) || !strings.EqualFold(rest[:len(word)], word) {
		return nil, false
	}

	rest = rest[len(word):]
	if rest != "" && !strings.ContainsRune(" \t\r\n=", rune(rest[0])) {
		return nil, false
	}

	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimSpace(rest[1:])
	} else if after, ok := afterWords(rest, "TO"); ok {
		rest = after
	} else {
		return nil, false
	}

	if rest == "" {
		return nil, false
	}

	path := []string{}

	for _, item := range splitList(rest) {
		name := strings.TrimSpace(item)
		if name == "" {
			continue
		}

		if strings.EqualFold(name, "DEFAULT") {
			return nil, true
		}

		name = normalizeIdentifier(name)
		if name == "" {
			continue
		}

		path = append(path, name)
	}

	return path, true
}

// splitList splits a comma-separated list, keeping commas inside quotes.
func splitList(text string) []string {
	var (
		out     []string
		start   int
		closing byte
	)

	for i := 0; i < len(text); i++ {
		c := text[i]

		switch {
		case closing != 0:
			if c == closing {
				if i+1 < len(text) && text[i+1] == closing {
					i++
				} else {
					closing = 0
				}
			}
		case c == '"' || c == '`' || c == '\'':
			closing = c
		case c == ',':
			out = append(out, text[start:i])
			start = i + 1
		}
	}

	return append(out, text[start:])
}

// normalizeIdentifier is an identifier as PostgreSQL stores it: unquoted names
// fold to lower case, quoted ones keep their case and lose their quotes.
func normalizeIdentifier(name string) string {
	if unquoted, ok := unquoteIdentifier(name); ok {
		return unquoted
	}

	return strings.ToLower(name)
}

// unquoteIdentifier removes the quotes around a quoted identifier or string
// literal, and reports whether name was quoted.
func unquoteIdentifier(name string) (string, bool) {
	if len(name) < 2 {
		return name, false
	}

	quote := name[0]
	if (quote != '"' && quote != '`' && quote != '\'') || name[len(name)-1] != quote {
		return name, false
	}

	inside := name[1 : len(name)-1]
	doubled := string([]byte{quote, quote})

	return strings.ReplaceAll(inside, doubled, string(quote)), true
}

// hasSchema reports whether a table name as written carries a schema.
func hasSchema(name string) bool {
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
			return true
		}
	}

	return false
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
