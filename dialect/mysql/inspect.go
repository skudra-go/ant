package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/skudra-go/ant/schema"
)

// Inspect reads the tables in schemas, which MySQL calls databases, plus the
// connection's own, from information_schema.
//
// MySQL keeps no name for a primary key but PRIMARY, so it is reported with
// the name ant gives it by default, as Canonical expects it. A unique index on
// plain columns is reported as a unique constraint, which in MySQL is the same
// thing; the index MySQL makes for a foreign key no index serves is left out,
// as it comes and goes with the key; and MariaDB's JSON, a longtext with a
// check named after its column, is reported as json.
func (p parts) Inspect(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	schemas []string,
) (*schema.Schema, error) {
	current, err := d.Inspector.DefaultSchema(ctx, d, q)
	if err != nil {
		return nil, err
	}

	names := []string{current}

	for _, name := range schemas {
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}

	r := &reader{
		p:       p,
		d:       d,
		q:       q,
		current: current,
		names:   names,
		tables:  map[schema.Ref]*live{},
	}

	out := &schema.Schema{Format: schema.Format, Dialect: d.Name}

	for _, step := range []struct {
		what string
		run  func(context.Context) error
	}{
		{"tables", r.readTables},
		{"columns", r.readColumns},
		{"keys", r.readKeys},
		{"checks", r.readChecks},
		{"indexes", r.readIndexes},
	} {
		if err := step.run(ctx); err != nil {
			return nil, fmt.Errorf("%s: inspect %s: %w", d.Name, step.what, err)
		}
	}

	for _, t := range r.order {
		out.Tables = append(out.Tables, t.into)
	}

	rows, err := q.QueryContext(
		ctx,
		"SELECT schema_name FROM information_schema.schemata WHERE schema_name IN ("+in(
			len(names),
		)+")",
		args(names)...,
	)
	if err != nil {
		return nil, fmt.Errorf("%s: inspect schemas: %w", d.Name, err)
	}

	err = each(rows, func() error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}

		if name != current {
			out.Schemas = append(out.Schemas, name)
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: inspect schemas: %w", d.Name, err)
	}

	out.Sort()

	return out, nil
}

// reader reads the tables of the schemas named, one kind of thing at a time.
type reader struct {
	p       parts
	d       *schema.Dialect
	q       schema.Querier
	current string
	names   []string
	tables  map[schema.Ref]*live
	order   []*live
}

// live is a table being read, with what is needed to read the rest of it.
type live struct {
	into      *schema.Table
	collation string
}

func (r *reader) ref(schemaName, table string) schema.Ref {
	if schemaName == r.current {
		schemaName = ""
	}

	return schema.Ref{Schema: schemaName, Name: table}
}

func (r *reader) table(schemaName, table string) *live {
	return r.tables[r.ref(schemaName, table)]
}

func (r *reader) query(ctx context.Context, query string) (*sql.Rows, error) {
	return r.q.QueryContext(
		ctx,
		strings.ReplaceAll(query, "$schemas", in(len(r.names))),
		args(r.names)...)
}

func (r *reader) readTables(ctx context.Context) error {
	rows, err := r.query(ctx, `
		SELECT table_schema, table_name, coalesce(table_comment, ''), coalesce(table_collation, '')
		FROM information_schema.tables
		WHERE table_schema IN ($schemas) AND table_type IN ('BASE TABLE', 'SYSTEM VERSIONED')
		ORDER BY table_schema, table_name`)
	if err != nil {
		return err
	}

	return each(rows, func() error {
		var (
			schemaName string
			t          = &live{into: new(schema.Table)}
		)

		if err := rows.Scan(&schemaName, &t.into.Name, &t.into.Comment, &t.collation); err != nil {
			return err
		}

		ref := r.ref(schemaName, t.into.Name)
		t.into.Schema = ref.Schema
		r.tables[ref] = t
		r.order = append(r.order, t)

		return nil
	})
}

