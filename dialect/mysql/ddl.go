package mysql

import (
	"fmt"
	"slices"
	"strings"

	"github.com/skudra-go/ant/schema"
)

// Local changes, which Prepare makes of the plan's where MySQL needs to know
// more than the change says.
type (
	// dropUnique drops a unique constraint, which is an index in MySQL.
	dropUnique struct{ schema.DropConstraint }
	// dropCheck drops a check constraint.
	dropCheck struct{ schema.DropConstraint }
	// renameUnique renames a unique constraint, as its index.
	renameUnique struct{ schema.RenameConstraint }
	// modifyColumn writes a column's whole definition again, which is how
	// MySQL changes its comment.
	modifyColumn struct {
		schema.SetColumnComment
		To *schema.Column
	}
	// dropKeyIndex drops the index MySQL made for a foreign key that no
	// index of the table could serve, which outlives the key.
	dropKeyIndex struct {
		schema.DropForeignKey
	}
	// setIdentity writes a column's whole definition again, to take
	// AUTO_INCREMENT off it or put it back: see keyed.
	setIdentity struct {
		Table schema.Ref
		To    *schema.Column
	}
	// addKeyed adds an AUTO_INCREMENT column and the primary key on it in one
	// statement, as neither can go first: see keyed.
	addKeyed struct {
		schema.AddColumn
		Key *schema.Key
	}
)

func (c setIdentity) String() string {
	return fmt.Sprintf("change whether %s.%s is numbered", c.Table, c.To.Name)
}
func (setIdentity) Warning() string { return "" }

// numbersToUUIDs returns the UPDATE that makes a UUID of each number in a column
// that changed from an integer to the char(36) of a UUID, with the number in its
// last digits. MySQL would keep the digits as text, which no UUID can be read from.
func numbersToUUIDs(d *schema.Dialect, c schema.AlterColumn) []string {
	from, _, _ := strings.Cut(strings.ToLower(c.From.Type), "(")
	number := "SIGNED"

	if whole, ok := strings.CutSuffix(from, " unsigned"); ok {
		from, number = whole, "UNSIGNED"
	}

	switch from {
	case "smallint", "int", "integer", "bigint":
	default:
		return nil
	}

	if !strings.EqualFold(c.To.Type, "char(36)") {
		return nil
	}

	name := d.Quote(c.To.Name)
	digits := "LPAD(HEX(CAST(" + name + " AS " + number + ")), 16, '0')"

	return []string{
		"UPDATE " + d.Table(c.Table) + " SET " + name +
			" = LOWER(CONCAT('00000000-0000-0000-', LEFT(" + digits + ", 4), '-', RIGHT(" + digits + ", 12)))",
	}
}

