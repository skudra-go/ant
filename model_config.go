package ant

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

// Entity is implemented by models that override conventions. Configure runs
// once, when a context with the model opens, or on first use by Raw.
type Entity[E Entity[E]] interface {
	Configure(b *ModelBuilder[E])
}

// Action is what happens to dependent rows when their parent is deleted or its
// key changes.
type Action = meta.Action

// Actions.
const (
	NoAction Action = iota
	Cascade
	SetNull
	Restrict
)

// configure applies T's Configure method, if it has one.
func configure[T any]() *meta.Model {
	model := meta.Of[T]()
	configureModel(model)

	return model
}

// configureEntity is configure for the model whose type entity, a nil pointer, points at.
func configureEntity(entity any) *meta.Model {
	model := meta.OfType(reflect.TypeOf(entity).Elem())
	configureModel(model)

	return model
}

// MixinConfigurer is implemented by a struct meant to be embedded in many models,
// to add the configuration that goes with its fields. It works by column name,
// since it does not know which model embeds it.
type MixinConfigurer interface {
	ConfigureMixin(m *Mixin)
}

// Mixin configures whichever model embeds a MixinConfigurer.
type Mixin struct {
	model *meta.Model
}

// Table returns the model's table name.
func (m *Mixin) Table() string { return m.model.Table.Name }

// Index adds an index on columns of the model, named after them.
func (m *Mixin) Index(columns ...string) *IndexBuilder {
	index := new(meta.Index)

	for _, name := range columns {
		index.Parts = append(index.Parts, meta.IndexPart{Field: m.model.Column(name)})
	}

	m.model.Indexes = append(m.model.Indexes, index)

	return &IndexBuilder{index: index, resolve: func(FieldRef) *meta.Field { return nil }}
}

// Check adds a check constraint.
func (m *Mixin) Check(name, expr string) {
	m.model.Checks = append(m.model.Checks, meta.Check{Name: name, Expr: expr})
}

// Eq is a condition on a column by name, for use in a Filter. It works in joins,
// as ant.Eq does, because it knows which table it belongs to.
func (m *Mixin) Eq(column string, value any) Cond {
	f := m.model.Column(column)
	if f == nil {
		return Cond{
			err: fmt.Errorf(
				"%w: no column %s on %s, so Mixin.Eq cannot use it; pass the database name of a column of %s",
				ErrNotColumn,
				column,
				m.model.Type.Name(),
				m.model.Type.Name(),
			),
		}
	}

	return Cond{
		node: qb.Compare{
			Left:  m.model.Col(f),
			Op:    qb.OpEq,
			Right: qb.Param{Value: asDay(f, value)},
		},
		refs: []*meta.Model{m.model},
	}
}

// Filter adds a global filter, as ModelBuilder.Filter does.
func (m *Mixin) Filter(name string, filter func(context.Context) Cond) {
	m.model.Filters = append(m.model.Filters, meta.Filter{
		Name: name,
		Build: func(ctx context.Context) (qb.Cond, error) {
			c := filter(ctx)

			return c.node, c.err
		},
	})
}

// configureMixins runs ConfigureMixin on model for each struct t embeds that has it. One
// that has none embeds two that have it, for Go then promotes neither, so those are
// looked for in it.
func configureMixins(model *meta.Model, t reflect.Type) {
	for sf := range t.Fields() {
		if !sf.Anonymous || sf.Type.Kind() != reflect.Struct {
			continue
		}

		if mixin, ok := reflect.New(sf.Type).Interface().(MixinConfigurer); ok {
			mixin.ConfigureMixin(&Mixin{model})
		} else {
			configureMixins(model, sf.Type)
		}
	}
}

// builderSetup is what a ModelBuilder holds, whatever its model.
type builderSetup struct {
	model *meta.Model
	err   error
	// at is the Go path of the builder's struct in model when it is one that model
	// embeds, and its Configure runs for model; "" when it is the model.
	at string
}

// anyBuilder is every ModelBuilder. It has one method, as the compiler makes each again
// for every model in each package that can see a Configure (decision 366).
type anyBuilder interface {
	parts() (entity any, setup *builderSetup)
}

// configureBases runs the Configure of each struct t embeds, at any depth, on
// model, the innermost first, so each can say once what every model that
// embeds it shares, such as a key generator (#341). path is t's Go path in the
// model, "" for the model itself.
func configureBases(model *meta.Model, t reflect.Type, path string) error {
	var errs []error

	for sf := range t.Fields() {
		if !sf.Anonymous || sf.Type.Kind() != reflect.Struct {
			continue
		}

		at := sf.Name

		if path != "" {
			at = path + "." + sf.Name
		}

		errs = append(errs, configureBases(model, sf.Type, at))

		method, ok := reflect.PointerTo(sf.Type).MethodByName("Configure")
		if !ok {
			continue
		}

		// A Configure the base itself promotes from deeper down ran above.
		builder, ok := configurer(sf.Type, method.Type, true)
		if !ok {
			continue
		}

		_, setup := builder.parts()
		setup.model, setup.at = model, at

		method.Func.Call([]reflect.Value{reflect.New(sf.Type), reflect.ValueOf(builder)})

		errs = append(errs, setup.err)
	}

	return errors.Join(errs...)
}

