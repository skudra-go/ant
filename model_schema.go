package ant

import (
	"cmp"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/liveschema"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
	"github.com/skudra-go/ant/schema"
)

// modelTable is implemented by every Table instantiation.
type modelTable interface {
	tableModel() *meta.Model
}

func (t *Table[T]) tableModel() *meta.Model { return configure[T]() }

func init() { meta.OfContext = models }

// SchemaOf returns the schema DB's models describe: its Table fields, and models
// reached through their relations. It needs no connection. Views and models
// excluded from migrations have no table in the result. Options are those the
// application gives Open: WithNaming and WithConvention name the models,
// WithMigrations gives the migration support that writes their column types,
// and a program that needs their schema before it opens a context, such as the
// migrate commands, passes them here.
func SchemaOf[DB any](d dialect.Dialect, options ...Option) (*schema.Schema, error) {
	if err := checkContext[DB](); err != nil {
		return nil, err
	}

	ddl, err := MigrationsOf(d, options...)
	if err != nil {
		return nil, err
	}

	return buildSchema(ddl, new(DB))
}

// TableOf returns the database schema and table of model T, as configured.
func TableOf[T any]() (schemaName, table string, err error) {
	model := configure[T]()

	return model.Table.Schema, model.Table.Name, model.Err()
}

// models returns the models of a context struct, followed by those its relations
// reach, each configured.
func models(db any) ([]*meta.Model, error) {
	var out []*meta.Model

	add := func(m *meta.Model) error {
		if slices.Contains(out, m) {
			return nil
		}

		configureModel(m)
		out = append(out, m)

		return m.Err()
	}

	err := eachTable(db, func(table any) error {
		return add(table.(modelTable).tableModel())
	})
	if err != nil {
		return nil, err
	}

	for i := 0; i < len(out); i++ {
		for _, r := range out[i].Relations {
			if err := add(meta.OfType(r.Target)); err != nil {
				return nil, err
			}
		}
	}

	return out, sameTable(out)
}

// checkModels returns every checked model of a context struct and every model
// its relations reach. It resolves each relation, so that a model ant can't use
// fails when the context opens rather than on first use, as the docs promise.
// A relation that found no foreign key, or a join table with no name, passed
// Open and failed the first request that touched it (#203). It reports every
// problem it finds, not only the first, so a large model set is fixed in one go.
func checkModels(db any, d dialect.Dialect) ([]*meta.Model, pivotModels, error) {
	var (
		seen     []*meta.Model
		problems []error
	)

	add := func(m *meta.Model) {
		if slices.Contains(seen, m) {
			return
		}

		configureModel(m)
		seen = append(seen, m)

		if err := m.Err(); err != nil {
			problems = append(problems, err)
		}
	}

	if err := eachTable(db, func(table any) error {
		add(table.(modelTable).tableModel())

		return nil
	}); err != nil {
		problems = append(problems, err)
	}

	tables := slices.Clone(seen)

	for i := 0; i < len(seen); i++ {
		if seen[i].Err() != nil {
			continue
		}

		for _, r := range seen[i].Relations {
			if p := r.Pivot; p != nil && p.Middle != nil {
				add(p.Middle)
			}

			target := meta.OfType(r.Target)
			add(target)

			if target.Err() != nil {
				continue
			}

			if _, err := linkFor(r); err != nil {
				problems = append(problems, err)

				continue
			}

			if err := checkScope(r); err != nil {
				problems = append(problems, err)
			}
		}
	}

	if err := sameTable(tables); err != nil {
		problems = append(problems, err)
	}

	for _, m := range seen {
		if m.Err() == nil {
			problems = append(problems, plainValues(m, d), misread(m))
		} else if err := fromProto(m); err != nil {
			problems = append(problems, err)
		}
	}

	if err := errors.Join(problems...); err != nil {
		return nil, nil, err
	}

	shareKeys(seen)

	pivots, err := filteredPivotModels(seen)

	return seen, pivots, err
}

// shareKeys records which generated keys are also the foreign key to a parent, for
// zeroKey to refuse a row without one. A relation without a constraint says nothing
// of whose the key is, and one side without it is enough, as in merge. Neither does a
// key that refers to its own table.
func shareKeys(models []*meta.Model) {
	parents := map[*meta.Field]*meta.ParentKey{}

	for _, m := range models {
		for _, r := range m.Relations {
			link, err := r.Link()
			if err != nil || r.Pivot != nil || r.MorphField != nil {
				continue
			}

			child, key := link.Target, link.Foreign
			parent := &meta.ParentKey{Model: m, Field: link.Local}

			if link.BelongsTo {
				child, key = m, link.Local
				parent = &meta.ParentKey{Model: link.Target, Field: link.Foreign}
			}

			if !key.Primary || !key.Generated {
				continue
			}

			if r.NoForeignKey || parent.Model.ReadOnly || shareTable(child, parent.Model) {
				parent = nil
			}

			if known, ok := parents[key]; !ok || known != nil {
				parents[key] = parent
			}
		}
	}

	for key, parent := range parents {
		if parent != nil {
			key.Parent.Store(parent)
		}
	}
}

// checkScope builds what the conditions of r's Where left for later, and refuses
// one that leads back to itself, which has no SQL.
func checkScope(r *meta.Relation) error {
	var follow func(d *qb.Deferred, path []*qb.Deferred) error

	follow = func(d *qb.Deferred, path []*qb.Deferred) error {
		if slices.Contains(path, d.Origin()) {
			if d.Origin() != path[0] {
				return fmt.Errorf(
					"%w: the Where of %s.%s reads a relation whose own Where leads back to itself, so it never ends: leave the condition out of that one, and put it in the query",
					ErrBadSchema,
					r.Owner.Type.Name(),
					r.Name,
				)
			}

			return fmt.Errorf(
				"%w: the Where of %s.%s reads a relation that leads back to %[2]s.%[3]s, so it never ends: leave the condition out of one of them, and put it in the query",
				ErrBadSchema,
				r.Owner.Type.Name(),
				r.Name,
			)
		}

		stmt, err := d.Build()
		if err != nil {
			return fmt.Errorf("the Where of %s.%s: %w", r.Owner.Type.Name(), r.Name, err)
		}

		path = append(slices.Clip(path), d.Origin())

		for _, next := range qb.DeferredIn([]qb.Cond{qb.Exists{Select: stmt}}) {
			if err := follow(next, path); err != nil {
				return err
			}
		}

		return nil
	}

	for _, d := range qb.DeferredIn(r.Scope) {
		if err := follow(d, nil); err != nil {
			return err
		}
	}

	return nil
}

