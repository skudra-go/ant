package sqlserver

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/skudra-go/ant/schema"
)

// Inspect reads the tables in schemas, plus the default one, from SQL Server's
// catalog. A default is read without the parentheses SQL Server puts around
// it, and a generated column without the CONVERT to its own type that the DDL
// puts around its expression.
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
		d:       d,
		q:       q,
		current: current,
		names:   names,
		tables:  map[int64]*schema.Table{},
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
		{"foreign keys", r.readForeignKeys},
		{"indexes", r.readIndexes},
	} {
		if err := step.run(ctx); err != nil {
			return nil, fmt.Errorf("sqlserver: inspect %s: %w", step.what, err)
		}
	}

	out.Tables = r.order

	if out.Sequences, err = r.readSequences(ctx); err != nil {
		return nil, fmt.Errorf("sqlserver: inspect sequences: %w", err)
	}

	rows, err := r.query(ctx, "SELECT name FROM sys.schemas WHERE name IN ($schemas)")
	if err != nil {
		return nil, fmt.Errorf("sqlserver: inspect schemas: %w", err)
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
		return nil, fmt.Errorf("sqlserver: inspect schemas: %w", err)
	}

	out.Sort()

	return out, nil
}

// reader reads the tables of the schemas named, one kind of thing at a time.
type reader struct {
	d       *schema.Dialect
	q       schema.Querier
	current string
	names   []string
	tables  map[int64]*schema.Table
	order   []*schema.Table
}

// query runs a query with $schemas replaced by the schemas' names, as
// parameters.
func (r *reader) query(ctx context.Context, query string) (*sql.Rows, error) {
	marks := make([]string, len(r.names))
	args := make([]any, len(r.names))

	for i, name := range r.names {
		marks[i] = fmt.Sprintf("@p%d", i+1)
		args[i] = name
	}

	return r.q.QueryContext(
		ctx,
		strings.ReplaceAll(query, "$schemas", strings.Join(marks, ", ")),
		args...)
}

func (r *reader) readTables(ctx context.Context) error {
	rows, err := r.query(ctx, `
		SELECT t.object_id, SCHEMA_NAME(t.schema_id), t.name, coalesce(CAST(ep.value AS nvarchar(max)), N'')
		FROM sys.tables t
		LEFT JOIN sys.extended_properties ep
			ON ep.class = 1 AND ep.major_id = t.object_id AND ep.minor_id = 0 AND ep.name = N'MS_Description'
		WHERE SCHEMA_NAME(t.schema_id) IN ($schemas) AND t.is_ms_shipped = 0
		ORDER BY 2, 3`)
	if err != nil {
		return err
	}

	return each(rows, func() error {
		var (
			id         int64
			schemaName string
			t          = new(schema.Table)
		)

		if err := rows.Scan(&id, &schemaName, &t.Name, &t.Comment); err != nil {
			return err
		}

		if schemaName != r.current {
			t.Schema = schemaName
		}

		r.tables[id] = t
		r.order = append(r.order, t)

		return nil
	})
}