// configureModel runs a model's Configure method once. It finds the method by
// reflection, so a model reached only through a relation is configured too.
func configureModel(model *meta.Model) {
	// The closure is copied to every place this is inlined in, so it holds a call
	// and nothing more.
	model.Configure(func() error { return runConfigure(model) })
}

func runConfigure(model *meta.Model) error {
	if err := hookSignatures(model.Type); err != nil {
		return err
	}

	applyConventions(model)
	configureMixins(model, model.Type)

	if err := configureBases(model, model.Type, ""); err != nil {
		return err
	}

	method, ok := reflect.PointerTo(model.Type).MethodByName("Configure")
	if !ok {
		return nil
	}

	builder, ok := configurer(model.Type, method.Type, true)

	// One the model gets from a struct it embeds ran with the bases.
	if !ok && promoted(model.Type, method.Type) {
		return nil
	}

	if !ok {
		return fmt.Errorf(
			"ant: %s.Configure is never called: declare it as func (%s) Configure(b *ant.ModelBuilder[%s])",
			model.Type.Name(),
			model.Type.Name(),
			model.Type.Name(),
		)
	}

	_, setup := builder.parts()
	setup.model = model

	method.Func.Call([]reflect.Value{reflect.New(model.Type), reflect.ValueOf(builder)})

	return setup.err
}

// configurer returns a new builder for a Configure method of type method, on a
// pointer to model, if it is one ant calls: it takes one *ModelBuilder of the
// model and, if strict, returns nothing. Not strict, the builder may be for
// another model, as a Configure promoted from an embedded struct's is.
func configurer(model, method reflect.Type, strict bool) (anyBuilder, bool) {
	if method.NumIn() != 2 || method.In(1).Kind() != reflect.Pointer {
		return nil, false
	}

	builder, ok := reflect.New(method.In(1).Elem()).Interface().(anyBuilder)
	if !ok {
		return nil, false
	}

	entity, _ := builder.parts()
	if strict && (method.NumOut() != 0 || reflect.TypeOf(entity).Elem() != model) {
		return nil, false
	}

	return builder, true
}

// promoted reports whether a Configure of type method can come from a struct
// model embeds, which configures that struct as a model of its own.
func promoted(model, method reflect.Type) bool {
	for sf := range model.Fields() {
		if !sf.Anonymous {
			continue
		}

		for _, t := range []reflect.Type{sf.Type, reflect.PointerTo(sf.Type)} {
			m, ok := t.MethodByName("Configure")
			if !ok || m.Type.NumIn() != method.NumIn() || m.Type.NumOut() != method.NumOut() {
				continue
			}

			same := true

			for i := 1; i < method.NumIn(); i++ {
				same = same && m.Type.In(i) == method.In(i)
			}

			if same {
				return true
			}
		}
	}

	return false
}

// ModelBuilder collects configuration for model E. Errors surface from Open.
//
// A struct that models embed can have a Configure of its own, which runs on
// every model that embeds it, before the model's, with its probe fields
// standing for the model's: a base struct can carry its key generator, column
// types and rules once.
type ModelBuilder[E any] struct{ builderSetup }

func (b *ModelBuilder[E]) parts() (entity any, setup *builderSetup) {
	return (*E)(nil), &b.builderSetup
}

func (b *ModelBuilder[E]) fail[_ Lazy](err error) {
	b.err = errors.Join(b.err, fmt.Errorf("ant: configure %s: %w", b.model.Type.Name(), err))
}

// Table sets the table name.
func (b *ModelBuilder[E]) Table[S string](name S) {
	if name == "" {
		b.fail(errors.New("empty table name"))

		return
	}

	b.model.Table.Name, b.model.Named = string(name), true
}

// Schema sets the database schema.
func (b *ModelBuilder[E]) Schema[S string](name S) { b.model.Table.Schema = string(name) }

// View maps the model to a view, which can be queried but not written.
func (b *ModelBuilder[E]) View[S string](name S) {
	b.Table(name)
	b.model.ReadOnly = true
}

// NoKey removes the primary key, for rows with no identity.
func (b *ModelBuilder[E]) NoKey[L Lazy](_ ...L) {
	b.model.SetKey()
	b.model.Keyless = true
}

// NoTimestamps stops CreatedAt and UpdatedAt being maintained.
func (b *ModelBuilder[E]) NoTimestamps[L Lazy](_ ...L) {
	b.model.Created, b.model.Updated = nil, nil
}

// Filter adds a global filter, applied to every query of this model, including
// joins and subqueries, and to writes by key: SaveChanges' updates and deletes,
// and an upsert's update. A key from a request body therefore cannot reach a row
// the filter hides: SaveChanges returns ErrConcurrency and an upsert writes
// nothing. Inserts are not filtered, so set the filtered column on a new row
// (InsertMany runs no hooks). It receives the call's context, which suits
// tenancy. A filter that returns a Cond with an error fails the query.
// Query.IgnoreFilters switches it off for a query. In the Configure of a struct that
// models embed, the struct's probe fields stand for the model's.
func (b *ModelBuilder[E]) Filter[S string](name S, filter func(context.Context) Cond) {
	build := func(ctx context.Context) (qb.Cond, error) {
		c := filter(ctx)

		return c.node, c.err
	}

	if b.at != "" {
		build = baseFilter(b.model, meta.Of[E](), b.at, build)
	}

	b.model.Filters = append(b.model.Filters, meta.Filter{Name: string(name), Build: build})
}

