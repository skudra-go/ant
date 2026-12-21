package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/skudra-go/ant/schema"
)

// Inspect reads the tables of the main database. SQLite migrations use only
// the default schema. Constraint names, checks, collations, defaults and
// generated expressions are read from the CREATE TABLE statement SQLite keeps,
// and a constraint with no name gets the name ant would give it.
func (parts) Inspect(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	schemas []string,
) (*schema.Schema, error) {
	for _, name := range schemas {
		if name != "" {
			return nil, unsupported("schemas, so schema " + name + " cannot be read")
		}
	}

	objects, err := listObjects(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("sqlite: inspect: %w", err)
	}

	out := &schema.Schema{Format: schema.Format, Dialect: d.Name}
	tables := map[string]*schema.Table{}

	for _, o := range objects {
		if o.kind != "table" || o.name == lockTable {
			continue
		}

		t, err := readTable(ctx, d, q, o)
		if err != nil {
			return nil, fmt.Errorf("sqlite: inspect table %s: %w", o.name, err)
		}

		named(d, t)

		tables[strings.ToLower(o.name)] = t
		out.Tables = append(out.Tables, t)
	}

	// An index SQLite makes for a key has no statement: those are the keys.
	for _, o := range objects {
		if o.kind != "index" || o.sql == "" {
			continue
		}

		t := tables[strings.ToLower(o.table)]
		if t == nil {
			continue
		}

		parsed := parseIndex(o.sql)
		index := &schema.Index{Name: o.name, Unique: parsed.unique, Where: parsed.where}

		for _, p := range parsed.parts {
			index.Parts = append(
				index.Parts,
				schema.IndexPart{Column: p.column, Expr: p.expr, Desc: p.desc},
			)
		}

		t.Indexes = append(t.Indexes, index)
	}

	out.Sort()

	return out, nil
}

// readTable reads a table from its columns' pragma and its statement.
func readTable(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	o object,
) (*schema.Table, error) {
	parsed := parseTable(o.sql)
	t := &schema.Table{Name: o.name}

	rows, err := q.QueryContext(
		ctx,
		`SELECT name, type, "notnull", pk FROM pragma_table_xinfo(?, 'main') WHERE hidden <> 1 ORDER BY cid`,
		o.name,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var key []string

	keyAt := map[int]string{}

	for rows.Next() {
		var (
			c       schema.Column
			notNull bool
			pk      int
		)

		if err := rows.Scan(&c.Name, &c.Type, &notNull, &pk); err != nil {
			return nil, err
		}

		c.Type = strings.ToLower(c.Type)
		c.Nullable = !notNull

		if p := parsed.column(c.Name); p != nil {
			c.Default = p.def
			c.Generated = p.generated
			c.Identity = p.identity
			c.Collation = strings.ToUpper(p.collation)
		}

		// The rowid takes no NULL, whether or not its column says NOT NULL.
		if c.Identity {
			c.Nullable = false
		}

		if pk > 0 {
			keyAt[pk] = c.Name
		}

		t.Columns = append(t.Columns, &c)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := 1; i <= len(keyAt); i++ {
		key = append(key, keyAt[i])
	}

	if len(key) == 1 {
		if c := t.Column(key[0]); c != nil && c.Nullable && c.Type == "integer" {
			// An inline INTEGER PRIMARY KEY DESC has a primary key index of its own.
			indexed, err := hasPrimaryKeyIndex(ctx, d, q, t.Name)
			if err != nil {
				return nil, err
			}

			c.Nullable = indexed
		}
	}

	if len(key) > 0 {
		name := ""

		if parsed.primaryKey != nil {
			name = parsed.primaryKey.name
		}

		t.PrimaryKey = &schema.Key{
			Name:    orName(name, schema.PrimaryKeyName(d, t.Name)),
			Columns: key,
		}
	}

	for _, k := range parsed.uniques {
		t.Uniques = append(t.Uniques, &schema.Key{
			Name:    orName(k.name, schema.UniqueName(d, t.Name, k.columns...)),
			Columns: k.columns,
		})
	}

	for i, c := range parsed.checks {
		t.Checks = append(t.Checks, &schema.Check{
			Name: orName(c.name, schema.CheckName(d, t.Name)+strconv.Itoa(i+1)),
			Expr: c.expr,
		})
	}

	for _, k := range parsed.keys {
		refColumns := k.refColumns
		if len(refColumns) == 0 {
			// A key that names no columns points at the parent's primary key.
			if refColumns, err = primaryKey(ctx, q, k.refTable); err != nil {
				return nil, err
			}
		}

		t.ForeignKeys = append(t.ForeignKeys, &schema.ForeignKey{
			Name:       orName(k.name, schema.ForeignKeyName(d, t.Name, k.columns...)),
			Columns:    k.columns,
			RefTable:   k.refTable,
			RefColumns: refColumns,
			OnDelete:   k.onDelete,
			OnUpdate:   k.onUpdate,
		})
	}

	return t, nil
}

func orName(name, otherwise string) string {
	if name != "" {
		return name
	}

	return otherwise
}

func hasPrimaryKeyIndex(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	table string,
) (bool, error) {
	// A table named pragma_index_list can shadow the table-valued function.
	rows, err := q.QueryContext(ctx, "PRAGMA main.index_list("+d.Quote(table)+")")
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			seq, unique, partial int
			name, origin         string
		)

		if err := rows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			return false, err
		}

		if origin == "pk" {
			return true, rows.Close()
		}
	}

	return false, rows.Err()
}