func (r *reader) readColumns(ctx context.Context) error {
	rows, err := r.query(ctx, `
		SELECT table_schema, table_name, column_name, column_type, is_nullable,
			column_default, extra, generation_expression, collation_name, column_comment
		FROM information_schema.columns
		WHERE table_schema IN ($schemas)
		ORDER BY table_schema, table_name, ordinal_position`)
	if err != nil {
		return err
	}

	return each(rows, func() error {
		var (
			schemaName, table, name, columnType, nullable string
			def, extra, generated, collation, comment     sql.NullString
		)

		if err := rows.Scan(
			&schemaName,
			&table,
			&name,
			&columnType,
			&nullable,
			&def,
			&extra,
			&generated,
			&collation,
			&comment,
		); err != nil {
			return err
		}

		t := r.table(schemaName, table)
		if t == nil {
			return nil // a view's
		}

		c := &schema.Column{
			Name:     name,
			Type:     typeName(columnType),
			Nullable: nullable == "YES",
			Identity: strings.Contains(strings.ToLower(extra.String), "auto_increment"),
			Comment:  comment.String,
		}

		if strings.Contains(strings.ToUpper(extra.String), "GENERATED") && generated.String != "" &&
			!strings.Contains(strings.ToUpper(extra.String), "DEFAULT_GENERATED") {
			c.Generated = r.p.stored(generated.String)
		} else {
			c.Default = r.p.storedDefault(c.Type, def, extra.String)
		}

		if collation.String != t.collation {
			c.Collation = collation.String
		}

		t.into.Columns = append(t.into.Columns, c)

		return nil
	})
}

// stored returns an expression as the server wrote it into information_schema:
// MySQL escapes its quotes with backslashes there, which MariaDB does not.
func (p parts) stored(expr string) string {
	if p.maria {
		return expr
	}

	var b strings.Builder

	for i := 0; i < len(expr); i++ {
		if expr[i] == '\\' && i+1 < len(expr) && (expr[i+1] == '\'' || expr[i+1] == '\\') {
			i++
		}

		b.WriteByte(expr[i])
	}

	return b.String()
}

// storedDefault returns a column's default as SQL. MariaDB reports it so, and
// NULL for none. MySQL reports an expression so, with DEFAULT_GENERATED in
// extra, and a literal as its bare value, which is quoted here unless the
// column holds numbers.
func (p parts) storedDefault(columnType string, def sql.NullString, extra string) string {
	switch {
	case !def.Valid:
		return ""
	case p.maria && def.String == "NULL":
		return ""
	case p.maria:
		return def.String
	case strings.Contains(strings.ToUpper(extra), "DEFAULT_GENERATED"):
		return p.stored(def.String)
	case numeric(columnType):
		return def.String
	}

	return literal(def.String)
}

// numeric reports a column type whose default MySQL reports as a number.
func numeric(columnType string) bool {
	base, _, _ := strings.Cut(columnType, "(")
	base, _, _ = strings.Cut(base, " ")

	switch base {
	case "tinyint", "smallint", "mediumint", "int", "bigint", "decimal", "float", "double", "bit",
		"year":
		return true
	}

	return false
}

func (r *reader) readKeys(ctx context.Context) error {
	rows, err := r.query(ctx, `
		SELECT tc.table_schema, tc.table_name, tc.constraint_name, tc.constraint_type, k.column_name,
			coalesce(k.referenced_table_schema, ''), coalesce(k.referenced_table_name, ''),
			coalesce(k.referenced_column_name, ''),
			coalesce(rc.update_rule, ''), coalesce(rc.delete_rule, '')
		FROM information_schema.table_constraints tc
		JOIN information_schema.key_column_usage k
			ON k.constraint_schema = tc.constraint_schema AND k.table_schema = tc.table_schema
			AND k.table_name = tc.table_name AND k.constraint_name = tc.constraint_name
		LEFT JOIN information_schema.referential_constraints rc
			ON rc.constraint_schema = tc.constraint_schema AND rc.table_name = tc.table_name
			AND rc.constraint_name = tc.constraint_name
		WHERE tc.table_schema IN ($schemas) AND tc.constraint_type IN ('PRIMARY KEY', 'FOREIGN KEY')
		ORDER BY tc.table_schema, tc.table_name, tc.constraint_name, k.ordinal_position`)
	if err != nil {
		return err
	}

	return each(rows, func() error {
		var schemaName, table, name, kind, column, refSchema, refTable, refColumn, onUpdate, onDelete string

		if err := rows.Scan(
			&schemaName,
			&table,
			&name,
			&kind,
			&column,
			&refSchema,
			&refTable,
			&refColumn,
			&onUpdate,
			&onDelete,
		); err != nil {
			return err
		}

		t := r.table(schemaName, table)
		if t == nil {
			return nil
		}

		if kind == "PRIMARY KEY" {
			if t.into.PrimaryKey == nil {
				t.into.PrimaryKey = &schema.Key{Name: schema.PrimaryKeyName(r.d, table)}
			}

			t.into.PrimaryKey.Columns = append(t.into.PrimaryKey.Columns, column)

			return nil
		}

		var key *schema.ForeignKey

		if n := len(t.into.ForeignKeys); n > 0 && t.into.ForeignKeys[n-1].Name == name {
			key = t.into.ForeignKeys[n-1]
		} else {
			key = &schema.ForeignKey{
				Name:     name,
				RefTable: refTable,
				OnDelete: action(onDelete),
				OnUpdate: action(onUpdate),
			}

			if refSchema != r.current {
				key.RefSchema = refSchema
			}

			t.into.ForeignKeys = append(t.into.ForeignKeys, key)
		}

		key.Columns = append(key.Columns, column)
		key.RefColumns = append(key.RefColumns, refColumn)

		return nil
	})
}