// baseFilter returns build, a filter on the fields of base, as one on those of model,
// which embeds base at the Go path at. The filter names its fields each time it runs,
// so unlike those of the builder's other calls they can't be looked up once (#844).
func baseFilter(
	model, base *meta.Model,
	at string,
	build func(context.Context) (qb.Cond, error),
) func(context.Context) (qb.Cond, error) {
	own := func(column string) *meta.Field {
		i := slices.IndexFunc(base.Fields, func(f *meta.Field) bool { return f.Column == column })
		if i < 0 {
			return nil
		}

		return fieldAt(model, at+"."+base.Fields[i].Name)
	}

	of := func(c qb.Column) *meta.Field {
		if c.Table != base.Table {
			return nil
		}

		return own(c.Name)
	}

	return func(ctx context.Context) (qb.Cond, error) {
		c, err := build(ctx)
		if err != nil || c == nil {
			return c, err
		}

		return qb.Moved(
			c,
			base.Table,
			model.Table,
			func(c qb.Column) qb.Column {
				if f := own(c.Name); f != nil {
					return model.Col(f)
				}

				return c
			},
			func(beside qb.Expr, p qb.Param) qb.Param { return boundBeside(beside, p, of) },
		), nil
	}
}

// boundBeside returns p, a value bound beside an expression, as it is bound for the
// fields that fieldOf returns for the columns there: as a day, or hidden from logs. What
// the model's configuration says of a field is not known where the base names its own.
func boundBeside(
	beside qb.Expr,
	p qb.Param,
	fieldOf func(qb.Column) *meta.Field,
) qb.Param {
	if _, secret := p.Value.(qb.Secret); secret {
		return p
	}

	value := p.Value

	if f := givenBy(beside, fieldOf); f != nil {
		value = asDay(f, value)
	}

	return hidden(value, reads(beside, func(c qb.Column) bool {
		f := fieldOf(c)

		return f != nil && f.Sensitive
	}))
}

// givenBy returns the field whose values e gives, or nil: that of a column, or of a
// function that returns one of its values, as Expr.of says of it.
func givenBy(e qb.Expr, fieldOf func(qb.Column) *meta.Field) *meta.Field {
	switch e := e.(type) {
	case qb.Column:
		return fieldOf(e)
	case qb.Func:
		switch e.Name {
		case "COALESCE", "MIN", "MAX", "LAG", "LEAD":
			if len(e.Args) > 0 {
				return givenBy(e.Args[0], fieldOf)
			}
		}
	}

	return nil
}

func (b *ModelBuilder[E]) keyField[_ Lazy](ref FieldRef) *meta.Field {
	if err := ref.fault(); err != nil {
		b.fail(err)

		return nil
	}

	if ref.model != b.model {
		if f := b.embedded(ref); f != nil {
			return f
		}

		b.fail(wrongField(ref.field, ref.model, b.model))

		return nil
	}

	return ref.field
}

// embedded resolves a probe field of the struct E, when E's Configure runs for
// a model that embeds it, to the model's own field at the same path.
func (b *ModelBuilder[E]) embedded[_ Lazy](ref FieldRef) *meta.Field {
	if b.at == "" || ref.model.Type != reflect.TypeFor[E]() {
		return nil
	}

	return fieldAt(b.model, b.at+"."+ref.field.Name)
}

// fieldAt returns the field of model at a Go path, or nil.
func fieldAt(model *meta.Model, path string) *meta.Field {
	for _, f := range model.Fields {
		if f.Name == path {
			return f
		}
	}

	return nil
}

// Key sets the primary key. An integer key is database-generated unless
// NotGenerated says otherwise, or the key is also the foreign key to a parent, which
// gives it.
func (b *ModelBuilder[E]) Key[V any](field *V) *KeyBuilder {
	key := &KeyBuilder{}

	if f := b.keyField(F(field)); f != nil {
		b.model.SetKey(f)
		key.field = f
	}

	return key
}

// CompositeKey sets a primary key of several columns. Rows are read with FindKey.
func (b *ModelBuilder[E]) CompositeKey[F FieldRef](fields ...F) {
	var keys []*meta.Field

	for _, ref := range fields {
		if f := b.keyField(FieldRef(ref)); f != nil {
			keys = append(keys, f)
		}
	}

	b.model.SetKey(keys...)
}

// GenerateKey sets a primary key that fn fills in Go when it is zero, such as a
// UUID.
func GenerateKey[E, V any](b *ModelBuilder[E], field *V, fn func() V) {
	f := b.keyField(F(field))
	if f == nil {
		return
	}

	b.model.SetKey(f)
	f.Generated = false

	f.Generator = func(entity unsafe.Pointer) {
		*(*V)(unsafe.Add(entity, f.Offset)) = fn()
	}
}