func (r *reader) readColumns(ctx context.Context) error {
	rows, err := r.query(ctx, `
		SELECT c.object_id, c.name, TYPE_NAME(c.user_type_id), c.max_length, c.precision, c.scale,
			c.is_nullable, c.is_identity, coalesce(c.collation_name, N''),
			CAST(DATABASEPROPERTYEX(DB_NAME(), 'Collation') AS nvarchar(128)),
			coalesce(cc.definition, N''), coalesce(dc.definition, N''),
			coalesce(CAST(ep.value AS nvarchar(max)), N'')
		FROM sys.columns c
		JOIN sys.tables t ON t.object_id = c.object_id
		LEFT JOIN sys.computed_columns cc ON cc.object_id = c.object_id AND cc.column_id = c.column_id
		LEFT JOIN sys.default_constraints dc
			ON dc.parent_object_id = c.object_id AND dc.parent_column_id = c.column_id
		LEFT JOIN sys.extended_properties ep
			ON ep.class = 1 AND ep.major_id = c.object_id AND ep.minor_id = c.column_id
			AND ep.name = N'MS_Description'
		WHERE SCHEMA_NAME(t.schema_id) IN ($schemas)
		ORDER BY c.object_id, c.column_id`)
	if err != nil {
		return err
	}

	return each(rows, func() error {
		var (
			id                                                   int64
			name, typ, collation, collationOfDatabase, generated string
			def, comment                                         string
			length                                               int64
			precision, scale                                     int64
			nullable, identity                                   bool
		)

		if err := rows.Scan(
			&id,
			&name,
			&typ,
			&length,
			&precision,
			&scale,
			&nullable,
			&identity,
			&collation,
			&collationOfDatabase,
			&generated,
			&def,
			&comment,
		); err != nil {
			return err
		}

		t := r.tables[id]
		if t == nil {
			return nil
		}

		c := &schema.Column{
			Name:     name,
			Type:     typeOf(typ, length, precision, scale),
			Nullable: nullable,
			Identity: identity,
			Comment:  comment,
		}

		if collation != collationOfDatabase {
			c.Collation = collation
		}

		if generated != "" {
			c.Generated = unconverted(generated, c.Type)
		} else {
			c.Default = unwrapped(def)
		}

		t.Columns = append(t.Columns, c)

		return nil
	})
}

// typeOf writes a column's type from the catalog's parts.
func typeOf(name string, length, precision, scale int64) string {
	sized := func(n int64) string {
		if n < 0 {
			return name + "(max)"
		}

		return name + "(" + strconv.FormatInt(n, 10) + ")"
	}

	switch name {
	case "nvarchar", "nchar":
		if length < 0 {
			return sized(-1)
		}

		return sized(length / 2)
	case "varchar", "char", "varbinary", "binary":
		return sized(length)
	case "decimal", "numeric":
		return fmt.Sprintf("%s(%d,%d)", name, precision, scale)
	case "datetime2", "time", "datetimeoffset":
		if scale != 7 {
			return fmt.Sprintf("%s(%d)", name, scale)
		}
	}

	return name
}

// unwrapped removes the parentheses SQL Server puts around a default it
// stores: (N'x') and ((0)).
func unwrapped(def string) string {
	for len(def) >= 2 && def[0] == '(' && def[len(def)-1] == ')' && balanced(def[1:len(def)-1]) {
		def = def[1 : len(def)-1]
	}

	return def
}

// balanced reports whether the parentheses in s close in order, outside
// strings and names.
func balanced(s string) bool {
	depth := 0

	for _, t := range tokens(s) {
		switch t.raw {
		case "(":
			depth++
		case ")":
			depth--

			if depth < 0 {
				return false
			}
		}
	}

	return depth == 0
}

// unconverted returns the expression of a computed column without the
// CONVERT to the column's type that its CAST is stored as.
func unconverted(expr, columnType string) string {
	inner := unwrapped(expr)

	list := tokens(inner)
	if len(list) < 6 || list[0].upper() != "CONVERT" || list[1].raw != "(" ||
		list[len(list)-1].raw != ")" {
		return expr
	}

	// CONVERT([type](n), expr[, style])
	body := inner[strings.Index(inner, "(")+1 : len(inner)-1]
	typePart, rest, ok := cutTopLevel(body)

	if !ok ||
		!strings.EqualFold(
			typeName(strings.NewReplacer("[", "", "]", "").Replace(typePart)),
			columnType,
		) {
		return expr
	}

	if value, style, ok := cutTopLevel(rest); ok && strings.TrimSpace(style) == "0" {
		rest = value
	}

	return unwrapped(strings.TrimSpace(rest))
}

// cutTopLevel cuts s at its first comma outside parentheses, strings and
// names.
func cutTopLevel(s string) (before, after string, found bool) {
	depth := 0

	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\'':
			i = skipQuoted(s, i, '\'') - 1
		case c == '[':
			i = skipQuoted(s, i, ']') - 1
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			return s[:i], s[i+1:], true
		}
	}

	return s, "", false
}