// plainValues refuses the fields of m that database/sql can't write or read, on
// a dialect whose driver converts nothing more, so that the mistake shows at
// Open with the field named, not at the first write with the driver's message,
// which names none (#300). A field only read needs only to be read, and one only
// written, to be written. pgx converts the rest, but not an sql.Null of a slice
// or a map.
func plainValues(m *meta.Model, d dialect.Dialect) error {
	if d == nil {
		return nil
	}

	if !dialect.SyntaxOf(d).PlainValues {
		return nullLists(m, d)
	}

	var problems []error

	for _, f := range m.Fields {
		writes, reads := f.Plain()
		writes = writes || m.ReadOnly || f.Computed || f.ReadOnly
		reads = reads || f.WriteOnly

		var cannot string

		switch {
		case !writes && !reads:
			cannot = "write or read"
		case !writes:
			cannot = "write"
		case !reads:
			cannot = "read"
		default:
			continue
		}

		problems = append(problems, fmt.Errorf(
			"%w: %s.%s has Go type %s, which the %s driver can't %s: implement "+
				"driver.Valuer and sql.Scanner on it, store it as JSON with ant.JSON[%s], "+
				"or leave it out with ant:\"-\"",
			ErrNoColumnType,
			m.Type.Name(),
			f.Name,
			f.Type,
			d.Name(),
			cannot,
			f.Type,
		))
	}

	return errors.Join(problems...)
}

// nullLists refuses the fields of m that are an sql.Null of a slice or a map.
func nullLists(m *meta.Model, d dialect.Dialect) error {
	var problems []error

	for _, f := range m.Fields {
		if !f.NullList() {
			continue
		}

		list, _ := columnValue(f.Type)

		problems = append(problems, fmt.Errorf(
			"%w: %s.%s has Go type %s, which the %s driver can't write or read: "+
				"declare it %s, whose nil is NULL",
			ErrNoColumnType,
			m.Type.Name(),
			f.Name,
			f.Type,
			d.Name(),
			list,
		))
	}

	return errors.Join(problems...)
}

var (
	tableType   = reflect.TypeFor[tableBinder]()
	contextType = reflect.TypeFor[Context]()
	handleType  = reflect.TypeFor[Handle]()
)

// eachTable calls visit with a pointer to each Table field of the context struct
// db points at, including those in its embedded and nested structs, which
// group a domain's tables. A Table that ant cannot reach, in an unexported
// field, is an error: it would be left unbound, and fail on first use.
func eachTable(db any, visit func(table any) error) error {
	return walkTables(reflect.ValueOf(db).Elem(), "", true, visit)
}