// Comment describes the table in the database.
func (b *ModelBuilder[E]) Comment[S string](text S) { b.model.Comment = string(text) }

// Discriminator shares a table between several models: rows of this one hold
// value in field. Queries see only those rows, and inserts set it. It is
// single-table inheritance, without the inheritance Go does not have:
//
//	func (Dog) Configure(b *ant.ModelBuilder[Dog]) {
//		b.Table("animals")
//		b.Discriminator(&Dogs.Kind, "dog")
//	}
//
// Migrations merge the models into one table, and a column only some of them
// declare allows NULL.
func (b *ModelBuilder[E]) Discriminator[V comparable](field *V, value V) {
	ref := F(field)

	f := b.keyField(ref)
	if f == nil {
		return
	}

	b.model.Discriminator, b.model.DiscriminatorValue = f, value
	column := b.model.Col(f)
	b.model.Filters = append(b.model.Filters, meta.Filter{
		Name: meta.DiscriminatorFilter,
		Build: func(context.Context) (qb.Cond, error) {
			return qb.Compare{Left: column, Op: qb.OpEq, Right: qb.Param{Value: value}}, nil
		},
	})
}

// Validate adds a rule for a field, checked before a write stores a value in it
// and by Query.Check. The function Validate checks an entity on its own. A
// failure is a *ValidationError that names the field by its JSON name, a write
// that fails several fields returns one for each, joined, and a write that fails
// sends nothing. Package validate has common rules.
//
// Writes of entities check them: Insert, Upsert, SaveChanges, InsertMany, and
// UpdateMany, which checks the columns it names. So does a value given with Set,
// to Update, to a Conflict or to a Merge. What only the database works out is not
// checked: Inc, SetExpr of an expression, InsertFrom, the rows a Merge reads, and
// Raw; nor are the rows of PrepareBulk. WithoutValidation skips the rules.
func (b *ModelBuilder[E]) Validate[V any](field *V, rule func(V) error) {
	f := b.keyField(F(field))
	if f == nil {
		return
	}

	b.model.Rules = append(b.model.Rules, meta.Rule{
		Field: f,
		Check: func(value unsafe.Pointer) error { return rule(*(*V)(value)) },
	})
}

// ForeignKey declares a foreign key on its own, for one no relation can express,
// such as a key of several columns. It adds a constraint and nothing else, so
// relations and queries do not know about it.
//
//	b.ForeignKey(ant.F(&Lines.OrderID), ant.F(&Lines.Region)).References(ant.F(&Orders.ID), ant.F(&Orders.Region))
func (b *ModelBuilder[E]) ForeignKey[F FieldRef](fields ...F) *ForeignKeyBuilder {
	key := &meta.ForeignKey{}

	for _, ref := range fields {
		if f := b.keyField(FieldRef(ref)); f != nil {
			key.Columns = append(key.Columns, f)
		}
	}

	b.model.Constraints = append(b.model.Constraints, key)

	return &ForeignKeyBuilder{key: key, fail: b.fail[struct{}]}
}

// PartitionByRange declares the table partitioned by ranges of the columns. A
// partitioned table's primary key and unique constraints must include them, so a
// time-partitioned table usually has CompositeKey(id, time). Migrations create the
// parent, and package postgres manages the partitions themselves. See
// postgres.Partitions.
func (b *ModelBuilder[E]) PartitionByRange[F FieldRef](fields ...F) {
	b.partition("RANGE", any(fields).([]FieldRef))
}

// PartitionByList declares the table partitioned by lists of column values.
func (b *ModelBuilder[E]) PartitionByList[F FieldRef](fields ...F) {
	b.partition("LIST", any(fields).([]FieldRef))
}

// PartitionByHash declares the table partitioned by a hash of the columns.
func (b *ModelBuilder[E]) PartitionByHash[F FieldRef](fields ...F) {
	b.partition("HASH", any(fields).([]FieldRef))
}

func (b *ModelBuilder[E]) partition[_ Lazy](method string, fields []FieldRef) {
	p := &meta.Partition{Method: method}

	for _, ref := range fields {
		if f := b.keyField(ref); f != nil {
			p.Columns = append(p.Columns, f)
		}
	}

	b.model.Partition = p
}

// KeyName names the primary key constraint, in place of table_pkey. It is for
// matching an existing database.
func (b *ModelBuilder[E]) KeyName[S string](name S) { b.model.KeyName = string(name) }

// ExcludeFromMigrations means migrations leave this model's table alone, because
// something else owns it. Queries still work.
func (b *ModelBuilder[E]) ExcludeFromMigrations[L Lazy](_ ...L) { b.model.Unmanaged = true }

// Check adds a check constraint. expr is SQL, as in age >= 0.
func (b *ModelBuilder[E]) Check[S string](name, expr S) {
	b.model.Checks = append(b.model.Checks, meta.Check{Name: string(name), Expr: string(expr)})
}