func (r *reader) readKeys(ctx context.Context) error {
	rows, err := r.query(ctx, `
		SELECT kc.parent_object_id, kc.name, kc.type, c.name
		FROM sys.key_constraints kc
		JOIN sys.tables t ON t.object_id = kc.parent_object_id
		JOIN sys.index_columns ic ON ic.object_id = kc.parent_object_id AND ic.index_id = kc.unique_index_id
		JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
		WHERE SCHEMA_NAME(t.schema_id) IN ($schemas)
		ORDER BY kc.parent_object_id, kc.name, ic.key_ordinal`)
	if err != nil {
		return err
	}

	return each(rows, func() error {
		var (
			id                 int64
			name, kind, column string
		)

		if err := rows.Scan(&id, &name, &kind, &column); err != nil {
			return err
		}

		t := r.tables[id]
		if t == nil {
			return nil
		}

		if strings.TrimSpace(kind) == "PK" {
			if t.PrimaryKey == nil {
				t.PrimaryKey = &schema.Key{Name: name}
			}

			t.PrimaryKey.Columns = append(t.PrimaryKey.Columns, column)

			return nil
		}

		if n := len(t.Uniques); n > 0 && t.Uniques[n-1].Name == name {
			t.Uniques[n-1].Columns = append(t.Uniques[n-1].Columns, column)
		} else {
			t.Uniques = append(t.Uniques, &schema.Key{Name: name, Columns: []string{column}})
		}

		return nil
	})
}

func (r *reader) readChecks(ctx context.Context) error {
	rows, err := r.query(ctx, `
		SELECT cc.parent_object_id, cc.name, cc.definition
		FROM sys.check_constraints cc
		JOIN sys.tables t ON t.object_id = cc.parent_object_id
		WHERE SCHEMA_NAME(t.schema_id) IN ($schemas)
		ORDER BY cc.parent_object_id, cc.name`)
	if err != nil {
		return err
	}

	return each(rows, func() error {
		var (
			id         int64
			name, expr string
		)

		if err := rows.Scan(&id, &name, &expr); err != nil {
			return err
		}

		if t := r.tables[id]; t != nil {
			t.Checks = append(t.Checks, &schema.Check{Name: name, Expr: unwrapped(expr)})
		}

		return nil
	})
}

func (r *reader) readForeignKeys(ctx context.Context) error {
	rows, err := r.query(ctx, `
		SELECT fk.parent_object_id, fk.name, SCHEMA_NAME(rt.schema_id), rt.name,
			fk.delete_referential_action_desc, fk.update_referential_action_desc, pc.name, rc.name
		FROM sys.foreign_keys fk
		JOIN sys.tables t ON t.object_id = fk.parent_object_id
		JOIN sys.tables rt ON rt.object_id = fk.referenced_object_id
		JOIN sys.foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
		JOIN sys.columns pc ON pc.object_id = fkc.parent_object_id AND pc.column_id = fkc.parent_column_id
		JOIN sys.columns rc ON rc.object_id = fkc.referenced_object_id AND rc.column_id = fkc.referenced_column_id
		WHERE SCHEMA_NAME(t.schema_id) IN ($schemas)
		ORDER BY fk.parent_object_id, fk.name, fkc.constraint_column_id`)
	if err != nil {
		return err
	}

	return each(rows, func() error {
		var (
			id                                                         int64
			name, refSchema, refTable, onDelete, onUpdate, local, refs string
		)

		if err := rows.Scan(
			&id,
			&name,
			&refSchema,
			&refTable,
			&onDelete,
			&onUpdate,
			&local,
			&refs,
		); err != nil {
			return err
		}

		t := r.tables[id]
		if t == nil {
			return nil
		}

		var key *schema.ForeignKey

		if n := len(t.ForeignKeys); n > 0 && t.ForeignKeys[n-1].Name == name {
			key = t.ForeignKeys[n-1]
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

			t.ForeignKeys = append(t.ForeignKeys, key)
		}

		key.Columns = append(key.Columns, local)
		key.RefColumns = append(key.RefColumns, refs)

		return nil
	})
}