// action is a foreign key's action as the schema writes it: empty for NO
// ACTION, and for RESTRICT, which InnoDB treats the same way.
func action(rule string) string {
	switch rule = strings.ToUpper(strings.TrimSpace(rule)); rule {
	case "NO ACTION", "RESTRICT":
		return ""
	}

	return rule
}

func (r *reader) readChecks(ctx context.Context) error {
	query := `
		SELECT tc.table_schema, tc.table_name, tc.constraint_name, cc.check_clause
		FROM information_schema.table_constraints tc
		JOIN information_schema.check_constraints cc
			ON cc.constraint_schema = tc.constraint_schema AND cc.constraint_name = tc.constraint_name
		WHERE tc.table_schema IN ($schemas) AND tc.constraint_type = 'CHECK'
		ORDER BY tc.table_schema, tc.table_name, tc.constraint_name`

	// MariaDB names a check within its table, and says which table it is on.
	if r.p.maria {
		query = `
			SELECT constraint_schema, table_name, constraint_name, check_clause
			FROM information_schema.check_constraints
			WHERE constraint_schema IN ($schemas)
			ORDER BY constraint_schema, table_name, constraint_name`
	}

	rows, err := r.query(ctx, query)
	if err != nil {
		return err
	}

	return each(rows, func() error {
		var schemaName, table, name, expr string
		if err := rows.Scan(&schemaName, &table, &name, &expr); err != nil {
			return err
		}

		t := r.table(schemaName, table)
		if t == nil {
			return nil
		}

		expr = r.p.stored(expr)

		// MariaDB's JSON is a longtext whose check, named after the column,
		// says it holds JSON.
		if c := t.into.Column(name); r.p.maria && c != nil &&
			reduced(expr) == reduced("json_valid("+r.d.Quote(name)+")") {
			c.Type = "json"
			c.Collation = ""

			return nil
		}

		t.into.Checks = append(t.into.Checks, &schema.Check{Name: name, Expr: expr})

		return nil
	})
}

func (r *reader) readIndexes(ctx context.Context) error {
	expression := "coalesce(expression, '')"

	if r.p.maria {
		expression = "''" // MariaDB indexes no expression
	}

	rows, err := r.query(ctx, `
		SELECT table_schema, table_name, index_name, non_unique, coalesce(column_name, ''),
			coalesce(collation, 'A'), index_type, `+expression+`
		FROM information_schema.statistics
		WHERE table_schema IN ($schemas) AND index_name <> 'PRIMARY'
		ORDER BY table_schema, table_name, index_name, seq_in_index`)
	if err != nil {
		return err
	}

	type found struct {
		table *live
		index *schema.Index
	}

	var list []found

	err = each(rows, func() error {
		var (
			schemaName, table, name, column, collation, method, expr string
			nonUnique                                                int64
		)

		if err := rows.Scan(
			&schemaName,
			&table,
			&name,
			&nonUnique,
			&column,
			&collation,
			&method,
			&expr,
		); err != nil {
			return err
		}

		t := r.table(schemaName, table)
		if t == nil {
			return nil
		}

		if n := len(list); n == 0 || list[n-1].table != t || list[n-1].index.Name != name {
			index := &schema.Index{Name: name, Unique: nonUnique == 0}

			if method = strings.ToLower(method); method != "btree" {
				index.Method = method
			}

			list = append(list, found{t, index})
		}

		part := schema.IndexPart{Column: column, Desc: collation == "D"}

		if column == "" {
			part.Expr = r.p.stored(expr)
		}

		index := list[len(list)-1].index
		index.Parts = append(index.Parts, part)

		return nil
	})
	if err != nil {
		return err
	}

	for _, f := range list {
		t := f.table.into

		switch {
		case keyIndex(t, f.index):
			continue
		case f.index.Unique && plain(f.index):
			t.Uniques = append(
				t.Uniques,
				&schema.Key{Name: f.index.Name, Columns: columns(f.index)},
			)
		default:
			t.Indexes = append(t.Indexes, f.index)
		}
	}

	return nil
}