// Comparer sets how change tracking compares a field, in place of a deep
// comparison. It suits a slice whose order does not matter, or a map with volatile
// entries. A change the comparer does not see is not saved.
func (b *ModelBuilder[E]) Comparer[V any](field *V, equal func(a, b V) bool) {
	if f := b.keyField(F(field)); f != nil {
		f.Equal = func(x, y unsafe.Pointer) bool { return equal(*(*V)(x), *(*V)(y)) }
	}
}

// Column configures how a column is declared in migrations.
func (b *ModelBuilder[E]) Column[V any](field *V) *ColumnBuilder {
	return &ColumnBuilder{field: b.keyField(F(field))}
}

// Index declares an index on field. Add more columns with And, and more options
// with the other IndexBuilder methods.
func (b *ModelBuilder[E]) Index[V any](field *V) *IndexBuilder {
	index := b.addIndex()

	if f := b.keyField(F(field)); f != nil {
		index.index.Parts = []meta.IndexPart{{Field: f}}
	}

	return index
}

// IndexExpr declares an index on a SQL expression, such as lower(email). Name it
// with Name.
func (b *ModelBuilder[E]) IndexExpr[S string](expr S) *IndexBuilder {
	index := b.addIndex()
	index.index.Parts = []meta.IndexPart{{Expr: string(expr)}}

	return index
}

func (b *ModelBuilder[E]) addIndex[_ Lazy]() *IndexBuilder {
	index := new(meta.Index)
	b.model.Indexes = append(b.model.Indexes, index)

	return &IndexBuilder{index: index, resolve: b.keyField[struct{}]}
}

// HasManyThrough configures a read-only relation that crosses a table in between:
// a Country has many Posts through Users. parentKey is the column on the middle
// model that refers to the owner, and throughKey the column on the target that
// refers to the middle model's key.
//
//	b.HasManyThrough(&Countries.Posts, &Users.CountryID, &Posts.UserID)
//
// The relation has no foreign key of its own, so ForeignKey, References, OnDelete,
// OnUpdate, ConstraintName, NoForeignKey and NoIndex are ErrBadSchema: set them on the
// relations that have the keys, such as Countries.Users and Users.Posts.
func (b *ModelBuilder[E]) HasManyThrough[R, A, C any](
	rel *[]R,
	parentKey *A,
	throughKey *C,
) *RelationBuilder {
	return configureThrough(b, rel, parentKey, throughKey)
}

// HasOneThrough is HasManyThrough for a single related row.
func (b *ModelBuilder[E]) HasOneThrough[R, A, C any](
	rel **R,
	parentKey *A,
	throughKey *C,
) *RelationBuilder {
	return configureThrough(b, rel, parentKey, throughKey)
}

func configureThrough[E, V, A, C any](
	b *ModelBuilder[E],
	rel *V,
	parentKey *A,
	throughKey *C,
) *RelationBuilder {
	out := configureRelation(b, rel)

	parent, middle, err := fieldOf(pointerTo(parentKey))
	if err != nil {
		b.fail(err)

		return out
	}

	through, _, err := fieldOf(pointerTo(throughKey))
	if err != nil {
		b.fail(err)

		return out
	}

	// middle is not configured here: it may be the model whose Configure this is,
	// or one with a relation through this model, and would wait for it for ever
	// (#812).
	if out.relation != nil {
		out.relation.Pivot = &meta.Pivot{
			Table:    middle.Table,
			Middle:   middle,
			Parent:   parent,
			ReadOnly: true,
		}

		out.relation.ThroughKey = through
	}

	return out
}

// HasMany configures a one-to-many relation.
func (b *ModelBuilder[E]) HasMany[R any](
	rel *[]R,
) *RelationBuilder {
	return configureRelation(b, rel)
}

// HasOne configures a one-to-one relation. For a self-reference, use ForeignKey
// to identify the key on the related row. Use BelongsTo when the key is on the
// owner, such as a folder's ParentID.
func (b *ModelBuilder[E]) HasOne[R any](
	rel **R,
) *RelationBuilder {
	out := configureRelation(b, rel)
	if out.relation != nil {
		out.relation.ExplicitHasOne = true
	}

	return out
}

// ManyToMany configures a many-to-many relation through a join table, named with
// Through. Its columns default to the singular model names plus _id, such as
// user_id and role_id. For extra columns on the join table, model it instead and
// use two one-to-many relations.
//
// The two foreign keys of a join table that migrations make are ON DELETE CASCADE.
// OnDelete, OnUpdate, ConstraintName, NoForeignKey, NoIndex, ForeignKey and References
// would not say which key they are for, so they are ErrBadSchema. PivotColumns names the
// columns. For the rest, make the join table a model, whose own BelongsTo relations set
// them for each key.
func (b *ModelBuilder[E]) ManyToMany[R any](rel *[]R) *RelationBuilder {
	out := configureRelation(b, rel)
	if out.relation != nil {
		out.relation.Pivot = &meta.Pivot{Table: &qb.TableRef{}}
	}

	return out
}

// BelongsTo configures a many-to-one relation.
func (b *ModelBuilder[E]) BelongsTo[R any](rel **R) *RelationBuilder {
	out := configureRelation(b, rel)
	if out.relation != nil {
		out.relation.ExplicitHasOne = false
	}

	return out
}

