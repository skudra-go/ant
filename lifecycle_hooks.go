package ant

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/track"
)

// A model implements these on its pointer type to run code around writes through
// Insert, Upsert, and SaveChanges. They run inside the write's transaction, so an
// error cancels the whole write. The ctx they get is bound to that transaction,
// as by InTx: what a hook runs with it, through any context on the same pool,
// such as a global root, runs there, sees the write, and rolls back with it.
// ant.InTx(ctx, db), with db in no transaction, unbinds it for a write that must
// stay. A write of one row with no After hook opens no transaction, so its
// Before hooks get the ctx as it came. Upsert runs the insert hooks whichever
// way the database goes. Bulk Update and Delete, Merge, and Raw load no entities
// and do not run them. InsertMany and UpdateMany run Validate and no other.
//
// A save takes the rows that relations hold before its hooks run, so a hook that adds
// a row to a relation being saved, or takes one out, fails it. Write that row in the
// hook with its ctx instead.
type (
	// Validator checks an entity before Insert, Upsert, SaveChanges, InsertMany,
	// or UpdateMany writes it, once the rules of its fields have passed. The bulk
	// two check every entity before they send anything, so ctx is bound to a
	// transaction only if the call was made in one.
	Validator interface {
		Validate(ctx context.Context) error
	}
	// BeforeInserter runs before an entity is inserted.
	BeforeInserter interface {
		BeforeInsert(ctx context.Context) error
	}
	// AfterInserter runs after an entity is inserted. Changes it makes to the
	// entity are not written by that insert: a tracking context holds them as
	// changes, which the next SaveChanges writes.
	AfterInserter interface {
		AfterInsert(ctx context.Context) error
	}
	// BeforeUpdater runs before a changed entity is updated. Changes it makes are
	// saved too.
	BeforeUpdater interface {
		BeforeUpdate(ctx context.Context) error
	}
	// AfterUpdater runs after an entity is updated. Changes it makes to the
	// entity are left for the next SaveChanges, as AfterInsert's are.
	AfterUpdater interface {
		AfterUpdate(ctx context.Context) error
	}
	// BeforeDeleter runs before an entity is deleted.
	BeforeDeleter interface {
		BeforeDelete(ctx context.Context) error
	}
	// AfterDeleter runs after an entity is deleted.
	AfterDeleter interface {
		AfterDelete(ctx context.Context) error
	}
	// AfterLoader runs on each entity a query returns, before Include.
	AfterLoader interface {
		AfterLoad(ctx context.Context) error
	}
	// AfterIncluder runs on each entity a query returns, after Include, so its
	// relations are there.
	AfterIncluder interface {
		AfterInclude(ctx context.Context) error
	}
)

// skipHooks is the context key of WithoutHooks.
type skipHooks struct{}

// WithoutHooks skips model hooks for writes made with ctx, and validation with
// them. WithoutValidation skips validation only.
func WithoutHooks(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipHooks{}, true)
}

// skipValidation is the context key of WithoutValidation.
type skipValidation struct{}

// WithoutValidation skips the rules of ModelBuilder.Validate and the model's
// Validate method for writes made with ctx, and runs its other hooks. It suits a
// backfill of rows the rules would refuse, or an UpdateMany of entities that hold
// only their key and the columns to write, which a Validate method that reads
// other fields would judge wrongly.
func WithoutValidation(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipValidation{}, true)
}

// validates reports whether writes made with ctx check what they store.
func validates(ctx context.Context) bool {
	return ctx.Value(skipHooks{}) == nil && ctx.Value(skipValidation{}) == nil
}

// hookKinds records which hooks a model has, so that models with none pay nothing.
type hookKinds struct {
	validate, beforeInsert, afterInsert, beforeUpdate, afterUpdate, beforeDelete, afterDelete bool
}

// writes reports whether the model has a hook that runs around a write.
func (h hookKinds) writes() bool {
	return h.validate || h.beforeInsert || h.afterInsert || h.beforeUpdate || h.afterUpdate ||
		h.beforeDelete || h.afterDelete
}

var hookCache sync.Map // reflect.Type to hookKinds