// primaryKey reads a table's primary key columns, in order.
func primaryKey(ctx context.Context, q schema.Querier, table string) ([]string, error) {
	rows, err := q.QueryContext(
		ctx,
		"SELECT name FROM pragma_table_info(?, 'main') WHERE pk > 0 ORDER BY pk",
		table,
	)
	if err != nil {
		return nil, err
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

// Canonical returns target as SQLite keeps it: SQLite stores each statement as
// it was written, so only what it does not keep differs. Comments are left
// out, as SQLite has none, and types and collations are in one case, as SQLite
// reads them in any.
func (parts) Canonical(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
	target *schema.Schema,
) (*schema.Schema, error) {
	out := target.Clone()

	for _, t := range out.Tables {
		t.Comment = ""

		for _, c := range t.Columns {
			c.Comment = ""
			c.Type = strings.ToLower(c.Type)
			c.Collation = strings.ToUpper(c.Collation)

			// The rowid of an identity takes no NULL, whatever it says.
			if c.Identity {
				c.Nullable = false
			}

			k := t.PrimaryKey
			if !c.Nullable || c.Type != "integer" || k == nil || len(k.Columns) != 1 ||
				k.Columns[0] != c.Name {
				continue
			}

			// table_xinfo also reads views, which may refer to missing tables.
			// Check separately since a table can shadow the pragma function.
			var tableExists bool

			err := conn.QueryRowContext(
				ctx,
				"SELECT EXISTS (SELECT 1 FROM main.sqlite_master WHERE type = 'table' AND name = ? COLLATE NOCASE)",
				t.Name,
			).Scan(&tableExists)
			if err != nil {
				return nil, err
			}

			if !tableExists {
				continue
			}

			// An older snapshot can mark a rowid key as nullable. Only check a
			// key that exists already, so a new table keeps its CREATE statement.
			var live bool

			err = conn.QueryRowContext(
				ctx,
				"SELECT EXISTS (SELECT 1 FROM pragma_table_xinfo(?, 'main') WHERE pk = 1 AND name = ?)",
				t.Name,
				c.Name,
			).Scan(&live)
			if err != nil {
				return nil, err
			}

			if live {
				c.Nullable, err = hasPrimaryKeyIndex(ctx, d, conn, t.Name)
				if err != nil {
					return nil, err
				}
			}
		}

		for _, i := range t.Indexes {
			i.Concurrent = false
		}

		named(d, t)
	}

	return out, nil
}

// named gives the constraints of t the names ant gives them by default, and
// numbers its checks, in the order of what they say: the models list them by
// name, which a column rename changes, and the database as they were made. SQLite uses a constraint's name nowhere but in
// the message of a failed CHECK, cannot rename one but by rebuilding its table,
// and keeps no name for a constraint written without one. So the inspector
// compares constraints by what they are, and a table renamed by a migration,
// whose constraints keep the names it was made with, is no drift.
func named(d *schema.Dialect, t *schema.Table) {
	if t.PrimaryKey != nil {
		t.PrimaryKey.Name = schema.PrimaryKeyName(d, t.Name)
	}

	for _, k := range t.Uniques {
		k.Name = schema.UniqueName(d, t.Name, k.Columns...)
	}

	for _, k := range t.ForeignKeys {
		k.Name = schema.ForeignKeyName(d, t.Name, k.Columns...)
	}

	slices.SortStableFunc(t.Checks, func(a, b *schema.Check) int {
		return strings.Compare(reduced(a.Expr), reduced(b.Expr))
	})

	for i, c := range t.Checks {
		c.Name = schema.CheckName(d, t.Name) + strconv.Itoa(i+1)
	}
}

// SameExpression compares two expressions with their names unquoted, outside
// strings, and with case, spaces and parentheses not counted.
func (parts) SameExpression(d *schema.Dialect, a, b string) bool {
	return reduced(a) == reduced(b)
}

func reduced(expr string) string {
	var out strings.Builder

	for _, t := range tokens(expr) {
		switch t.kind {
		case text, number:
			out.WriteString(t.raw)
		case quoted:
			out.WriteString(strings.ToLower(t.name()))
		case symbol:
			if t.raw != "(" && t.raw != ")" {
				out.WriteString(t.raw)
			}
		default:
			out.WriteString(strings.ToLower(t.raw))
		}

		out.WriteByte(' ')
	}

	return out.String()
}

// DefaultSchema is "": SQLite has no schemas.
func (parts) DefaultSchema(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
) (string, error) {
	return "", nil
}

// RelationColumns reads the columns of a table or view.
func (parts) RelationColumns(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	ref schema.Ref,
) ([]string, bool, error) {
	if ref.Schema != "" {
		return nil, false, unsupported("schemas, so " + ref.String() + " cannot be read")
	}

	rows, err := q.QueryContext(
		ctx,
		"SELECT name FROM pragma_table_xinfo(?, 'main') WHERE hidden <> 1 ORDER BY cid",
		ref.Name,
	)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	var out []string

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, false, err
		}

		out = append(out, name)
	}

	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	return out, len(out) > 0, nil
}