func configureRelation[E, V any](b *ModelBuilder[E], rel *V) *RelationBuilder {
	r, err := relation(pointerTo(rel))
	if err != nil {
		b.fail(err)

		return &RelationBuilder{fail: func(error) {}}
	}

	if r.Owner != b.model {
		b.fail(wrongRelation(r, b.model))

		return &RelationBuilder{fail: func(error) {}}
	}

	return &RelationBuilder{relation: r, fail: b.fail[struct{}]}
}

// KeyBuilder configures a primary key.
type KeyBuilder struct {
	field *meta.Field
}

// NotGenerated means the application always supplies the key, so a zero key is
// written as zero.
func (k *KeyBuilder) NotGenerated() *KeyBuilder {
	if k.field != nil {
		k.field.Generated = false
	}

	return k
}

// ColumnBuilder configures how a column is declared in migrations. Queries are
// not affected, except by Default and Generated, which say where a value comes
// from.
type ColumnBuilder struct {
	field *meta.Field
}

func (c *ColumnBuilder) set(change func(*meta.Field)) *ColumnBuilder {
	if c.field != nil {
		change(c.field)
	}

	return c
}

// Type sets the database type, written as it would be in SQL. It overrides the
// type that comes from the Go type, and is how a custom Go type joins migrations.
func (c *ColumnBuilder) Type(sql string) *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Storage.Type = sql })
}

// Length limits a string column to n characters.
func (c *ColumnBuilder) Length(n int) *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Storage.Length = n })
}

// Precision makes the column an exact number with the given digits in total and
// after the point.
func (c *ColumnBuilder) Precision(precision, scale int) *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Storage.Precision, f.Storage.Scale = precision, scale })
}

// Default sets the column's default, a SQL expression such as now() or 'draft'.
// As with the ant:"default" tag, a zero field is left for the database to fill
// on insert, so a bool or number field with a default never inserts false or 0.
// Where the zero must be stored, use a pointer field with NotNull: nil takes
// the default. An update, including an upsert's, writes the zero.
func (c *ColumnBuilder) Default(expr string) *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Storage.Default, f.Default = expr, true })
}

// Generated makes the column a stored generated column, computed by the database
// from expr. The field is read-only.
func (c *ColumnBuilder) Generated(expr string) *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Storage.Generated, f.ReadOnly = expr, true })
}

// Nullable allows NULL in a column whose Go type has no way to hold it.
func (c *ColumnBuilder) Nullable() *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Storage.Nullable = new(true) })
}

// NotNull refuses NULL in a column whose Go type could hold it.
func (c *ColumnBuilder) NotNull() *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Storage.Nullable = new(false) })
}

// Collation sets the column's collation.
func (c *ColumnBuilder) Collation(name string) *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Storage.Collation = name })
}

// Fixed makes a string column exactly n characters.
func (c *ColumnBuilder) Fixed(n int) *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Storage.Length, f.Storage.Fixed = n, true })
}

// Comment describes the column in the database.
func (c *ColumnBuilder) Comment(text string) *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Storage.Comment = text })
}

// Sensitive keeps the column's bound values out of logs, even with LogValues.
// A database error can quote the value too; that text is left out of logs and
// spans by default, and LogValues logs it in full (decision 206).
func (c *ColumnBuilder) Sensitive() *ColumnBuilder {
	return c.set(func(f *meta.Field) { f.Sensitive = true })
}

// Sequence fills the column from a database sequence, which migrations create. As
// with Default, a zero field is left for the database.
func (c *ColumnBuilder) Sequence(name string, options ...SequenceOption) *ColumnBuilder {
	return c.set(func(f *meta.Field) {
		sequence := &meta.Sequence{Name: name, Start: 1, Increment: 1}

		for _, option := range options {
			option(sequence)
		}

		f.Storage.Sequence = sequence
		f.Default = true
	})
}

// SequenceOption configures a sequence.
type SequenceOption func(*meta.Sequence)

// StartAt sets a sequence's first value.
func StartAt(n int64) SequenceOption { return func(s *meta.Sequence) { s.Start = n } }

// IncrementBy sets a sequence's step.
func IncrementBy(n int64) SequenceOption { return func(s *meta.Sequence) { s.Increment = n } }

// Enum stores the column as a native enum type, which migrations create and
// extend. Removing a value takes a migration by hand, since rows may hold it. On
// PostgreSQL, a slice that is stored as an array is an array of the enum.
func (c *ColumnBuilder) Enum(name string, values ...string) *ColumnBuilder {
	return c.set(func(f *meta.Field) {
		f.Storage.Type = name
		f.Storage.Enum = &meta.Enum{Name: name, Values: values}
	})
}

// Unique adds a unique constraint on the column, like the ant:"unique" tag. An
// optional name replaces table_column_key.
func (c *ColumnBuilder) Unique(name ...string) *ColumnBuilder {
	return c.set(func(f *meta.Field) {
		f.Unique = true

		if len(name) > 0 {
			f.Storage.UniqueName = name[0]
		}
	})
}

// IndexBuilder configures an index.
type IndexBuilder struct {
	index   *meta.Index
	resolve func(FieldRef) *meta.Field
}