func hooksOf(m *meta.Model) hookKinds {
	if h, ok := hookCache.Load(m.Type); ok {
		return h.(hookKinds)
	}

	p := reflect.PointerTo(m.Type)
	is := func(t reflect.Type) bool { return p.Implements(t) }
	h := hookKinds{
		validate:     is(reflect.TypeFor[Validator]()),
		beforeInsert: is(reflect.TypeFor[BeforeInserter]()),
		afterInsert:  is(reflect.TypeFor[AfterInserter]()),
		beforeUpdate: is(reflect.TypeFor[BeforeUpdater]()),
		afterUpdate:  is(reflect.TypeFor[AfterUpdater]()),
		beforeDelete: is(reflect.TypeFor[BeforeDeleter]()),
		afterDelete:  is(reflect.TypeFor[AfterDeleter]()),
	}
	hookCache.Store(m.Type, h)

	return h
}

// hookMethods names every hook by its method. Validate is not one of them: an
// application often has a Validate() error of its own, for its forms or its API,
// which ant was never meant to call.
//
// Each method is looked up by a constant name. Go's linker drops the methods a
// program doesn't use, unless the program looks one up by a name the compiler
// can't see: then it keeps every exported method of every type, the application's
// and its other dependencies' too.
var hookMethods = [...]struct {
	name string
	hook reflect.Type
	find func(reflect.Type) (reflect.Method, bool)
}{
	{
		"BeforeInsert",
		reflect.TypeFor[BeforeInserter](),
		func(t reflect.Type) (reflect.Method, bool) { return t.MethodByName("BeforeInsert") },
	},
	{
		"AfterInsert",
		reflect.TypeFor[AfterInserter](),
		func(t reflect.Type) (reflect.Method, bool) { return t.MethodByName("AfterInsert") },
	},
	{
		"BeforeUpdate",
		reflect.TypeFor[BeforeUpdater](),
		func(t reflect.Type) (reflect.Method, bool) { return t.MethodByName("BeforeUpdate") },
	},
	{
		"AfterUpdate",
		reflect.TypeFor[AfterUpdater](),
		func(t reflect.Type) (reflect.Method, bool) { return t.MethodByName("AfterUpdate") },
	},
	{
		"BeforeDelete",
		reflect.TypeFor[BeforeDeleter](),
		func(t reflect.Type) (reflect.Method, bool) { return t.MethodByName("BeforeDelete") },
	},
	{
		"AfterDelete",
		reflect.TypeFor[AfterDeleter](),
		func(t reflect.Type) (reflect.Method, bool) { return t.MethodByName("AfterDelete") },
	},
	{
		"AfterLoad",
		reflect.TypeFor[AfterLoader](),
		func(t reflect.Type) (reflect.Method, bool) { return t.MethodByName("AfterLoad") },
	},
	{
		"AfterInclude",
		reflect.TypeFor[AfterIncluder](),
		func(t reflect.Type) (reflect.Method, bool) { return t.MethodByName("AfterInclude") },
	},
}

// hookSignatures reports the methods of model type t that have a hook's name and
// not its signature. ant finds a hook by its interface, so such a method would
// never run, and nothing would say so (#648).
func hookSignatures(t reflect.Type) error {
	var problems []error

	p := reflect.PointerTo(t)

	for _, h := range hookMethods {
		method, ok := h.find(p)
		if !ok || p.Implements(h.hook) || anotherLibrarys(method.Type) {
			continue
		}

		problems = append(problems, fmt.Errorf(
			"ant: %[1]s.%[2]s is never called: declare it as func (*%[1]s) %[2]s(ctx context.Context) error",
			t.Name(),
			h.name,
		))
	}

	return errors.Join(problems...)
}

// anotherLibrarys reports whether a method, with its receiver first, takes a type
// of some package other than context, as GORM's BeforeUpdate(*gorm.DB) error does.
// A model moved to ant one query at a time keeps the hooks of the library it is
// still used with.
func anotherLibrarys(method reflect.Type) bool {
	for in := range method.Ins() {
		if in == method.In(0) {
			continue
		}

		for in.Kind() == reflect.Pointer {
			in = in.Elem()
		}

		if path := in.PkgPath(); path != "" && path != "context" {
			return true
		}
	}

	return false
}

func (n *node) hook(ctx context.Context, run func(any) error) error {
	if ctx.Value(skipHooks{}) != nil {
		return nil
	}

	if err := run(reflect.NewAt(n.model.Type, n.entity).Interface()); err != nil {
		return fmt.Errorf("%s: %w", n.model.Type.Name(), err)
	}

	return nil
}