// action is a foreign key's action as the schema writes it, from the catalog's
// NO_ACTION, CASCADE, SET_NULL and SET_DEFAULT.
func action(rule string) string {
	rule = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(rule), "_", " "))
	if rule == "NO ACTION" || rule == "RESTRICT" {
		return ""
	}

	return rule
}

func (r *reader) readIndexes(ctx context.Context) error {
	rows, err := r.query(ctx, `
		SELECT i.object_id, i.name, i.is_unique, coalesce(i.filter_definition, N''), c.name,
			ic.is_descending_key, ic.is_included_column
		FROM sys.indexes i
		JOIN sys.tables t ON t.object_id = i.object_id
		JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
		JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
		WHERE SCHEMA_NAME(t.schema_id) IN ($schemas) AND i.is_primary_key = 0
			AND i.is_unique_constraint = 0 AND i.type IN (1, 2) AND i.is_hypothetical = 0
		ORDER BY i.object_id, i.name, ic.is_included_column, ic.key_ordinal, ic.index_column_id`)
	if err != nil {
		return err
	}

	return each(rows, func() error {
		var (
			id                          int64
			name, where, column         string
			unique, descending, include bool
		)

		if err := rows.Scan(
			&id,
			&name,
			&unique,
			&where,
			&column,
			&descending,
			&include,
		); err != nil {
			return err
		}

		t := r.tables[id]
		if t == nil {
			return nil
		}

		var index *schema.Index

		if n := len(t.Indexes); n > 0 && t.Indexes[n-1].Name == name {
			index = t.Indexes[n-1]
		} else {
			index = &schema.Index{Name: name, Unique: unique, Where: unwrapped(where)}
			t.Indexes = append(t.Indexes, index)
		}

		if include {
			index.Include = append(index.Include, column)
		} else {
			index.Parts = append(index.Parts, schema.IndexPart{Column: column, Desc: descending})
		}

		return nil
	})
}

// readSequences reads the sequences of the default schema.
func (r *reader) readSequences(ctx context.Context) ([]*schema.Sequence, error) {
	rows, err := r.q.QueryContext(ctx, `
		SELECT name, CAST(start_value AS bigint), CAST(increment AS bigint)
		FROM sys.sequences WHERE schema_id = SCHEMA_ID()
		ORDER BY name`)
	if err != nil {
		return nil, err
	}

	var out []*schema.Sequence

	err = each(rows, func() error {
		q := new(schema.Sequence)
		if err := rows.Scan(&q.Name, &q.Start, &q.Increment); err != nil {
			return err
		}

		out = append(out, q)

		return nil
	})

	return out, err
}