// ExternalTypes returns nil: SQLite takes any type name.
func (parts) ExternalTypes(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	s *schema.Schema,
) ([]schema.ExternalType, error) {
	return nil, nil
}

// Summary reads SQLite's version, the file, its size, and each table's rows,
// counted.
func (parts) Summary(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
) (*schema.Summary, error) {
	out := new(schema.Summary)

	var size int64

	err := queryRow(
		ctx,
		q,
		[]any{&out.Version, &size},
		"SELECT sqlite_version(), (SELECT page_count FROM pragma_page_count()) * (SELECT page_size FROM pragma_page_size())",
	)
	if err != nil {
		return nil, err
	}

	out.Size = bytes(size)

	if out.Name, err = (parts{}).Database(ctx, d, q); err != nil {
		return nil, err
	}

	objects, err := listObjects(ctx, q)
	if err != nil {
		return nil, err
	}

	for _, o := range objects {
		if o.kind != "table" || o.name == lockTable {
			continue
		}

		summary := schema.TableSummary{Name: o.name}

		if err := queryRow(
			ctx,
			q,
			[]any{&summary.Rows},
			"SELECT count(*) FROM "+d.Quote(o.name),
		); err != nil {
			return nil, err
		}

		out.Tables = append(out.Tables, summary)
	}

	return out, nil
}

// bytes writes a size as pg_size_pretty does.
func bytes(n int64) string {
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