// checkRules runs the model's field rules in a hook.
func (n *node) checkRules(ctx context.Context) error {
	if !validates(ctx) {
		return nil
	}

	rules := n.model.Rules

	// A field the write leaves alone keeps the value the row has, which passed its
	// rules when it was written.
	unknown := func(r meta.Rule) bool { return n.unknown(r.Field) }

	if slices.ContainsFunc(rules, unknown) {
		rules = slices.DeleteFunc(slices.Clone(rules), unknown)
	}

	return checkFields(n.model, n.entity, n.insert, rules, n.model.Writable())
}

// checkRules runs model's rules against entity and returns one
// *ValidationError per failing field, joined. insert leaves a zero default
// field to the database, so the value the database will store is not checked.
func checkRules(model *meta.Model, entity unsafe.Pointer, insert bool) error {
	return checkFields(model, entity, insert, model.Rules, model.Writable())
}

// checkFields is checkRules for some of the model's rules, and for the integer
// widths of some of its fields.
func checkFields(
	model *meta.Model,
	entity unsafe.Pointer,
	insert bool,
	rules []meta.Rule,
	fields []*meta.Field,
) error {
	var failures []error

	for _, rule := range rules {
		if insert && rule.Field.Default && rule.Field.Value(entity).IsZero() {
			continue
		}

		if err := rule.Check(unsafe.Add(entity, rule.Field.Offset)); err != nil {
			failures = append(failures, ruleError(model, rule, err))
		}
	}

	if err := checkIntegerRanges(model, entity, fields); err != nil {
		failures = append(failures, err)
	}

	return errors.Join(failures...)
}

// validate runs the model's field rules, and then its Validate method.
func (n *node) validate(ctx context.Context) error {
	if !validates(ctx) {
		return nil
	}

	if err := n.checkRules(ctx); err != nil {
		return err
	}

	if hooksOf(n.model).validate {
		return n.hook(ctx, func(e any) error { return e.(Validator).Validate(ctx) })
	}

	return nil
}

func (n *node) beforeInsert(ctx context.Context) error {
	if err := n.validate(ctx); err != nil {
		return err
	}

	if hooksOf(n.model).beforeInsert {
		return n.hook(ctx, func(e any) error { return e.(BeforeInserter).BeforeInsert(ctx) })
	}

	return nil
}

func (n *node) afterInsert(ctx context.Context) error {
	if hooksOf(n.model).afterInsert {
		return n.after(ctx, func(e any) error { return e.(AfterInserter).AfterInsert(ctx) })
	}

	return nil
}

// after runs an After hook on a row just written. What was written is copied
// first, for the tracker to take as stored: a change the hook makes to its
// entity, such as a slug built from the new key, is one still to save, where
// taking the entity as stored after the hook lost it (#108).
func (n *node) after(ctx context.Context, run func(any) error) error {
	if ctx.Value(skipHooks{}) != nil {
		return nil
	}

	n.written = track.CopyOf(n.model, n.entity)

	return n.hook(ctx, run)
}

func (n *node) beforeUpdate(ctx context.Context) error {
	if err := n.validate(ctx); err != nil {
		return err
	}

	if hooksOf(n.model).beforeUpdate {
		return n.hook(ctx, func(e any) error { return e.(BeforeUpdater).BeforeUpdate(ctx) })
	}

	return nil
}

func (n *node) afterUpdate(ctx context.Context) error {
	if hooksOf(n.model).afterUpdate {
		return n.after(ctx, func(e any) error { return e.(AfterUpdater).AfterUpdate(ctx) })
	}

	return nil
}

func (n *node) beforeDelete(ctx context.Context) error {
	if hooksOf(n.model).beforeDelete {
		return n.hook(ctx, func(e any) error { return e.(BeforeDeleter).BeforeDelete(ctx) })
	}

	return nil
}

func (n *node) afterDelete(ctx context.Context) error {
	if hooksOf(n.model).afterDelete {
		return n.hook(ctx, func(e any) error { return e.(AfterDeleter).AfterDelete(ctx) })
	}

	return nil
}

// Change describes one entity a SaveChanges is about to write.
type Change struct {
	Model   string
	State   State
	Entity  any      // a pointer to the entity
	Changed []string // field names, for an update
}