// And adds a column to the index.
func (i *IndexBuilder) And[V any](field *V) *IndexBuilder {
	if f := i.resolve(F(field)); f != nil {
		i.index.Parts = append(i.index.Parts, meta.IndexPart{Field: f})
	}

	return i
}

// AndExpr adds a SQL expression to the index.
func (i *IndexBuilder) AndExpr(expr string) *IndexBuilder {
	i.index.Parts = append(i.index.Parts, meta.IndexPart{Expr: expr})

	return i
}

// Desc sorts the most recently added column in descending order.
func (i *IndexBuilder) Desc() *IndexBuilder {
	if n := len(i.index.Parts); n > 0 {
		i.index.Parts[n-1].Desc = true
	}

	return i
}

// NullsFirst puts NULLs first in the most recently added column, which only a
// column going up needs, as one going down has them first already.
func (i *IndexBuilder) NullsFirst() *IndexBuilder { return i.nulls(true) }

// NullsLast puts NULLs last in the most recently added column, which only a
// column going down needs, as one going up has them last already.
func (i *IndexBuilder) NullsLast() *IndexBuilder { return i.nulls(false) }

func (i *IndexBuilder) nulls(first bool) *IndexBuilder {
	if n := len(i.index.Parts); n > 0 {
		i.index.Parts[n-1].NullsFirst = &first
	}

	return i
}

// Unique makes the index unique.
func (i *IndexBuilder) Unique() *IndexBuilder {
	i.index.Unique = true

	return i
}

// Name sets the index name, in place of table_columns_idx.
func (i *IndexBuilder) Name(name string) *IndexBuilder {
	i.index.Name = name

	return i
}

// Where makes the index partial, covering rows that match a SQL condition.
func (i *IndexBuilder) Where(condition string) *IndexBuilder {
	i.index.Where = condition

	return i
}

// Using sets the index method, such as gin.
func (i *IndexBuilder) Using(method string) *IndexBuilder {
	i.index.Method = method

	return i
}

// Include stores a column in the index without indexing it.
func (i *IndexBuilder) Include[V any](field *V) *IndexBuilder {
	if f := i.resolve(F(field)); f != nil {
		i.index.Include = append(i.index.Include, f)
	}

	return i
}

// Concurrently builds the index without blocking writes, when it is added to a
// table that already exists. PostgreSQL cannot do that in a transaction, so the
// migration holding it runs without one.
func (i *IndexBuilder) Concurrently() *IndexBuilder {
	i.index.Concurrent = true

	return i
}

// ForeignKeyBuilder configures a foreign key from ModelBuilder.ForeignKey.
type ForeignKeyBuilder struct {
	key  *meta.ForeignKey
	fail func(error)
}

// References names the columns the key points to, in order.
func (k *ForeignKeyBuilder) References(fields ...FieldRef) *ForeignKeyBuilder {
	for _, ref := range fields {
		if err := ref.fault(); err != nil {
			k.fail(err)

			continue
		}

		k.key.Target = ref.model
		k.key.Refs = append(k.key.Refs, ref.field)
	}

	return k
}

// Name names the constraint, in place of table_columns_fkey.
func (k *ForeignKeyBuilder) Name(name string) *ForeignKeyBuilder {
	k.key.Name = name

	return k
}

// OnDelete sets the action when the parent is deleted.
func (k *ForeignKeyBuilder) OnDelete(action Action) *ForeignKeyBuilder {
	k.key.OnDelete = action

	return k
}

// OnUpdate sets the action when the parent's key changes.
func (k *ForeignKeyBuilder) OnUpdate(action Action) *ForeignKeyBuilder {
	k.key.OnUpdate = action

	return k
}

// NoIndex leaves out the index migrations otherwise add on the columns.
func (k *ForeignKeyBuilder) NoIndex() *ForeignKeyBuilder {
	k.key.NoIndex = true

	return k
}

// RelationBuilder configures a relation.
type RelationBuilder struct {
	relation *meta.Relation
	fail     func(error)
}

// keyOption records that name was set, for a many-to-many or a through relation to
// refuse.
func (r *RelationBuilder) keyOption(name string) {
	if !slices.Contains(r.relation.KeyOptions, name) {
		r.relation.KeyOptions = append(r.relation.KeyOptions, name)
	}
}

// Through names the join table of a many-to-many relation.
func (r *RelationBuilder) Through(table string) *RelationBuilder {
	if r.relation != nil && r.relation.Pivot != nil {
		r.relation.Pivot.Table.Name = table
	}

	return r
}

// PivotColumns names the join table's columns, for the owner and the target.
func (r *RelationBuilder) PivotColumns(local, foreign string) *RelationBuilder {
	if r.relation != nil && r.relation.Pivot != nil {
		r.relation.Pivot.Local, r.relation.Pivot.Foreign = local, foreign
	}

	return r
}

// ForeignKey sets the foreign key column, on either model.
func (r *RelationBuilder) ForeignKey[V any](field *V) *RelationBuilder {
	f, _, err := fieldOf(pointerTo(field))
	if err != nil {
		r.fail(err)
	} else if r.relation != nil {
		r.relation.ForeignKey = f
		r.keyOption("ForeignKey")
	}

	return r
}