// keyIndex reports the index MySQL made for a foreign key of t, which has the
// key's name and columns.
func keyIndex(t *schema.Table, i *schema.Index) bool {
	if i.Unique || !plain(i) {
		return false
	}

	return slices.ContainsFunc(t.ForeignKeys, func(k *schema.ForeignKey) bool {
		return k.Name == i.Name && slices.Equal(k.Columns, columns(i))
	})
}

// plain reports an index on columns, in ascending order, with nothing else
// about it: what a unique constraint is.
func plain(i *schema.Index) bool {
	if i.Where != "" || len(i.Include) > 0 ||
		(i.Method != "" && i.Method != "btree" && i.Method != "hash") {
		return false
	}

	for _, p := range i.Parts {
		if p.Column == "" || p.Desc || p.Nulls != "" {
			return false
		}
	}

	return true
}

func columns(i *schema.Index) []string {
	out := make([]string, len(i.Parts))

	for n, p := range i.Parts {
		out[n] = p.Column
	}

	return out
}

// Canonical returns target as MySQL stores it: MySQL keeps what it is given,
// in its own spelling. Types are written as typeName writes them; the primary
// key has the default name, as Inspect reports it, and columns that cannot
// hold NULL; a bool's default is 1 or 0; a unique index on plain columns is a
// unique constraint; the B-tree and hash methods, which InnoDB both builds as a
// B-tree, are the default; and MariaDB's generated columns can hold NULL.
// Expressions are read back from the server, which spells them its own way.
func (p parts) Canonical(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
	target *schema.Schema,
) (*schema.Schema, error) {
	out := target.Clone()

	for _, t := range out.Tables {
		for _, c := range t.Columns {
			c.Type = typeName(c.Type)
			c.Default = timestampDefault(c.Type, c.Default)

			if c.Identity {
				c.Nullable = false
			}

			if c.Generated != "" {
				c.Default = ""
				c.Nullable = c.Nullable || p.maria
			}

			if c.Type == "tinyint(1)" {
				switch strings.ToLower(c.Default) {
				case "true":
					c.Default = "1"
				case "false":
					c.Default = "0"
				}
			}
		}

		if k := t.PrimaryKey; k != nil {
			k.Name = schema.PrimaryKeyName(d, t.Name)

			for _, name := range k.Columns {
				if c := t.Column(name); c != nil {
					c.Nullable = false
				}
			}
		}

		for _, k := range t.ForeignKeys {
			k.OnDelete = action(k.OnDelete)
			k.OnUpdate = action(k.OnUpdate)
		}

		indexes := t.Indexes[:0]

		for _, i := range t.Indexes {
			i.Concurrent = false

			if i.Method = strings.ToLower(i.Method); i.Method == "btree" || i.Method == "hash" {
				i.Method = ""
			}

			if i.Unique && plain(i) {
				t.Uniques = append(t.Uniques, &schema.Key{Name: i.Name, Columns: columns(i)})

				continue
			}

			indexes = append(indexes, i)
		}

		t.Indexes = indexes

		if err := p.spelled(ctx, d, conn, t); err != nil {
			return nil, err
		}
	}

	out.Sort()

	return out, nil
}

// SameExpression compares two expressions as MySQL reads them: names with
// their quotes, strings with their character set introducers, keywords and
// names in any case, parentheses and spaces, and numbers in any spelling, are
// the same. NOW is CURRENT_TIMESTAMP, and TRUE and FALSE are 1 and 0.
func (parts) SameExpression(d *schema.Dialect, a, b string) bool {
	return reduced(a) == reduced(b)
}