// SaveInterceptor is an Interceptor that also sees each SaveChanges, Insert,
// InsertOnly, and FirstOrCreate (when it inserts) before it writes, for auditing.
// An error cancels the save. Upsert, DeleteByID, bulk writes, and raw SQL bypass
// it; use Interceptor to see those statements.
type SaveInterceptor interface {
	SavingChanges(ctx context.Context, changes []Change) error
}

// saving reports the unit's changes to interceptors.
func (u *unit) saving(ctx context.Context) error {
	var changes []Change

	built := false

	for _, in := range u.s.settings.interceptors {
		saver, ok := in.(SaveInterceptor)
		if !ok {
			continue
		}

		if !built {
			changes = u.changes()
			built = true
		}

		if len(changes) == 0 {
			continue
		}

		if err := saver.SavingChanges(ctx, changes); err != nil {
			return err
		}
	}

	return nil
}

func (u *unit) changes() []Change {
	var out []Change

	for _, n := range u.order {
		change := Change{
			Model:  n.model.Type.Name(),
			Entity: reflect.NewAt(n.model.Type, n.entity).Interface(),
		}

		switch {
		case n.insert:
			change.State = track.Added
		case n.remove:
			change.State = track.Deleted
		default:
			fields := n.pending(nil)
			if len(fields) == 0 {
				continue
			}

			change.State = track.Modified

			for _, f := range fields {
				change.Changed = append(change.Changed, f.Short)
			}
		}

		out = append(out, change)
	}

	return out
}

// observers holds a context's Observe registrations. Every write reads them, from
// whichever goroutine made it, so a registration replaces the map rather than
// changing it, and readers take no lock. mu serializes registrations.
type observers struct {
	mu     sync.Mutex
	byType atomic.Pointer[map[reflect.Type][]observer]
}

// load returns the current registrations. The map must not be written to.
func (o *observers) load() map[reflect.Type][]observer {
	if m := o.byType.Load(); m != nil {
		return *m
	}

	return nil
}

type observer struct {
	inserted, updated, deleted func(context.Context, unsafe.Pointer)
}

// Observer receives entities after their change is committed, so it never sees a
// write that rolled back. It runs once per entity written through SaveChanges,
// Insert, InsertOnly, or FirstOrCreate (when it inserts), after the outermost
// transaction ends, and cannot affect the write. Upsert, DeleteByID, bulk writes,
// and raw SQL do not notify observers.
type Observer[T any] struct {
	Inserted func(ctx context.Context, entity *T)
	Updated  func(ctx context.Context, entity *T)
	Deleted  func(ctx context.Context, entity *T)
}

// Observe registers an observer for model T, on this context and its sessions.
func Observe[T any](h Handle, o Observer[T]) error {
	s, model, err := handleModel[T](h)
	if err != nil {
		return err
	}

	wrap := func(f func(context.Context, *T)) func(context.Context, unsafe.Pointer) {
		if f == nil {
			return nil
		}

		return func(ctx context.Context, p unsafe.Pointer) { f(ctx, (*T)(p)) }
	}

	s.observed.mu.Lock()
	defer s.observed.mu.Unlock()

	current := s.observed.load()
	next := make(map[reflect.Type][]observer, len(current)+1)
	maps.Copy(next, current)

	// Clip makes append copy, so a write reading current never sees it change.
	next[model.Type] = append(slices.Clip(current[model.Type]),
		observer{wrap(o.Inserted), wrap(o.Updated), wrap(o.Deleted)})

	s.observed.byType.Store(&next)

	return nil
}

// notify tells observers what the unit wrote, now or at the transaction's commit.
func (u *unit) notify(ctx context.Context) {
	// A snapshot, so an observer may itself call Observe.
	observed := u.s.observed.load()
	if len(observed) == 0 {
		return
	}

	for _, n := range u.order {
		for _, o := range observed[n.model.Type] {
			var f func(context.Context, unsafe.Pointer)

			switch {
			case n.remove:
				f = o.deleted
			case n.insert:
				f = o.inserted
			case len(n.changed) > 0:
				f = o.updated
			}

			if f == nil {
				continue
			}

			entity := n.entity

			switch t := u.s.tx; {
			case t == nil:
				f(ctx, entity)
			case t.sees():
				t.pending = append(t.pending, func(ctx context.Context) { f(ctx, entity) })
			}
		}
	}
}