// References sets the column the foreign key points to, in place of the
// primary key.
func (r *RelationBuilder) References[V any](field *V) *RelationBuilder {
	f, _, err := fieldOf(pointerTo(field))
	if err != nil {
		r.fail(err)
	} else if r.relation != nil {
		r.relation.References = f
		r.keyOption("References")
	}

	return r
}

// OnDelete sets the action when the parent is deleted.
func (r *RelationBuilder) OnDelete(action Action) *RelationBuilder {
	if r.relation != nil {
		r.relation.OnDelete = action
		r.keyOption("OnDelete")
	}

	return r
}

// OnUpdate sets the action when the parent's key changes.
func (r *RelationBuilder) OnUpdate(action Action) *RelationBuilder {
	if r.relation != nil {
		r.relation.OnUpdate = action
		r.keyOption("OnUpdate")
	}

	return r
}

// Where scopes the relation: Include, Has, joins, and counts see only the target
// rows that meet conds.
//
//	b.HasMany(&Users.LivePosts).ForeignKey(&Posts.UserID).Where(ant.Eq(&Posts.Published, true))
//
// A condition may read other relations, with Has or CountRelated, of the same
// model too. One that leads back to this relation is ErrBadSchema.
func (r *RelationBuilder) Where(conds ...Cond) *RelationBuilder {
	if r.relation == nil {
		return r
	}

	for _, c := range conds {
		if c.err != nil {
			r.fail(c.err)

			continue
		}

		r.relation.Scope = append(r.relation.Scope, c.node)
	}

	return r
}

// Morph makes the relation polymorphic: the foreign key can refer to several
// tables, and field says which. Set it on each relation with the value for that
// target, which is also the place to keep a map of type names:
//
//	b.HasMany(&Post{}.Comments).ForeignKey(&Comments.OwnerID).Morph(&Comments.OwnerType, "post")
//	b.BelongsTo(&Comments.Post).ForeignKey(&Comments.OwnerID).Morph(&Comments.OwnerType, "post")
//
// Saving through the relation sets field. A foreign key cannot point at several
// tables, so migrations declare none.
func (r *RelationBuilder) Morph[V comparable](field *V, value V) *RelationBuilder {
	if r.relation == nil {
		return r
	}

	f, model, err := fieldOf(pointerTo(field))
	if err != nil {
		r.fail(err)

		return r
	}

	r.relation.MorphField, r.relation.MorphValue = f, value

	r.relation.Scope = append(
		r.relation.Scope,
		qb.Compare{Left: model.Col(f), Op: qb.OpEq, Right: qb.Param{Value: value}},
	)

	return r
}

// Latest makes a has-one relation the newest of many, by field: Include, HasOne
// and Join read that row for each parent. Of rows that tie, it is the one with the
// lowest key.
func (r *RelationBuilder) Latest[V any](field *V) *RelationBuilder {
	return r.pick(Col(field).Desc())
}

// Oldest makes a has-one relation the oldest of many, by field, and breaks a tie as
// Latest does.
func (r *RelationBuilder) Oldest[V any](field *V) *RelationBuilder {
	return r.pick(Col(field).Asc())
}

func (r *RelationBuilder) pick(by Sort) *RelationBuilder {
	if by.err != nil {
		r.fail(by.err)
	} else if r.relation != nil {
		r.relation.Pick = &by.order
	}

	return r
}

// Touch makes a write of this child an edit of its parent: whenever SaveChanges, Insert
// or Update on a table writes the child, or it leaves its parent, the parent's UpdatedAt
// is set and its version moves on, as a comment makes its post look recently active and
// changes the post's ETag. So a save of a parent loaded before the child was written
// fails with ErrConcurrency if the parent has a version. Set it on the child's relation
// to the parent.
func (r *RelationBuilder) Touch() *RelationBuilder {
	if r.relation != nil {
		r.relation.Touch = true
	}

	return r
}

// Inverse fills a pointer on each loaded child back to its parent, so a Post from
// Include(&Users.Posts) has its User without another query.
func (r *RelationBuilder) Inverse[P any](back **P) *RelationBuilder {
	inverse, err := relation(pointerTo(back))
	if err != nil {
		r.fail(err)
	} else if r.relation != nil {
		r.relation.Inverse = inverse
	}

	return r
}

// ConstraintName names the foreign key, in place of table_column_fkey.
func (r *RelationBuilder) ConstraintName(name string) *RelationBuilder {
	if r.relation != nil {
		r.relation.ConstraintName = name
		r.keyOption("ConstraintName")
	}

	return r
}

// NoForeignKey keeps the relation in queries and leaves its foreign key out of
// migrations. It suits a relation across databases, or a very busy table.
func (r *RelationBuilder) NoForeignKey() *RelationBuilder {
	if r.relation != nil {
		r.relation.NoForeignKey = true
		r.keyOption("NoForeignKey")
	}

	return r
}

// NoIndex leaves out the index migrations otherwise add on the foreign key.
func (r *RelationBuilder) NoIndex() *RelationBuilder {
	if r.relation != nil {
		r.relation.NoIndex = true
		r.keyOption("NoIndex")
	}

	return r
}