func reduced(expr string) string {
	list := tokens(expr, true)

	var out strings.Builder

	for i, t := range list {
		switch t.kind {
		case word:
			w := strings.ToLower(t.raw)

			// _utf8mb4'x' is 'x'.
			if strings.HasPrefix(w, "_") && i+1 < len(list) && list[i+1].kind == text {
				continue
			}

			switch w {
			case "now", "localtimestamp", "localtime":
				w = "current_timestamp"
			case "true":
				w = "1"
			case "false":
				w = "0"
			}

			out.WriteString(w)
		case quoted:
			out.WriteString(strings.ToLower(strings.ReplaceAll(t.raw[1:len(t.raw)-1], "``", "`")))
		case text:
			out.WriteString("'" + strings.ReplaceAll(t.value(), "'", "''") + "'")
		case number:
			if f, err := strconv.ParseFloat(t.raw, 64); err == nil {
				out.WriteString(strconv.FormatFloat(f, 'g', -1, 64))
			} else {
				out.WriteString(t.raw)
			}
		case symbol:
			if t.raw == "(" || t.raw == ")" {
				continue
			}

			out.WriteString(t.raw)
		}

		out.WriteByte(' ')
	}

	return out.String()
}

// DefaultSchema returns the connection's database.
func (p parts) DefaultSchema(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
) (string, error) {
	return p.Database(ctx, d, q)
}

// RelationColumns reads the columns of a table or view.
func (parts) RelationColumns(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	ref schema.Ref,
) ([]string, bool, error) {
	var schemaName any

	if ref.Schema != "" {
		schemaName = ref.Schema
	}

	rows, err := q.QueryContext(
		ctx,
		`
		SELECT column_name FROM information_schema.columns
		WHERE table_schema = coalesce(?, DATABASE()) AND table_name = ?
		ORDER BY ordinal_position`,
		schemaName,
		ref.Name,
	)
	if err != nil {
		return nil, false, err
	}

	var out []string

	err = each(rows, func() error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}

		out = append(out, name)

		return nil
	})

	return out, len(out) > 0, err
}

// ExternalTypes returns nil: MySQL has no types a schema makes.
func (parts) ExternalTypes(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	s *schema.Schema,
) ([]schema.ExternalType, error) {
	return nil, nil
}

// Summary reads the server's version, the database, its size, and each table's
// rows, as information_schema estimates them.
func (p parts) Summary(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
) (*schema.Summary, error) {
	out := new(schema.Summary)

	var size int64

	err := queryRow(
		ctx,
		q,
		[]any{&out.Version, &out.Name, &size},
		`SELECT VERSION(), DATABASE(), coalesce(sum(data_length + index_length), 0)
		FROM information_schema.tables WHERE table_schema = DATABASE()`,
	)
	if err != nil {
		return nil, err
	}

	out.Size = sizeOf(size)

	rows, err := q.QueryContext(ctx, `
		SELECT table_name, coalesce(table_rows, 0), coalesce(data_length + index_length, 0)
		FROM information_schema.tables
		WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE'
		ORDER BY table_name`)
	if err != nil {
		return nil, err
	}

	err = each(rows, func() error {
		var (
			t    schema.TableSummary
			size int64
		)

		if err := rows.Scan(&t.Name, &t.Rows, &size); err != nil {
			return err
		}

		t.Size = sizeOf(size)
		out.Tables = append(out.Tables, t)

		return nil
	})

	return out, err
}

// sizeOf writes a size as PostgreSQL's pg_size_pretty does.
func sizeOf(n int64) string {
	units := []string{"bytes", "kB", "MB", "GB", "TB"}
	value := float64(n)

	for i, unit := range units {
		if value < 10240 || i == len(units)-1 {
			if i == 0 {
				return fmt.Sprintf("%d %s", n, unit)
			}

			return fmt.Sprintf("%.0f %s", value, unit)
		}

		value /= 1024
	}

	return ""
}

// in returns n placeholders, separated by commas.
func in(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

func args(names []string) []any {
	out := make([]any, len(names))

	for i, name := range names {
		out[i] = name
	}

	return out
}

// each runs fn for each row, and closes rows.
func each(rows *sql.Rows, fn func() error) error {
	defer rows.Close()

	for rows.Next() {
		if err := fn(); err != nil {
			return err
		}
	}

	return rows.Err()
}