func walkTables(v reflect.Value, path string, reachable bool, visit func(any) error) error {
	for i := range v.NumField() {
		field, f := v.Type().Field(i), v.Field(i)
		name := path + field.Name

		switch {
		case field.Type.Kind() == reflect.Pointer && field.Type.Implements(tableType):
			return fmt.Errorf(
				"%w: table %s is a pointer, %s, which ant does not bind: declare it as %s",
				ErrBadSchema,
				name,
				field.Type,
				field.Type.Elem(),
			)
		case reflect.PointerTo(field.Type).Implements(tableType):
			if !reachable || !field.IsExported() {
				return fmt.Errorf(
					"%w: table %s is unexported, so ant cannot bind it",
					ErrBadSchema,
					name,
				)
			}

			if tag, ok := field.Tag.Lookup("ant"); ok {
				return fmt.Errorf(
					"%w: table %s has the tag ant:%q, and a table takes none: "+
						"name it in the model's Configure, as b.Table(\"...\")",
					ErrBadSchema,
					name,
					tag,
				)
			}

			if err := visit(f.Addr().Interface()); err != nil {
				return err
			}
		case field.Type.Kind() == reflect.Struct && field.Type != contextType:
			err := walkTables(f, name+".", reachable && field.IsExported(), visit)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// checkContext reports what keeps ant from using DB as a context: a type that
// does not embed Context, and a Context or a group of tables behind a pointer.
// ant makes a new DB for each session and transaction, in which nothing fills
// such a pointer. Using it panicked, and SchemaOf left its tables out, so the next
// migration dropped them (#692).
func checkContext[DB any]() error {
	if _, ok := any(new(DB)).(Handle); !ok {
		return noContext[DB]()
	}

	t := reflect.TypeFor[DB]()

	if err := contextBehind(t); err != nil {
		return err
	}

	return tablesBehind(t, "")
}

// contextBehind reports a t whose Context sits behind an embedded pointer or
// interface. It looks where Go does, one level of embedding after the other, since
// the Context closest to t is the one t uses.
func contextBehind(t reflect.Type) error {
	type part struct {
		t    reflect.Type
		past error
	}

	seen := map[reflect.Type]bool{}

	for level := []part{{t: t}}; len(level) > 0; {
		var next []part

		for _, p := range level {
			if seen[p.t] {
				continue
			}

			seen[p.t] = true

			for f := range p.t.Fields() {
				if !f.Anonymous {
					continue
				}

				in := part{f.Type, p.past}

				switch f.Type.Kind() {
				case reflect.Pointer:
					in.t = f.Type.Elem()

					if in.past == nil {
						in.past = fmt.Errorf(
							"%w: %s embeds %s, a pointer that nothing fills: embed %s",
							ErrNoContext,
							p.t,
							f.Type,
							in.t,
						)
					}
				case reflect.Interface:
					if f.Type.Implements(handleType) {
						return cmp.Or(in.past, fmt.Errorf(
							"%w: %s embeds %s, an interface that nothing fills: embed ant.Context",
							ErrNoContext,
							p.t,
							f.Type,
						))
					}
				}

				switch {
				case in.t == contextType:
					return in.past
				case in.t.Kind() == reflect.Struct:
					next = append(next, in)
				}
			}
		}

		level = next
	}

	return nil
}

// tablesBehind reports a field of t, or of the structs it holds, that points to a
// struct with tables in it. A pointer to another context is left alone: its tables
// are bound where that one was opened.
func tablesBehind(t reflect.Type, path string) error {
	for f := range t.Fields() {
		name := path + f.Name

		switch {
		case f.Type == contextType,
			f.Type.Implements(tableType), // refused by walkTables
			reflect.PointerTo(f.Type).Implements(tableType):
		case f.Type.Kind() == reflect.Struct:
			if err := tablesBehind(f.Type, name+"."); err != nil {
				return err
			}
		case f.Type.Kind() == reflect.Pointer && f.Type.Elem().Kind() == reflect.Struct:
			if table := tableIn(f.Type.Elem(), map[reflect.Type]bool{}); table != "" {
				return fmt.Errorf(
					"%w: %s is a pointer, %s, so ant does not bind the table %s.%s: declare it as %s",
					ErrBadSchema,
					name,
					f.Type,
					name,
					table,
					f.Type.Elem(),
				)
			}
		}
	}

	return nil
}

// tableIn returns the path of the first Table in t, in the structs it holds, or in
// those it embeds by pointer, and "" for a t with none or with a Context.
func tableIn(t reflect.Type, seen map[reflect.Type]bool) string {
	if seen[t] || reflect.PointerTo(t).Implements(handleType) {
		return ""
	}

	seen[t] = true

	for f := range t.Fields() {
		if reflect.PointerTo(f.Type).Implements(tableType) {
			return f.Name
		}

		in := f.Type
		if f.Anonymous && in.Kind() == reflect.Pointer {
			in = in.Elem()
		}

		if in.Kind() != reflect.Struct {
			continue
		}

		if table := tableIn(in, seen); table != "" {
			return f.Name + "." + table
		}
	}

	return ""
}

// sameTable refuses two models that reach one table by convention alone, as two
// types of the same name in different packages do: each would read the other's
// rows. A table shared on purpose is named with b.Table, or split by
// b.Discriminator.
func sameTable(list []*meta.Model) error {
	seen := map[[2]string]*meta.Model{}

	for _, m := range list {
		if m.Named {
			continue
		}

		at := [2]string{m.Table.Schema, m.Table.Name}

		other, ok := seen[at]
		if !ok {
			seen[at] = m

			continue
		}

		if other == m || other.Discriminator != nil && m.Discriminator != nil {
			continue
		}

		return fmt.Errorf(
			"ant: models %s and %s both map to table %q by convention: "+
				"name one of the tables with b.Table, or share the table with b.Discriminator",
			other.Type,
			m.Type,
			m.Table.Name,
		)
	}

	return nil
}

// schemaBuilder turns configured models into a schema.
type schemaBuilder struct {
	d     *schema.Dialect
	out   *schema.Schema
	owner map[*meta.Model]*schema.Table
	keys  map[string]*foreignKey
}

// foreignKey is a foreign key seen from either side of a relation.
type foreignKey struct {
	child, parent *meta.Model
	column, ref   *meta.Field
	name          string
	onDelete      meta.Action
	onUpdate      meta.Action
	skip, noIndex bool
}

func buildSchema(d *schema.Dialect, db any) (*schema.Schema, error) {
	if err := d.Need("a schema from the models", schema.PartNames, schema.PartTypes); err != nil {
		return nil, err
	}

	list, err := models(db)
	if err != nil {
		return nil, err
	}

	b := &schemaBuilder{
		d:     d,
		out:   &schema.Schema{Format: schema.Format, Dialect: d.Name},
		owner: map[*meta.Model]*schema.Table{},
		keys:  map[string]*foreignKey{},
	}

	for _, m := range list {
		switch {
		case m.Unmanaged:
			b.out.Unmanaged = append(
				b.out.Unmanaged,
				schema.Ref{Schema: m.Table.Schema, Name: m.Table.Name},
			)
		case m.ReadOnly:
			b.view(m)
		default:
			if err := b.table(m); err != nil {
				return nil, err
			}
		}
	}

	for _, m := range list {
		if err := b.relations(m); err != nil {
			return nil, err
		}
	}

	if err := b.foreignKeys(); err != nil {
		return nil, err
	}

	if err := b.constraints(list); err != nil {
		return nil, err
	}

	if err := distinctNames(b.out); err != nil {
		return nil, err
	}

	for _, t := range b.out.Tables {
		if t.Schema != "" {
			b.out.Schemas = append(b.out.Schemas, t.Schema)
		}
	}

	b.out.Sort()

	return b.out, nil
}

// view records the columns a read-only model reads from its view, which drift
// checks are there (#232). Two models may read one view.
func (b *schemaBuilder) view(m *meta.Model) {
	ref := schema.Ref{Schema: m.Table.Schema, Name: m.Table.Name}
	i := slices.IndexFunc(b.out.Views, func(v *schema.View) bool { return v.Ref() == ref })

	if i < 0 {
		i = len(b.out.Views)
		b.out.Views = append(b.out.Views, &schema.View{Schema: ref.Schema, Name: ref.Name})
	}

	v := b.out.Views[i]

	for _, f := range m.Stored() {
		if !slices.Contains(v.Columns, f.Column) {
			v.Columns = append(v.Columns, f.Column)
		}
	}
}

func (b *schemaBuilder) table(m *meta.Model) error {
	t := &schema.Table{
		Schema:    m.Table.Schema,
		Name:      m.Table.Name,
		Comment:   m.Comment,
		Partition: partitionOf(m),
	}

	for _, f := range m.Fields {
		if f.Computed {
			continue // filled by queries, with no column behind it
		}

		c, err := b.column(m, f)
		if err != nil {
			return err
		}

		t.Columns = append(t.Columns, c)

		if e := f.Storage.Enum; e != nil {
			held := b.d.Types.Enum(b.d, f.Column, &schema.Enum{Name: e.Name, Values: e.Values})

			if held.Named && b.out.Enum(e.Name) == nil {
				b.out.Enums = append(b.out.Enums, &schema.Enum{Name: e.Name, Values: e.Values})
			}

			// A database with no enum type checks the values instead, when the
			// column holds the enum rather than a type a model gave it.
			if held.Check != "" && f.Storage.Type == e.Name {
				t.Checks = append(t.Checks, &schema.Check{
					Name: schema.CheckName(b.d, t.Name, f.Column),
					Expr: held.Check,
				})
			}
		}

		if q := f.Storage.Sequence; q != nil && b.out.Sequence(q.Name) == nil {
			b.out.Sequences = append(
				b.out.Sequences,
				&schema.Sequence{Name: q.Name, Start: q.Start, Increment: q.Increment},
			)
		}

		if f.Unique {
			name := f.Storage.UniqueName
			if name == "" {
				name = schema.UniqueName(b.d, t.Name, f.Column)
			}

			t.Uniques = append(t.Uniques, &schema.Key{Name: name, Columns: []string{f.Column}})
		}
	}

	if len(m.Keys) > 0 {
		key := &schema.Key{Name: m.KeyName}
		if key.Name == "" {
			key.Name = schema.PrimaryKeyName(b.d, t.Name)
		}

		for _, f := range m.Keys {
			key.Columns = append(key.Columns, f.Column)
		}

		t.PrimaryKey = key
	}

	for _, check := range m.Checks {
		t.Checks = append(t.Checks, &schema.Check{Name: check.Name, Expr: check.Expr})
	}

	for _, index := range m.Indexes {
		converted, err := b.index(t, index)
		if err != nil {
			return err
		}

		t.Indexes = append(t.Indexes, converted)
	}

	if existing := b.out.Table(t.Ref()); existing != nil {
		b.owner[m] = existing

		return b.mergeTable(existing, t)
	}

	b.owner[m] = t
	b.out.Tables = append(b.out.Tables, t)

	return nil
}

func partitionOf(m *meta.Model) *schema.Partition {
	p := m.Partition
	if p == nil {
		return nil
	}

	out := &schema.Partition{Method: p.Method}

	for _, f := range p.Columns {
		out.Columns = append(out.Columns, f.Column)
	}

	return out
}

// mergeTable combines models on one table, which is how table splitting and
// single-table inheritance look to a database. A row of one model has nothing for
// a column only another declares, so such a column allows NULL.
func (b *schemaBuilder) mergeTable(into, t *schema.Table) error {
	for _, c := range t.Columns {
		existing := into.Column(c.Name)
		if existing == nil {
			c.Nullable = true
			into.Columns = append(into.Columns, c)

			continue
		}

		if existing.Type != c.Type {
			return fmt.Errorf(
				"%w: models on %s disagree about column %s: %s and %s",
				ErrBadSchema,
				into.Name,
				c.Name,
				existing.Type,
				c.Type,
			)
		}
	}

	for _, c := range into.Columns {
		if t.Column(c.Name) == nil {
			c.Nullable = true
		}
	}

	for _, k := range t.Uniques {
		if !slices.ContainsFunc(
			into.Uniques,
			func(o *schema.Key) bool { return o.Name == k.Name },
		) {
			into.Uniques = append(into.Uniques, k)
		}
	}

	for _, c := range t.Checks {
		if !slices.ContainsFunc(
			into.Checks,
			func(o *schema.Check) bool { return o.Name == c.Name },
		) {
			into.Checks = append(into.Checks, c)
		}
	}

	for _, i := range t.Indexes {
		if !slices.ContainsFunc(
			into.Indexes,
			func(o *schema.Index) bool { return o.Name == i.Name },
		) {
			into.Indexes = append(into.Indexes, i)
		}
	}

	if into.PrimaryKey == nil {
		into.PrimaryKey = t.PrimaryKey
	}

	return nil
}

func (b *schemaBuilder) index(t *schema.Table, index *meta.Index) (*schema.Index, error) {
	out := &schema.Index{
		Name:       index.Name,
		Unique:     index.Unique,
		Method:     index.Method,
		Where:      index.Where,
		Concurrent: index.Concurrent,
	}

	if len(index.Parts) == 0 {
		return nil, fmt.Errorf("%w: index on %s has no columns", ErrBadSchema, t.Name)
	}

	var names []string

	for _, part := range index.Parts {
		nulls := ""

		if part.NullsFirst != nil {
			nulls = schema.NullsOrder(part.Desc, *part.NullsFirst)
		}

		if part.Field != nil {
			out.Parts = append(
				out.Parts,
				schema.IndexPart{Column: part.Field.Column, Desc: part.Desc, Nulls: nulls},
			)

			names = append(names, part.Field.Column)

			continue
		}

		out.Parts = append(
			out.Parts,
			schema.IndexPart{Expr: part.Expr, Desc: part.Desc, Nulls: nulls},
		)
	}

	for _, f := range index.Include {
		out.Include = append(out.Include, f.Column)
	}

	switch {
	case out.Name != "":
	case len(names) < len(index.Parts):
		return nil, fmt.Errorf(
			"%w: index on the expression %q of %s needs a name: add .Name(...)",
			ErrBadSchema,
			index.Parts[0].Expr,
			t.Name,
		)
	default:
		out.Name = schema.IndexName(b.d, t.Name, names...)
	}

	return out, nil
}

// column declares one field. Whether it can hold NULL follows the Go type, so a
// model says it in one place.
func (b *schemaBuilder) column(m *meta.Model, f *meta.Field) (*schema.Column, error) {
	valueType, _ := columnValue(f.Type)

	storage := f.Storage

	c := &schema.Column{
		Name:      f.Column,
		Type:      storage.Type,
		Nullable:  canBeNull(f),
		Default:   storage.Default,
		Identity:  f.Generated,
		Generated: storage.Generated,
		Collation: storage.Collation,
		Comment:   storage.Comment,
	}

	label := m.Type.Name() + "." + f.Name

	if q := storage.Sequence; q != nil {
		next, err := b.d.Types.NextValue(b.d, q.Name)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrBadSchema, label, err)
		}

		c.Default = next
	}

	if e := storage.Enum; e != nil && c.Type == e.Name {
		c.Type = enumType(b.d, valueType, f)
	}

	if c.Type == "" {
		c.Type = b.columnType(generatedKey(f, valueType), storage)
	}

	switch {
	case c.Type == "":
		return nil, fmt.Errorf(
			"%w: %s has Go type %s: set it with b.Column(&...).Type(...), or implement schema.Typed",
			ErrNoColumnType,
			label,
			f.Type,
		)
	case f.Default && c.Default == "" && !f.Generated:
		return nil, fmt.Errorf(
			`%w: %s is ant:"default" but says nothing about the default: use ant:"default=expr" or b.Column(&...).Default(expr)`,
			ErrBadSchema,
			label,
		)
	}

	c.Fill = zeroFill(b.d, valueType, c.Type)

	// Where a check keeps the enum's values, the empty text the column type gives
	// breaks it, so old rows take the first value, as an enum type's do.
	if e := storage.Enum; e != nil && len(e.Values) > 0 && storage.Type == e.Name &&
		b.d.Types.Enum(b.d, f.Column, &schema.Enum{Name: e.Name, Values: e.Values}).Check != "" {
		c.Fill = b.d.Literal(e.Values[0])
	}

	return c, nil
}

// zeroFill returns the literal a new NOT NULL column of Go type t fills existing
// rows with, where the zero of its column type is empty text that t can't read:
// JSON stored as text reads ” as a broken document, and a UUID in char(36)
// as a broken UUID, so every old row failed to load (#471). It gives the text
// t's own zero value writes, such as null or the zero UUID, or "" to keep the
// column type's zero.
func zeroFill(d *schema.Dialect, t reflect.Type, columnType string) string {
	switch d.Types.Zero(d, columnType) {
	case "''", "N''":
	default:
		return ""
	}

	valuer, ok := reflect.New(t).Elem().Interface().(driver.Valuer)
	if !ok {
		return ""
	}

	value, err := valuer.Value()
	if err != nil {
		return ""
	}

	var text string

	switch v := value.(type) {
	case string:
		text = v
	case []byte:
		text = string(v)
	}

	if text == "" {
		return ""
	}

	return d.Types.Literal(d, text)
}

// generatedKey returns the type a key the database generates is stored as. An
// identity is a smallint, integer or bigint, and counts up from 1, so a uint64
// key of one is bigint, which holds every value it gives, where any other
// uint64 is numeric(20,0) (decision 138).
func generatedKey(f *meta.Field, t reflect.Type) reflect.Type {
	if f.Generated && t.Kind() == reflect.Uint64 {
		return reflect.TypeFor[int64]()
	}

	return t
}

func (b *schemaBuilder) columnType(t reflect.Type, s meta.Storage) string {
	return columnTypeFor(b.d, t, s)
}

// columnTypeFor returns the database type of a field, or "" if there is no
// obvious one.
func columnTypeFor(d *schema.Dialect, t reflect.Type, s meta.Storage) string {
	if s.Type != "" {
		return s.Type
	}

	if typed, ok := reflect.New(t).Interface().(schema.Typed); ok {
		return typed.ColumnType(d.Name)
	}

	out, _ := d.Types.ColumnType(d, t, schema.Facets{
		Length:    s.Length,
		Fixed:     s.Fixed,
		Precision: s.Precision,
		Scale:     s.Scale,
	})

	return out
}

// enumType returns the type of a column that holds an enum, or an array of the
// enum where the field's Go type would be an array without it.
func enumType(d *schema.Dialect, t reflect.Type, f *meta.Field) string {
	e := f.Storage.Enum
	held := d.Types.Enum(d, f.Column, &schema.Enum{Name: e.Name, Values: e.Values}).Type

	plain := f.Storage
	plain.Type, plain.Enum = "", nil

	if strings.HasSuffix(columnTypeFor(d, t, plain), "[]") {
		return held + "[]"
	}

	return held
}

var nullWrappers = map[reflect.Type]reflect.Type{
	reflect.TypeFor[sql.NullString]():  reflect.TypeFor[string](),
	reflect.TypeFor[sql.NullInt64]():   reflect.TypeFor[int64](),
	reflect.TypeFor[sql.NullInt32]():   reflect.TypeFor[int32](),
	reflect.TypeFor[sql.NullInt16]():   reflect.TypeFor[int16](),
	reflect.TypeFor[sql.NullByte]():    reflect.TypeFor[byte](),
	reflect.TypeFor[sql.NullFloat64](): reflect.TypeFor[float64](),
	reflect.TypeFor[sql.NullBool]():    reflect.TypeFor[bool](),
	reflect.TypeFor[sql.NullTime]():    reflect.TypeFor[time.Time](),
	reflect.TypeFor[DeletedAt]():       reflect.TypeFor[time.Time](),
	// The zero address and prefix are no address, which pgx writes as NULL and
	// reads NULL as.
	reflect.TypeFor[netip.Addr]():   reflect.TypeFor[netip.Addr](),
	reflect.TypeFor[netip.Prefix](): reflect.TypeFor[netip.Prefix](),
}

// canBeNull reports whether a field's column can hold NULL: its Go type can,
// unless Nullable or NotNull says otherwise, and a primary key never does.
func canBeNull(f *meta.Field) bool {
	_, nullable := columnValue(f.Type)

	if f.Storage.Nullable != nil {
		nullable = *f.Storage.Nullable
	}

	return nullable && !f.Primary
}

// columnValue returns the type a field stores, and whether it can hold NULL.
func columnValue(t reflect.Type) (reflect.Type, bool) {
	nullable := false

	for t.Kind() == reflect.Pointer {
		t, nullable = t.Elem(), true
	}

	if inner, ok := nullWrappers[t]; ok {
		return inner, true
	}

	if t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null[") {
		field, _ := t.FieldByName("V")

		return field.Type, true
	}

	// The nullable types of the libraries whose plain types have a column. They
	// are told by name, as ant imports neither.
	switch t.PkgPath() + "." + t.Name() {
	case "github.com/google/uuid.NullUUID", "github.com/gofrs/uuid.NullUUID",
		"github.com/gofrs/uuid/v5.NullUUID":
		if field, ok := t.FieldByName("UUID"); ok {
			return field.Type, true
		}
	case "github.com/shopspring/decimal.NullDecimal":
		if field, ok := t.FieldByName("Decimal"); ok {
			return field.Type, true
		}
	}

	if t.Kind() == reflect.Slice || t.Kind() == reflect.Map {
		nullable = true // a nil slice is written as NULL
	}

	return t, nullable
}

// cascades reports whether a sets rows of a child table on the parent's change,
// rather than refusing it or leaving the child alone.
func cascades(a meta.Action) bool {
	return a == Cascade || a == SetNull
}

// shareTable reports whether two models are of one table, as a model and itself
// are, and the kinds that share a table.
func shareTable(a, b *meta.Model) bool {
	return a.Table.Schema == b.Table.Schema && a.Table.Name == b.Table.Name
}

// selfAction refuses a key from t to itself that writes the rows it refers from,
// on SQL Server, which fails its CREATE TABLE with error 1785 (#465).
func (b *schemaBuilder) selfAction(
	t *schema.Table,
	onDelete, onUpdate meta.Action,
	columns ...string,
) error {
	if b.d.Name != "sqlserver" || !cascades(onDelete) && !cascades(onUpdate) {
		return nil
	}

	return fmt.Errorf(
		"%w: %s.%s refers to its own table with an ON DELETE or ON UPDATE action of CASCADE or SET NULL, which SQL Server refuses: use NoAction, and clear the children in code or with a trigger",
		ErrBadSchema,
		t.Name,
		strings.Join(columns, ", "),
	)
}

func actionSQL(a meta.Action) string {
	switch a {
	case Cascade:
		return "CASCADE"
	case SetNull:
		return "SET NULL"
	case Restrict:
		return "RESTRICT"
	}

	return ""
}

func (b *schemaBuilder) relations(m *meta.Model) error {
	if m.ReadOnly {
		return nil
	}

	for _, r := range m.Relations {
		link, err := r.Link()
		if err != nil {
			return err
		}

		if r.Pivot != nil {
			if r.Pivot.ReadOnly {
				continue
			}

			if err := b.pivot(m, r, link); err != nil {
				return err
			}

			continue
		}

		child, column, parent, ref := link.Target, link.Foreign, m, link.Local

		if link.BelongsTo {
			child, column, parent, ref = m, link.Local, link.Target, link.Foreign
		}

		if b.owner[child] == nil || parent.ReadOnly {
			continue // a view, or a table that belongs to something else
		}

		if err := b.merge(child, column, parent, ref, r); err != nil {
			return err
		}

		if r.MorphField != nil {
			b.keys[keyID(child, column)].skip = true // it can point at several tables
		}
	}

	return nil
}

// merge records a foreign key. User.Posts and Post.User are one key, so
// configuration from either side counts, and they must agree.
func (b *schemaBuilder) merge(
	child *meta.Model,
	column *meta.Field,
	parent *meta.Model,
	ref *meta.Field,
	r *meta.Relation,
) error {
	id := keyID(child, column)

	key := b.keys[id]
	if key == nil {
		key = &foreignKey{
			child:  child,
			parent: parent,
			column: column,
			ref:    ref,
		}
		b.keys[id] = key
	}

	if r.MorphField != nil {
		return nil // a morph key has a parent per target, and no constraint
	}

	if key.parent != parent || key.ref != ref {
		return fmt.Errorf(
			"%w: %s.%s refers to both %s.%s and %s.%s",
			ErrBadSchema,
			child.Table.Name,
			column.Column,
			key.parent.Table.Name,
			key.ref.Column,
			parent.Table.Name,
			ref.Column,
		)
	}

	for _, pair := range []struct {
		into *meta.Action
		from meta.Action
	}{{&key.onDelete, r.OnDelete}, {&key.onUpdate, r.OnUpdate}} {
		if *pair.into != 0 && pair.from != 0 && *pair.into != pair.from {
			return fmt.Errorf(
				"%w: the two sides of %s.%s set different actions",
				ErrBadSchema,
				child.Table.Name,
				column.Column,
			)
		}

		if pair.from != 0 {
			*pair.into = pair.from
		}
	}

	key.skip = key.skip || r.NoForeignKey

	key.noIndex = key.noIndex || r.NoIndex

	if r.ConstraintName != "" {
		key.name = r.ConstraintName
	}

	return nil
}

// foreignKeys adds the merged keys, in a stable order, each with an index unless
// one already covers it. PostgreSQL does not index foreign keys by itself, and a
// delete on the parent then scans the child table.
func (b *schemaBuilder) foreignKeys() error {
	ids := make([]string, 0, len(b.keys))

	for id := range b.keys {
		ids = append(ids, id)
	}

	slices.Sort(ids)

	for _, id := range ids {
		key := b.keys[id]
		if key.skip {
			continue
		}

		t := b.owner[key.child]
		column := t.Column(key.column.Column)

		parent := b.owner[key.parent]
		if parent != nil && !isUnique(parent, key.ref.Column) {
			return fmt.Errorf(
				`%w: %s.%s refers to %s.%s, which is not unique: add ant:"unique" to it`,
				ErrBadSchema,
				t.Name,
				column.Name,
				parent.Name,
				key.ref.Column,
			)
		}

		if key.onDelete == SetNull && !column.Nullable {
			return fmt.Errorf(
				"%w: %s.%s is set to NULL on delete, but cannot hold NULL: make the field a pointer",
				ErrBadSchema,
				t.Name,
				column.Name,
			)
		}

		if shareTable(key.child, key.parent) {
			if err := b.selfAction(t, key.onDelete, key.onUpdate, column.Name); err != nil {
				return err
			}
		} else if key.column.Primary {
			// The key is the parent's, so there is none for the database to make.
			column.Identity = false
		}

		typeAsTarget(column, key.column, key.ref, parent)

		name := key.name
		if name == "" {
			name = schema.ForeignKeyName(b.d, t.Name, column.Name)
		}

		t.ForeignKeys = append(t.ForeignKeys, &schema.ForeignKey{
			Name:       name,
			Columns:    []string{column.Name},
			RefSchema:  key.parent.Table.Schema,
			RefTable:   key.parent.Table.Name,
			RefColumns: []string{key.ref.Column},
			OnDelete:   actionSQL(key.onDelete),
			OnUpdate:   actionSQL(key.onUpdate),
		})

		if !key.noIndex && !leads(t, column.Name) {
			t.Indexes = append(t.Indexes, &schema.Index{
				Name:  schema.IndexName(b.d, t.Name, column.Name),
				Parts: []schema.IndexPart{{Column: column.Name}},
			})
		}
	}

	return nil
}

func keyID(child *meta.Model, column *meta.Field) string {
	return child.Table.Schema + "." + child.Table.Name + "." + column.Column
}

// constraints adds foreign keys declared on their own, with their indexes.
func (b *schemaBuilder) constraints(models []*meta.Model) error {
	for _, m := range models {
		t := b.owner[m]
		if t == nil {
			continue
		}

		for _, key := range m.Constraints {
			if key.Target == nil || len(key.Refs) != len(key.Columns) || len(key.Columns) == 0 {
				return fmt.Errorf(
					"%w: a foreign key on %s needs as many References as columns",
					ErrBadSchema,
					t.Name,
				)
			}

			columns := make([]string, len(key.Columns))
			parts := make([]schema.IndexPart, len(key.Columns))

			refs := make([]string, len(key.Refs))

			for i := range key.Columns {
				columns[i], refs[i] = key.Columns[i].Column, key.Refs[i].Column
				parts[i] = schema.IndexPart{Column: columns[i]}

				if column := t.Column(columns[i]); column != nil {
					typeAsTarget(column, key.Columns[i], key.Refs[i], b.owner[key.Target])
				}
			}

			if shareTable(key.Target, m) {
				if err := b.selfAction(t, key.OnDelete, key.OnUpdate, columns...); err != nil {
					return err
				}
			}

			name := key.Name
			if name == "" {
				name = schema.ForeignKeyName(b.d, t.Name, columns...)
			}

			t.ForeignKeys = append(t.ForeignKeys, &schema.ForeignKey{
				Name:       name,
				Columns:    columns,
				RefSchema:  key.Target.Table.Schema,
				RefTable:   key.Target.Table.Name,
				RefColumns: refs,
				OnDelete:   actionSQL(key.OnDelete),
				OnUpdate:   actionSQL(key.OnUpdate),
			})

			if !key.NoIndex && !leads(t, columns[0]) {
				t.Indexes = append(
					t.Indexes,
					&schema.Index{Name: schema.IndexName(b.d, t.Name, columns...), Parts: parts},
				)
			}
		}
	}

	return nil
}

// distinctNames refuses two tables, keys or indexes of one schema with one name,
// which PostgreSQL keeps in one namespace. The default names join columns with
// underscores, so an index on a_b and one on (a, b) both became t_a_b_idx, and
// the second CREATE INDEX failed when the migration ran, after check had passed
// (#112). Naming one with .Name(...) settles it.
func distinctNames(s *schema.Schema) error {
	owners := map[[2]string]string{}

	claim := func(schemaName, name, what string) error {
		at := [2]string{schemaName, name}
		if other, ok := owners[at]; ok {
			return fmt.Errorf(
				"%w: %s and %s are both named %s: name one of them with .Name(...)",
				ErrBadSchema,
				other,
				what,
				name,
			)
		}

		owners[at] = what

		return nil
	}

	for _, t := range s.Tables {
		ref := t.Ref().String()

		if err := claim(t.Schema, t.Name, "table "+ref); err != nil {
			return err
		}

		if k := t.PrimaryKey; k != nil {
			if err := claim(t.Schema, k.Name, "the primary key of "+ref); err != nil {
				return err
			}
		}

		for _, k := range t.Uniques {
			what := fmt.Sprintf("the unique key on %s (%s)", ref, strings.Join(k.Columns, ", "))
			if err := claim(t.Schema, k.Name, what); err != nil {
				return err
			}
		}

		for _, i := range t.Indexes {
			columns := make([]string, len(i.Parts))

			for n, part := range i.Parts {
				columns[n] = cmp.Or(part.Column, part.Expr)
			}

			what := fmt.Sprintf("the index on %s (%s)", ref, strings.Join(columns, ", "))
			if err := claim(t.Schema, i.Name, what); err != nil {
				return err
			}
		}
	}

	return nil
}

// typeAsTarget gives a foreign key column with no type of its own the type its
// target was given, as a join table's columns take theirs. A string key typed
// uuid left a string foreign key text, which PostgreSQL cannot join to uuid,
// so the migration failed on its first run (#187). A serial target is the
// integer it draws from a sequence, which the referring column holds. A uint64
// on either side takes the target's type too: a key the database generates is
// bigint and any other uint64 numeric(20,0), and PostgreSQL refuses a foreign
// key from one to the other (decision 138).
func typeAsTarget(column *schema.Column, field, ref *meta.Field, target *schema.Table) {
	follows := ref.Storage.Type != "" || isUint64(field) || isUint64(ref)

	if target == nil || field.Storage.Type != "" || field.Storage.Enum != nil || !follows {
		return
	}

	to := target.Column(ref.Column)
	if to == nil {
		return
	}

	column.Type = plainType(to.Type)
}

// plainType returns the type a column declared as sql holds: the integer of a
// serial, which is no type of its own, and sql for any other.
func plainType(sql string) string {
	switch strings.ToLower(sql) {
	case "smallserial":
		return "smallint"
	case "serial":
		return "integer"
	case "bigserial":
		return "bigint"
	}

	return sql
}

// isUint64 reports whether f holds a uint64, as a pointer or an sql.Null too.
func isUint64(f *meta.Field) bool {
	t, _ := columnValue(f.Type)

	return t.Kind() == reflect.Uint64
}

func isUnique(t *schema.Table, column string) bool {
	single := func(columns []string) bool { return len(columns) == 1 && columns[0] == column }
	if t.PrimaryKey != nil && single(t.PrimaryKey.Columns) {
		return true
	}

	return slices.ContainsFunc(t.Uniques, func(k *schema.Key) bool { return single(k.Columns) }) ||
		slices.ContainsFunc(t.Indexes, func(i *schema.Index) bool {
			return i.Unique && i.Where == "" && len(i.Parts) == 1 && i.Parts[0].Column == column
		})
}

// leads reports whether some index starts with column, so it can serve lookups.
func leads(t *schema.Table, column string) bool {
	if t.PrimaryKey != nil && t.PrimaryKey.Columns[0] == column {
		return true
	}

	return slices.ContainsFunc(
		t.Uniques,
		func(k *schema.Key) bool { return k.Columns[0] == column },
	) ||
		slices.ContainsFunc(t.Indexes, func(i *schema.Index) bool {
			return i.Where == "" && i.Parts[0].Column == column
		})
}

// pivot adds the join table of a many-to-many relation. Both sides usually
// declare it, and a modelled join table takes precedence.
func (b *schemaBuilder) pivot(m *meta.Model, r *meta.Relation, link meta.Link) error {
	p := r.Pivot
	if p.Table.Name == "" {
		return fmt.Errorf(
			"%w: many-to-many %s.%s has no join table: add .Through(name)",
			ErrBadSchema,
			m.Type.Name(),
			r.Name,
		)
	}

	ref := schema.Ref{Schema: p.Table.Schema, Name: p.Table.Name}
	columns := []string{p.Local, p.Foreign}

	if existing := b.out.Table(ref); existing != nil {
		if existing.Column(p.Local) == nil || existing.Column(p.Foreign) == nil {
			return fmt.Errorf(
				"%w: join table %s has no columns %s and %s",
				ErrBadSchema,
				ref,
				p.Local,
				p.Foreign,
			)
		}

		// The join table is a model of its own, so it keeps that model's
		// primary key (usually id). The pair still needs a unique key: the
		// pivot insert's ON CONFLICT DO NOTHING then has a constraint to hit,
		// and a repeated Link stores one pair instead of a second row (#296).
		// A model-less pivot table gets the pair as its primary key below, and
		// the relation may be configured from both sides.
		if !pivotPairKeyExists(existing, p.Local, p.Foreign) {
			existing.Uniques = append(existing.Uniques, &schema.Key{
				Name:    schema.UniqueName(b.d, existing.Name, p.Local, p.Foreign),
				Columns: []string{p.Local, p.Foreign},
			})
		}

		return nil
	}

	if m.Unmanaged || link.Target.Unmanaged || b.owner[m] == nil || b.owner[link.Target] == nil {
		return nil
	}

	if b.d.Name == "sqlserver" && shareTable(m, link.Target) {
		return fmt.Errorf(
			"%w: %s joins %s to itself, so deleting one row would cascade to it along both keys, which SQL Server refuses: make the join table a model of its own, with OnDelete(ant.NoAction) on at least one key",
			ErrBadSchema,
			ref.Name,
			m.Table.Name,
		)
	}

	t := &schema.Table{Schema: ref.Schema, Name: ref.Name}

	sides := []struct {
		column string
		key    *meta.Field
		model  *meta.Model
	}{{p.Local, link.Local, m}, {p.Foreign, link.Foreign, link.Target}}

	for _, side := range sides {
		source := b.owner[side.model].Column(side.key.Column)
		t.Columns = append(t.Columns, &schema.Column{Name: side.column, Type: source.Type})

		t.ForeignKeys = append(t.ForeignKeys, &schema.ForeignKey{
			Name:       schema.ForeignKeyName(b.d, t.Name, side.column),
			Columns:    []string{side.column},
			RefSchema:  side.model.Table.Schema,
			RefTable:   side.model.Table.Name,
			RefColumns: []string{side.key.Column},
			OnDelete:   "CASCADE",
		})
	}

	t.PrimaryKey = &schema.Key{Name: schema.PrimaryKeyName(b.d, t.Name), Columns: columns}

	t.Indexes = []*schema.Index{
		{
			Name:  schema.IndexName(b.d, t.Name, p.Foreign),
			Parts: []schema.IndexPart{{Column: p.Foreign}},
		},
	}

	b.out.Tables = append(b.out.Tables, t)

	return nil
}

// pivotPairKeyExists reports whether t already constrains the pivot pair with a
// primary key, unique constraint, or unique index. Column order does not matter:
// a reverse-ordered key covers the same pair (the relation may be configured
// from both sides with swapped local/foreign names).
func pivotPairKeyExists(t *schema.Table, local, foreign string) bool {
	pair := func(cols []string) bool {
		if len(cols) != 2 {
			return false
		}

		return (cols[0] == local && cols[1] == foreign) ||
			(cols[0] == foreign && cols[1] == local)
	}

	if t.PrimaryKey != nil && pair(t.PrimaryKey.Columns) {
		return true
	}

	if slices.ContainsFunc(t.Uniques, func(k *schema.Key) bool { return pair(k.Columns) }) {
		return true
	}

	return slices.ContainsFunc(t.Indexes, func(i *schema.Index) bool {
		return i.Unique && len(i.Parts) == 2 &&
			((i.Parts[0].Column == local && i.Parts[1].Column == foreign) ||
				(i.Parts[0].Column == foreign && i.Parts[1].Column == local))
	})
}

// migrationsOf returns the migration support that options give, with
// WithMigrations, or else the dialect's own.
func migrationsOf(d dialect.Dialect, s settings) (*schema.Dialect, error) {
	if s.migrations != nil {
		return s.migrations, nil
	}

	return schema.Of(d)
}

// MigrationsOf returns the migration support that a context opened on d with
// these options has: the one WithMigrations gives, or else d's own, from
// schema.Of. It needs no connection, for a program that works with migrations
// before it opens a context.
func MigrationsOf(d dialect.Dialect, options ...Option) (*schema.Dialect, error) {
	configured := defaultSettings(d)

	for _, option := range options {
		option(&configured)
	}

	return migrationsOf(d, configured)
}

// Migrations returns the context's migration support: the one WithMigrations
// gave it, or else its dialect's own, from schema.Of. It reports
// schema.ErrUnsupported for a dialect that has none.
func (c *Context) Migrations() (*schema.Dialect, error) {
	if c.state == nil {
		return nil, ErrNotOpen
	}

	return migrationsOf(c.state.dialect, c.state.settings)
}

// ddl returns the context's migration support and the schema its models
// describe.
func (c *Context) ddl() (*schema.Dialect, *schema.Schema, error) {
	d, err := c.Migrations()
	if err != nil {
		return nil, nil, err
	}

	target, err := buildSchema(d, c.state.self)

	return d, target, err
}

// schemaQuerier returns the concrete database/sql handle introspection runs
// on, preserving the same transaction/connection/context binding as the
// observing executor. schema.Querier returns the concrete *sql.Rows, so the
// observing exec.Executor (which returns exec.Rows) cannot serve it directly.
// This deliberately bypasses interceptors for the introspection reads (the
// DDL still passes through the observing ExecContext); the exec.Interceptor
// doc states the exception and TestEnsureCreatedIntrospectionBypassesInterceptors
// pins it.
func (s *state) schemaQuerier(ctx context.Context) schema.Querier {
	if t := s.txOf(ctx); t != nil {
		return t.tx
	}

	if s.conn != nil {
		return s.conn
	}

	return s.db
}

// EnsureCreated creates the tables, indexes, and foreign keys of models that have
// no table yet, and the enums and sequences they use that are not there, directly
// from the structs, and leaves existing ones as they are.
// It is for tests and prototypes. Use migrations for anything with data to keep.
func (c *Context) EnsureCreated(ctx context.Context) error {
	d, target, err := c.ddl()
	if err != nil {
		return err
	}

	if err := d.Need("EnsureCreated", schema.PartDDL, schema.PartInspector); err != nil {
		return err
	}

	// Inspect names the default schema "", which a model may name outright.
	// Introspection needs the concrete *sql.Rows schema.Querier, so it uses the
	// physical handle the context runs on rather than the observing executor
	// (which returns exec.Rows); this keeps transaction/connection binding.
	q := c.state.schemaQuerier(ctx)

	target, err = liveschema.Relative(ctx, d, q, target)
	if err != nil {
		return err
	}

	live, err := d.Inspector.Inspect(ctx, d, q, target.Schemas)
	if err != nil {
		return err
	}

	existing := target.Clone()
	existing.Schemas = live.Schemas

	// What the models declare counts as there only if the database has it, so
	// the diff creates what is missing and leaves the rest as it is: tables, and
	// the enums and sequences they use (#101).
	existing.Tables = slices.DeleteFunc(
		existing.Tables,
		func(t *schema.Table) bool { return live.Table(t.Ref()) == nil },
	)

	existing.Enums = slices.DeleteFunc(
		existing.Enums,
		func(e *schema.Enum) bool { return live.Enum(e.Name) == nil },
	)

	existing.Sequences = slices.DeleteFunc(
		existing.Sequences,
		func(s *schema.Sequence) bool { return live.Sequence(s.Name) == nil },
	)

	plan, err := schema.Diff(existing, target)
	if err != nil {
		return err
	}

	statements, err := schema.Statements(d, plan)
	if err != nil {
		return err
	}

	return c.apply(ctx, statements)
}

// EnsureDeleted drops the tables of the context's models, with their data,
// each before the tables it refers to. PostgreSQL drops whatever else depends
// on them too; a database with no DROP TABLE ... CASCADE, such as MySQL,
// refuses while a table no model knows has a foreign key to one. It is for
// tests.
func (c *Context) EnsureDeleted(ctx context.Context) error {
	d, target, err := c.ddl()
	if err != nil {
		return err
	}

	if err := d.Need("EnsureDeleted", schema.PartDDL); err != nil {
		return err
	}

	ordered := childrenFirst(target.Tables)

	statements, err := c.breakCircle(ctx, d, target, ordered)
	if err != nil {
		return err
	}

	for _, t := range ordered {
		drop, err := d.Statements(schema.DropTable{Table: t.Ref(), IfExists: true, Cascade: true})
		if err != nil {
			return err
		}

		statements = append(statements, drop...)
	}

	return c.apply(ctx, statements)
}

// breakCircle returns the statements that let tables which point at each other in
// a circle, as a department has a manager and an employee a department, be
// dropped one by one (#475): they drop the foreign keys that no order of the
// tables satisfies. SQLite drops no key on its own, and checks the rows a drop
// leaves pointing nowhere, so there they empty the tables, with the check put off
// until all are empty. ordered is the order the tables are dropped in. Only a
// circle costs a look at the database, since some of the tables may not be there.
func (c *Context) breakCircle(
	ctx context.Context,
	d *schema.Dialect,
	target *schema.Schema,
	ordered []*schema.Table,
) ([]string, error) {
	if d.Inspector == nil || len(pointedAtLate(ordered)) == 0 {
		return nil, nil
	}

	q := c.state.schemaQuerier(ctx)

	target, err := liveschema.Relative(ctx, d, q, target)
	if err != nil {
		return nil, err
	}

	live, err := d.Inspector.Inspect(ctx, d, q, target.Schemas)
	if err != nil {
		return nil, err
	}

	var present []*schema.Table

	for _, t := range childrenFirst(target.Tables) {
		if there := live.Table(t.Ref()); there != nil {
			present = append(present, there)
		}
	}

	var out []string

	if d.Name == "sqlite" {
		out = append(out, "PRAGMA defer_foreign_keys = ON")

		for _, t := range present {
			out = append(out, "DELETE FROM "+d.Table(t.Ref()))
		}

		return out, nil
	}

	for _, late := range pointedAtLate(present) {
		drop, err := d.Statements(late)
		if err != nil {
			return nil, err
		}

		out = append(out, drop...)
	}

	return out, nil
}

// pointedAtLate returns a drop of each foreign key of a table that is still there
// when the table it points at goes, dropping tables in the order given.
func pointedAtLate(ordered []*schema.Table) []schema.DropForeignKey {
	var out []schema.DropForeignKey

	gone := map[schema.Ref]bool{}

	for _, t := range ordered {
		for _, k := range t.ForeignKeys {
			// The table it points at went first, while this one was there.
			if gone[schema.Ref{Schema: k.RefSchema, Name: k.RefTable}] {
				out = append(out, schema.DropForeignKey{Table: t.Ref(), Key: k})
			}
		}

		gone[t.Ref()] = true
	}

	return out
}

// childrenFirst orders tables so that each comes before the tables its foreign
// keys point at, as a database that checks keys while it drops tables, and has
// no CASCADE, as MySQL, needs them. Tables that point at each other in a
// circle keep their order among themselves.
func childrenFirst(tables []*schema.Table) []*schema.Table {
	pointedAtBy := map[schema.Ref][]*schema.Table{}

	for _, t := range tables {
		for _, k := range t.ForeignKeys {
			parent := schema.Ref{Schema: k.RefSchema, Name: k.RefTable}
			if parent != t.Ref() {
				pointedAtBy[parent] = append(pointedAtBy[parent], t)
			}
		}
	}

	out := make([]*schema.Table, 0, len(tables))
	seen := map[*schema.Table]bool{}

	var visit func(t *schema.Table)

	visit = func(t *schema.Table) {
		if seen[t] {
			return
		}

		seen[t] = true

		for _, child := range pointedAtBy[t.Ref()] {
			visit(child)
		}

		out = append(out, t)
	}

	for _, t := range tables {
		visit(t)
	}

	return out
}

func (c *Context) apply(ctx context.Context, statements []string) error {
	return c.state.transact(ctx, true, func(e exec.Executor) error {
		for _, statement := range statements {
			if _, err := e.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("ant: %w: %s", err, statement)
			}
		}

		return nil
	})
}