// Canonical returns target as SQL Server stores it: SQL Server keeps what it is
// given, in its own spelling. Types are written as typeName writes them; an
// identity column and a primary key's cannot hold NULL; a bit's default is 1
// or 0; RESTRICT is NO ACTION; and indexes are built one way.
func (parts) Canonical(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
	target *schema.Schema,
) (*schema.Schema, error) {
	out := target.Clone()

	for _, t := range out.Tables {
		for _, c := range t.Columns {
			c.Type = typeName(c.Type)

			if c.Identity {
				c.Nullable = false
				c.Default = ""
			}

			if c.Generated != "" {
				c.Default = ""
			}

			if c.Type == "bit" {
				switch strings.ToLower(c.Default) {
				case "true":
					c.Default = "1"
				case "false":
					c.Default = "0"
				}
			}
		}

		if k := t.PrimaryKey; k != nil {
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

		for _, i := range t.Indexes {
			i.Concurrent = false

			if strings.EqualFold(i.Method, "btree") {
				i.Method = ""
			}
		}
	}

	return out, nil
}

// SameExpression compares two expressions as SQL Server reads them: names in
// any quotes and case, strings with or without N, numbers in any spelling, and
// parentheses and spaces, are the same. CURRENT_TIMESTAMP is GETDATE(), TRUE
// and FALSE are 1 and 0, and x IN (a, b) is the x = b OR x = a that SQL Server
// stores it as.
func (parts) SameExpression(d *schema.Dialect, a, b string) bool {
	return reduced(a) == reduced(b)
}

func reduced(expr string) string {
	var words []string

	for _, t := range tokens(expr) {
		switch t.kind {
		case word:
			w := strings.ToLower(t.raw)

			switch w {
			case "current_timestamp":
				w = "getdate"
			case "true":
				w = "1"
			case "false":
				w = "0"
			}

			words = append(words, w)
		case quoted:
			words = append(words, strings.ToLower(t.name()))
		case text:
			words = append(words, "'"+strings.ReplaceAll(t.value(), "'", "''")+"'")
		case number:
			if f, err := strconv.ParseFloat(t.raw, 64); err == nil {
				words = append(words, strconv.FormatFloat(f, 'g', -1, 64))
			} else {
				words = append(words, t.raw)
			}
		case symbol:
			if t.raw != "(" && t.raw != ")" {
				words = append(words, t.raw)
			}
		}
	}

	if set, ok := memberOf(words); ok {
		return set
	}

	return strings.Join(words, " ")
}

// memberOf writes x IN (a, b) and x = a OR x = b alike, as x in {a, b} with the
// values sorted, if words are either.
func memberOf(words []string) (string, bool) {
	if len(words) < 3 {
		return "", false
	}

	column := words[0]

	var values []string

	switch {
	case words[1] == "in":
		for i, w := range words[2:] {
			if i%2 == 1 {
				if w != "," {
					return "", false
				}

				continue
			}

			values = append(values, w)
		}
	case words[1] == "=":
		for i := 0; i < len(words); i += 4 {
			if i+2 >= len(words) || words[i] != column || words[i+1] != "=" {
				return "", false
			}

			values = append(values, words[i+2])

			if i+3 < len(words) && words[i+3] != "or" {
				return "", false
			}
		}
	default:
		return "", false
	}

	slices.Sort(values)

	return column + " in {" + strings.Join(values, ", ") + "}", true
}

// DefaultSchema returns the connection's default schema.
func (parts) DefaultSchema(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
) (string, error) {
	var name string

	err := queryRow(ctx, q, []any{&name}, "SELECT SCHEMA_NAME()")

	return name, err
}

// RelationColumns reads the columns of a table or view.
func (parts) RelationColumns(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	ref schema.Ref,
) ([]string, bool, error) {
	rows, err := q.QueryContext(
		ctx,
		"SELECT name FROM sys.columns WHERE object_id = OBJECT_ID(@p1) ORDER BY column_id",
		d.Table(ref),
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

// ExternalTypes returns nil: a column of an alias type reports the type's
// name, which a model gives with ColumnBuilder.Type.
func (parts) ExternalTypes(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	s *schema.Schema,
) ([]schema.ExternalType, error) {
	return nil, nil
}

// Summary reads the server's version, the database, its size, and each table's
// rows.
func (parts) Summary(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
) (*schema.Summary, error) {
	out := new(schema.Summary)

	var pages int64

	err := queryRow(
		ctx,
		q,
		[]any{&out.Version, &out.Name, &pages},
		`SELECT CAST(SERVERPROPERTY('ProductVersion') AS nvarchar(128)), DB_NAME(),
			(SELECT coalesce(sum(CAST(size AS bigint)), 0) FROM sys.database_files)`,
	)
	if err != nil {
		return nil, err
	}

	out.Size = sizeOf(pages * 8192)

	rows, err := q.QueryContext(ctx, `
		SELECT t.name, coalesce(sum(ps.row_count), 0), coalesce(sum(ps.used_page_count), 0)
		FROM sys.tables t
		LEFT JOIN sys.dm_db_partition_stats ps ON ps.object_id = t.object_id AND ps.index_id IN (0, 1)
		WHERE t.schema_id = SCHEMA_ID() AND t.is_ms_shipped = 0
		GROUP BY t.name
		ORDER BY t.name`)
	if err != nil {
		return nil, err
	}

	err = each(rows, func() error {
		var (
			t    schema.TableSummary
			used int64
		)

		if err := rows.Scan(&t.Name, &t.Rows, &used); err != nil {
			return err
		}

		t.Size = sizeOf(used * 8192)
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