// Prepare says which kind of constraint a DropConstraint or RenameConstraint
// is about, as MySQL drops and renames each kind its own way; makes a column's
// comment a MODIFY COLUMN; renames a check or a foreign key by dropping and
// adding it; renames a column together with what reads it; and drops the index
// MySQL made for a foreign key it drops. The primary key is always named PRIMARY,
// so renaming it does nothing. It takes AUTO_INCREMENT off a column while the
// table has no key for it.
func (p parts) Prepare(d *schema.Dialect, plan *schema.Plan) ([]schema.Change, error) {
	from, to := plan.From(), plan.To()

	if err := p.keyLengths(plan.Changes, to); err != nil {
		return nil, err
	}

	replaced, err := p.renames(d, plan)
	if err != nil {
		return nil, err
	}

	out := make([]schema.Change, 0, len(plan.Changes))

	for i, c := range plan.Changes {
		if instead, ok := replaced[i]; ok {
			out = append(out, instead...)

			continue
		}

		switch c := c.(type) {
		case schema.DropConstraint:
			t := from.Table(c.Table)

			switch {
			case t != nil && slices.ContainsFunc(t.Uniques, func(k *schema.Key) bool {
				return k.Name == c.Name
			}):
				out = append(out, dropUnique{c})
			default:
				out = append(out, dropCheck{c})
			}
		case schema.RenameConstraint:
			t, after := from.Table(c.Table), to.Table(c.Table)

			switch {
			case t != nil && t.PrimaryKey != nil && t.PrimaryKey.Name == c.From:
				continue
			case t != nil && slices.ContainsFunc(t.Uniques, func(k *schema.Key) bool {
				return k.Name == c.From
			}):
				out = append(out, renameUnique{c})
			case t != nil && foreignKeyNamed(t, c.From) != nil:
				old, next := foreignKeyNamed(t, c.From), foreignKeyNamed(after, c.To)
				if next == nil {
					return nil, fmt.Errorf(
						"mysql: rename constraint %s: %s has no foreign key %s",
						c.From,
						c.Table,
						c.To,
					)
				}

				// MySQL made an index for the old key only when no index of
				// the table served it. That index goes when an index of the
				// table serves the new key, which then needs none of its own;
				// otherwise the new key uses the index MySQL made.
				drop := schema.DropForeignKey{Table: c.Table, Key: old}
				out = append(out, drop)

				if !served(t, old) && after != nil && served(after, next) {
					out = append(out, dropKeyIndex{drop})
				}

				out = append(out, schema.AddForeignKey{Table: c.Table, Key: next})
			default:
				check := checkNamed(after, c.To)
				if check == nil {
					return nil, fmt.Errorf(
						"mysql: rename constraint %s: %s has no check %s",
						c.From,
						c.Table,
						c.To,
					)
				}

				out = append(
					out,
					dropCheck{schema.DropConstraint{Table: c.Table, Name: c.From}},
					schema.AddCheck{Table: c.Table, Check: check},
				)
			}
		case schema.SetColumnComment:
			column := after(to, c.Table, c.Column)
			if column == nil {
				return nil, fmt.Errorf("mysql: comment on %s.%s: no such column", c.Table, c.Column)
			}

			out = append(out, modifyColumn{c, column})
		case schema.DropForeignKey:
			out = append(out, c)

			if t := from.Table(c.Table); t != nil && to.Table(c.Table) != nil && !served(t, c.Key) {
				out = append(out, dropKeyIndex{c})
			}
		case schema.CreateIndex:
			c.Index = plainIndex(c.Index)
			out = append(out, c)
		case schema.DropIndex:
			c.Index = plainIndex(c.Index)
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}

	return keyed(from, to, out), nil
}

// keyed makes the changes of a plan that replaces a primary key ones MySQL takes.
// It refuses an AUTO_INCREMENT column that no key begins with (error 1075), at
// every moment, so dropping such a column's key failed, and so did adding the
// column before its key (#463). The column loses AUTO_INCREMENT before its key
// goes and gets it back once the table has the new key, and a new column is added
// together with its key.
func keyed(from, to *schema.Schema, changes []schema.Change) []schema.Change {
	// The tables whose key changes, with the new key if there is one.
	keys := map[schema.Ref]*schema.Key{}

	for _, c := range changes {
		switch c := c.(type) {
		case schema.DropPrimaryKey:
			if _, seen := keys[c.Table]; !seen {
				keys[c.Table] = nil
			}
		case schema.AddPrimaryKey:
			keys[c.Table] = c.Key
		}
	}

	if len(keys) == 0 {
		return changes
	}

	begins := func(table schema.Ref, column string) bool {
		k := keys[table]

		return k != nil && k.Columns[0] == column
	}

	var out, last []schema.Change

	added := map[schema.Ref]schema.AddColumn{}

	for _, c := range changes {
		switch c := c.(type) {
		case schema.DropPrimaryKey:
			out = append(out, numbered(from.Table(c.Table), false)...)
			out = append(out, c)
		case schema.AlterColumn:
			if _, changes := keys[c.Table]; changes && c.To.Identity {
				c.From, c.To = unnumbered(c.From), unnumbered(c.To)

				if *c.From == *c.To {
					continue
				}
			}

			out = append(out, c)
		case schema.AddColumn:
			if c.Column.Identity && begins(c.Table, c.Column.Name) {
				added[c.Table] = c

				continue
			}

			out = append(out, c)
		case schema.AddPrimaryKey:
			if add, ok := added[c.Table]; ok {
				out = append(out, addKeyed{add, c.Key})

				continue
			}

			out = append(out, c)

			for _, again := range numbered(to.Table(c.Table), true) {
				if begins(c.Table, again.(setIdentity).To.Name) {
					out = append(out, again)
				} else {
					last = append(last, again) // another index, made later, is its key
				}
			}
		default:
			out = append(out, c)
		}
	}

	return append(out, last...)
}

// numbered returns the changes that put AUTO_INCREMENT on t's identity columns,
// or take it off them.
func numbered(t *schema.Table, on bool) []schema.Change {
	if t == nil {
		return nil
	}

	var out []schema.Change

	for _, c := range t.Columns {
		switch {
		case !c.Identity:
		case on:
			out = append(out, setIdentity{t.Ref(), c})
		default:
			out = append(out, setIdentity{t.Ref(), unnumbered(c)})
		}
	}

	return out
}

// unnumbered returns c without AUTO_INCREMENT, which implies NOT NULL.
func unnumbered(c *schema.Column) *schema.Column {
	if !c.Identity {
		return c
	}

	out := *c
	out.Identity, out.Nullable, out.Default = false, false, ""

	return &out
}

func checkNamed(t *schema.Table, name string) *schema.Check {
	if t == nil {
		return nil
	}

	for _, c := range t.Checks {
		if c.Name == name {
			return c
		}
	}

	return nil
}

func foreignKeyNamed(t *schema.Table, name string) *schema.ForeignKey {
	if t == nil {
		return nil
	}

	for _, k := range t.ForeignKeys {
		if k.Name == name {
			return k
		}
	}

	return nil
}

func after(s *schema.Schema, table schema.Ref, column string) *schema.Column {
	if t := s.Table(table); t != nil {
		return t.Column(column)
	}

	return nil
}

// plainIndex returns i without Concurrent: MySQL builds an index without
// blocking writes when it can, and in no other way.
func plainIndex(i *schema.Index) *schema.Index {
	if !i.Concurrent {
		return i
	}

	out := *i
	out.Concurrent = false

	return &out
}

// served reports whether an index of t, a unique key or its primary key begins
// with a foreign key's columns, which MySQL then uses for it rather than make
// one of its own.
func served(t *schema.Table, k *schema.ForeignKey) bool {
	starts := func(columns []string) bool {
		return len(columns) >= len(k.Columns) && slices.Equal(columns[:len(k.Columns)], k.Columns)
	}

	if t.PrimaryKey != nil && starts(t.PrimaryKey.Columns) {
		return true
	}

	for _, u := range t.Uniques {
		if starts(u.Columns) {
			return true
		}
	}

	for _, i := range t.Indexes {
		var columns []string

		for _, p := range i.Parts {
			if p.Column == "" {
				break
			}

			columns = append(columns, p.Column)
		}

		if starts(columns) {
			return true
		}
	}

	return false
}

// Statements returns the SQL for one change.
func (p parts) Statements(d *schema.Dialect, change schema.Change) ([]string, error) {
	alter := func(ref schema.Ref, rest string) []string {
		return []string{"ALTER TABLE " + d.Table(ref) + " " + rest}
	}

	switch c := change.(type) {
	case schema.CreateSchema:
		return []string{"CREATE SCHEMA IF NOT EXISTS " + d.Quote(c.Name)}, nil
	case schema.CreateTable:
		out, err := p.createTable(d, c.Table, c.IfMissing)
		if err != nil {
			return nil, err
		}

		return []string{out}, nil
	case schema.DropTable:
		out := "DROP TABLE "

		if c.IfExists {
			out += "IF EXISTS "
		}

		return []string{out + d.Table(c.Table)}, nil
	case schema.RenameTable:
		return []string{
			"RENAME TABLE " + d.Table(
				c.Table,
			) + " TO " + d.Table(
				schema.Ref{Schema: c.Table.Schema, Name: c.To},
			),
		}, nil
	case schema.MoveTable:
		name := c.To
		if name == "" {
			name = c.Table.Name
		}

		return []string{
			"RENAME TABLE " + d.Table(
				c.Table,
			) + " TO " + d.Table(
				schema.Ref{Schema: c.Schema, Name: name},
			),
		}, nil
	case schema.AddColumn:
		if c.References != nil || c.DeferNotNull {
			// Added NULL, for the rows to be filled, then made NOT NULL: see
			// the change. A unique column whose zero default would duplicate
			// every existing row takes the same shape (#304).
			open := *c.Column
			open.Nullable = true

			return append(
				alter(c.Table, "ADD COLUMN "+p.column(d, &open)),
				alter(c.Table, "MODIFY COLUMN "+p.column(d, c.Column))...,
			), nil
		}

		if c.Backfill == "" {
			return alter(c.Table, "ADD COLUMN "+p.column(d, c.Column)), nil
		}

		// The default fills existing rows, then goes, so the column ends up as
		// the model declares it.
		filled := *c.Column
		filled.Default = c.Backfill

		return append(
			alter(c.Table, "ADD COLUMN "+p.column(d, &filled)),
			alter(c.Table, "ALTER COLUMN "+d.Quote(c.Column.Name)+" DROP DEFAULT")...,
		), nil
	case schema.DropColumn:
		return alter(c.Table, "DROP COLUMN "+d.Quote(c.Column.Name)), nil
	case schema.RenameColumn:
		return alter(c.Table, "RENAME COLUMN "+d.Quote(c.From)+" TO "+d.Quote(c.To)), nil
	case renameRead:
		return p.renameColumns(d, c)
	case schema.AlterColumn:
		modify := alter(c.Table, "MODIFY COLUMN "+p.column(d, c.To))
		uuids := numbersToUUIDs(d, c)

		if c.Fill == "" {
			return append(modify, uuids...), nil
		}

		fill := d.FillNull(c.Table, c.To.Name, defaultValue(c.To.Type, c.Fill))

		if c.From.Type == c.To.Type && c.From.Generated == "" {
			return append([]string{fill}, modify...), nil
		}

		// The default is of the new type, and a generated column takes no
		// value, so the column changes first and refuses NULL last.
		open := *c.To
		open.Nullable = true

		return slices.Concat(
			alter(c.Table, "MODIFY COLUMN "+p.column(d, &open)),
			uuids,
			[]string{fill},
			modify,
		), nil
	case setIdentity:
		return alter(c.Table, "MODIFY COLUMN "+p.column(d, c.To)), nil
	case addKeyed:
		return alter(
			c.Table,
			"ADD COLUMN "+p.column(d, c.Column)+", ADD PRIMARY KEY ("+d.List(c.Key.Columns)+")",
		), nil
	case modifyColumn:
		return alter(c.Table, "MODIFY COLUMN "+p.column(d, c.To)), nil
	case schema.AddPrimaryKey:
		return alter(c.Table, "ADD PRIMARY KEY ("+d.List(c.Key.Columns)+")"), nil
	case schema.DropPrimaryKey:
		return alter(c.Table, "DROP PRIMARY KEY"), nil
	case schema.AddUnique:
		return alter(c.Table, "ADD "+unique(d, c.Key)), nil
	case schema.AddCheck:
		return alter(c.Table, "ADD "+check(d, c.Check)), nil
	case dropUnique:
		return alter(c.Table, "DROP INDEX "+d.Quote(c.Name)), nil
	case dropCheck:
		if p.maria {
			return alter(c.Table, "DROP CONSTRAINT "+d.Quote(c.Name)), nil
		}

		return alter(c.Table, "DROP CHECK "+d.Quote(c.Name)), nil
	case schema.DropConstraint:
		return alter(c.Table, "DROP CONSTRAINT "+d.Quote(c.Name)), nil
	case renameUnique:
		return alter(c.Table, "RENAME INDEX "+d.Quote(c.From)+" TO "+d.Quote(c.To)), nil
	case schema.RenameConstraint:
		return nil, fmt.Errorf(
			"mysql: rename constraint %s on %s: write the plan with schema.Script",
			c.From,
			c.Table,
		)
	case schema.CreateIndex:
		out, err := p.createIndex(d, c.Table, c.Index)
		if err != nil {
			return nil, err
		}

		return []string{out}, nil
	case schema.DropIndex:
		return []string{"DROP INDEX " + d.Quote(c.Index.Name) + " ON " + d.Table(c.Table)}, nil
	case schema.RenameIndex:
		return alter(c.Table, "RENAME INDEX "+d.Quote(c.From)+" TO "+d.Quote(c.To)), nil
	case schema.AddForeignKey:
		return alter(c.Table, "ADD "+foreignKey(d, c.Key)), nil
	case schema.DropForeignKey:
		return alter(c.Table, "DROP FOREIGN KEY "+d.Quote(c.Key.Name)), nil
	case dropKeyIndex:
		return []string{"DROP INDEX " + d.Quote(c.Key.Name) + " ON " + d.Table(c.Table)}, nil
	case schema.SetTableComment:
		return alter(c.Table, "COMMENT = "+literal(c.Comment)), nil
	case schema.SetColumnComment:
		return nil, fmt.Errorf(
			"mysql: comment on %s.%s: write the plan with schema.Script",
			c.Table,
			c.Column,
		)
	case schema.RemoveEnumValue, schema.ReorderEnum:
		return nil, nil // only a warning
	case schema.Repartition:
		return nil, p.unsupported(
			"partitions that ant makes, so table " + c.Table.String() + " cannot be partitioned",
		)
	case schema.CreateEnum, schema.AddEnumValue, schema.RenameEnumValue, schema.RebuildEnum,
		schema.DropEnum:
		return nil, p.unsupported("enum types: an enum is the column type ENUM")
	case schema.CreateSequence, schema.AlterSequence, schema.DropSequence:
		return nil, p.unsupported("sequences")
	}

	return nil, fmt.Errorf("mysql: no SQL for change %T", change)
}

// textual reports a type whose default MySQL takes only as an expression, in
// parentheses.
func textual(columnType string) bool {
	base, _, _ := strings.Cut(typeName(columnType), "(")

	switch base {
	case "tinytext", "text", "mediumtext", "longtext", "tinyblob", "blob", "mediumblob", "longblob",
		"json", "geometry", "point", "linestring", "polygon":
		return true
	}

	return false
}

// constant reports a default that is a literal, which MySQL takes as it is,
// or CURRENT_TIMESTAMP, which it takes on a datetime. Any other expression
// goes in parentheses.
func constant(def string) bool {
	list := tokens(def, true)

	if len(list) == 2 && (list[0].raw == "-" || list[0].raw == "+") {
		list = list[1:]
	}

	if len(list) == 1 {
		switch list[0].kind {
		case text, number:
			return true
		case word:
			switch list[0].upper() {
			case "NULL", "TRUE", "FALSE", "CURRENT_TIMESTAMP", "NOW":
				return true
			}
		}
	}

	// CURRENT_TIMESTAMP(6), NOW(6)
	if len(list) == 4 && list[1].raw == "(" && list[3].raw == ")" {
		switch list[0].upper() {
		case "CURRENT_TIMESTAMP", "NOW", "LOCALTIMESTAMP":
			return true
		}
	}

	return false
}

// MySQL requires a timestamp default to match the column's fractional
// precision. MariaDB supplies that precision when it reads the column back.
func timestampDefault(columnType, def string) string {
	switch strings.ToUpper(strings.TrimSpace(def)) {
	case "CURRENT_TIMESTAMP", "NOW":
		base, rest, _ := strings.Cut(typeName(columnType), "(")
		precision, ok := strings.CutSuffix(rest, ")")

		if ok && (base == "datetime" || base == "timestamp") {
			return "CURRENT_TIMESTAMP(" + precision + ")"
		}
	}

	return def
}

func defaultValue(columnType, def string) string {
	def = timestampDefault(columnType, def)

	wrapped := strings.HasPrefix(def, "(") && strings.HasSuffix(def, ")")

	if !wrapped && (textual(columnType) || !constant(def)) {
		return "(" + def + ")"
	}

	return def
}

// column writes a column's definition. MariaDB takes neither NULL nor NOT
// NULL on a generated column, and lets it hold NULL.
func (p parts) column(d *schema.Dialect, c *schema.Column) string {
	var b strings.Builder
	b.WriteString(d.Quote(c.Name))
	b.WriteString(" ")
	b.WriteString(c.Type)

	if c.Collation != "" {
		b.WriteString(" COLLATE ")
		b.WriteString(c.Collation)
	}

	if c.Generated != "" {
		b.WriteString(" GENERATED ALWAYS AS (")
		b.WriteString(c.Generated)
		b.WriteString(") STORED")
	}

	switch {
	case c.Generated != "" && p.maria:
	case c.Nullable && !c.Identity:
		b.WriteString(" NULL")
	default:
		b.WriteString(" NOT NULL")
	}

	if c.Identity {
		b.WriteString(" AUTO_INCREMENT")
	} else if c.Default != "" && c.Generated == "" {
		b.WriteString(" DEFAULT ")
		b.WriteString(defaultValue(c.Type, c.Default))
	}

	if c.Comment != "" {
		b.WriteString(" COMMENT ")
		b.WriteString(literal(c.Comment))
	}

	return b.String()
}

func unique(d *schema.Dialect, k *schema.Key) string {
	return fmt.Sprintf(
		"CONSTRAINT %s UNIQUE KEY %s (%s)",
		d.Quote(k.Name),
		d.Quote(k.Name),
		d.List(k.Columns),
	)
}

func check(d *schema.Dialect, c *schema.Check) string {
	return fmt.Sprintf("CONSTRAINT %s CHECK (%s)", d.Quote(c.Name), c.Expr)
}

func foreignKey(d *schema.Dialect, k *schema.ForeignKey) string {
	out := fmt.Sprintf(
		"CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s)",
		d.Quote(k.Name),
		d.List(k.Columns),
		d.Table(schema.Ref{Schema: k.RefSchema, Name: k.RefTable}),
		d.List(k.RefColumns),
	)

	if k.OnDelete != "" {
		out += " ON DELETE " + k.OnDelete
	}

	if k.OnUpdate != "" {
		out += " ON UPDATE " + k.OnUpdate
	}

	return out
}

func (p parts) createTable(d *schema.Dialect, t *schema.Table, ifMissing bool) (string, error) {
	if t.Partition != nil {
		return "", p.unsupported(
			"partitions that ant makes, so table " + t.Name + " cannot be partitioned",
		)
	}

	var lines []string

	for _, c := range t.Columns {
		lines = append(lines, p.column(d, c))
	}

	if k := t.PrimaryKey; k != nil {
		lines = append(lines, "PRIMARY KEY ("+d.List(k.Columns)+")")
	}

	for _, k := range t.Uniques {
		lines = append(lines, unique(d, k))
	}

	for _, c := range t.Checks {
		lines = append(lines, check(d, c))
	}

	create := "CREATE TABLE "

	if ifMissing {
		create += "IF NOT EXISTS "
	}

	out := create + d.Table(t.Ref()) + " (\n    " + strings.Join(lines, ",\n    ") + "\n)"

	if t.Comment != "" {
		out += " COMMENT = " + literal(t.Comment)
	}

	return out, nil
}

func (p parts) createIndex(d *schema.Dialect, ref schema.Ref, i *schema.Index) (string, error) {
	name, columns, err := p.index(d, i)
	if err != nil {
		return "", err
	}

	return "CREATE " + name + " ON " + d.Table(ref) + " " + columns, nil
}

// index writes an index in two parts, between which CREATE INDEX names the
// table: its kind and name, and what it is on.
func (p parts) index(d *schema.Dialect, i *schema.Index) (name, columns string, err error) {
	switch {
	case i.Where != "":
		return "", "", p.unsupported(
			"partial indexes, so index " + i.Name + " cannot have WHERE " + i.Where,
		)
	case len(i.Include) > 0:
		return "", "", p.unsupported("INCLUDE columns, so index " + i.Name + " cannot have them")
	}

	method := strings.ToUpper(i.Method)
	if method != "" && method != "BTREE" && method != "HASH" {
		return "", "", p.unsupported(
			"index method " + i.Method + ", so index " + i.Name + " cannot use it",
		)
	}

	list := make([]string, len(i.Parts))

	for n, part := range i.Parts {
		if part.Nulls != "" {
			return "", "", p.unsupported(
				"NULLS FIRST or LAST in an index, so index " + i.Name + " cannot have it",
			)
		}

		list[n] = d.Quote(part.Column)

		if part.Expr != "" {
			if p.maria {
				return "", "", p.unsupported(
					"indexes on expressions, so index " + i.Name + " cannot be on " + part.Expr,
				)
			}

			list[n] = "(" + part.Expr + ")"
		}

		if part.Desc {
			list[n] += " DESC"
		}
	}

	name = "INDEX " + d.Quote(i.Name)

	if i.Unique {
		name = "UNIQUE " + name
	}

	if method != "" {
		name += " USING " + method
	}

	return name, "(" + strings.Join(list, ", ") + ")", nil
}

// Guarded is an error: MySQL runs IF only in a stored routine.
func (p parts) Guarded(d *schema.Dialect, condition string, scripts ...string) (string, error) {
	return "", p.unsupported(
		"IF outside a stored routine, so a script that runs each migration only once cannot be written: run migrate up",
	)
}
