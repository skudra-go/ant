package ant

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unsafe"

	"github.com/skudra-go/ant/internal/errs"
	"github.com/skudra-go/ant/internal/meta"
)

// Errors returned by terminal calls.
var (
	// ErrNotFound reports that a query for one row matched none. KindOf gives it
	// KindNotFound. Reads and deletes return it as a *NotFoundError, which
	// names the model and the key: test with errors.Is, never ==.
	ErrNotFound = errors.New("ant: not found")
	// ErrMultipleRows reports that Single matched more than one row.
	ErrMultipleRows = errors.New("ant: query matched more than one row")
	// ErrNotImplemented reports a feature with no implementation yet.
	ErrNotImplemented = errs.ErrNotImplemented
	// ErrUnsupported reports something the connected database cannot do, such as
	// MERGE on MySQL. dialect.Supports asks in advance.
	ErrUnsupported = errs.ErrUnsupported
	// ErrNotProbe reports a field pointer that does not come from Fields.
	ErrNotProbe = errors.New("ant: pointer is not a field of a probe from ant.Fields")
	// ErrNotColumn reports a probe field that is a relation, used as a column.
	ErrNotColumn = errors.New("ant: field is a relation, not a column")
	// ErrJSONPath reports a probe field inside the value of an ant.JSON column,
	// as &Users.Meta.V.Address.City, used where only a column works, as in Set,
	// Omit or Configure, or one encoding/json leaves out of the document. Such a
	// field is read and compared, as conditions, Col and Pluck do.
	ErrJSONPath = errors.New("ant: field is a value inside a JSON column")
	// ErrNotRelation reports a probe field that is not a relation.
	ErrNotRelation = errors.New("ant: field is not a relation")
	// ErrWrongModel reports a probe from a model the query does not use.
	ErrWrongModel = errors.New("ant: field belongs to a model outside this query")
	// ErrNoContext reports a type passed to Open that does not embed Context.
	ErrNoContext = errors.New("ant: type does not embed ant.Context")
	// ErrNotOpen reports a table or context that did not come from Open.
	ErrNotOpen = errors.New("ant: context is not open")
	// ErrNoKey reports a key operation on a model with no primary key.
	ErrNoKey = errors.New("ant: model has no primary key")
	// ErrKeyType reports a key whose type does not match the primary key.
	ErrKeyType = errors.New("ant: key type does not match the primary key")
	// ErrZeroKey reports an insert of an entity whose key is its type's zero
	// value when nothing fills it: a uuid.UUID or string key with no
	// GenerateKey and no default. An integer key is refused there only if it is
	// also the foreign key to a parent, as Profile.UserID can be. It also reports a
	// Table.Update of an entity whose generated key was never set.
	ErrZeroKey = errors.New("ant: the key is zero")
	// ErrNoForeignKey reports a relation whose foreign key cannot be found by
	// convention. Name it in Configure.
	ErrNoForeignKey = errs.ErrNoForeignKey
	// ErrNoColumnType reports a field whose database type cannot be worked out
	// from its Go type. Set it with Column(...).Type(...).
	ErrNoColumnType = errors.New("ant: no database type for field")
	// ErrBadSchema reports models that cannot become a valid schema.
	ErrBadSchema = errs.ErrBadSchema
	// ErrUnknownColumn reports a result column with no field, under WithStrict.
	ErrUnknownColumn = errors.New("ant: result column has no field")
	// ErrNoRows reports PrepareBulk or Values given no rows. A write given no
	// entities, such as Insert or InsertMany, does nothing and returns nil.
	ErrNoRows = errors.New("ant: no rows given")
	// ErrNilEntity reports a nil pointer passed to a write.
	ErrNilEntity = errors.New("ant: entity is nil")
	// ErrNoCondition reports a bulk write with no condition. Call AllRows
	// to affect every row on purpose. Merge returns it for a matched clause that
	// nothing narrows.
	ErrNoCondition = errors.New("ant: bulk write has no condition")
	// ErrNoAssignment reports an Update with nothing to set.
	ErrNoAssignment = errors.New("ant: update has no assignments")
	// ErrThenWithoutOrder reports ThenBy on a query with no OrderBy.
	ErrThenWithoutOrder = errors.New("ant: ThenBy needs a preceding OrderBy")
	// ErrIncludeInEach reports Include or IncludeJoined with Each, which would
	// need a second query while rows stream. Use All, or Chunk for large results.
	ErrIncludeInEach = errors.New("ant: Each does not support Include")
	// ErrQueryInEach reports a statement inside an Each loop on a transaction,
	// or on a context from UseConn, whose one connection is still streaming the
	// loop's rows. Only SQLite can run it there: PostgreSQL, MySQL and MariaDB
	// fail, and SQL Server waits for rows nobody reads. Collect what the loop
	// needs and act after it, or read the rows with All or Chunk.
	ErrQueryInEach = errors.New(
		"ant: a statement cannot run while Each streams rows on the same connection; " +
			"finish the loop first, or read the rows with All or Chunk",
	)
	// ErrConcurrency reports that SaveChanges found a row changed or removed
	// since it was loaded. Nothing was saved. KindOf gives it KindConflict.
	ErrConcurrency = errors.New("ant: row was changed or removed since it was loaded")
	// ErrConcurrentUse reports a context with change tracking used by two
	// operations at once. A tracking context is one unit of work: give each
	// request its own with Session, and share only a context with tracking
	// off, such as the one Open returns. A hook that queries must pass on the
	// context.Context it was given, which marks its query as part of the
	// operation that ran it.
	ErrConcurrentUse = errors.New(
		"ant: a tracking context was used by two operations at once; give each " +
			"goroutine its own ant.Session, share only contexts with tracking off, " +
			"and query from hooks with the context.Context they are given",
	)
	// ErrAddedTwice reports a new entity that SaveChanges would insert twice: once
	// for an Add, and once as a new element of a tracked entity's slice, which
	// moved in memory since the Add. Nothing was saved. Leave out the Add, as
	// SaveChanges inserts the new elements of a tracked entity's slices itself.
	ErrAddedTwice = errors.New("ant: entity was added twice")
	// ErrKeyChanged reports a tracked entity whose primary key was modified. A
	// key identifies the row, so use a new entity instead.
	ErrKeyChanged = errors.New("ant: primary key of a tracked entity was changed")
	// ErrCycle reports new entities that depend on each other, so neither can
	// be inserted first. Save them in two steps.
	ErrCycle = errors.New("ant: new entities depend on each other")
	// ErrNotTracked reports an operation on an entity the context is not
	// tracking.
	ErrNotTracked = errors.New("ant: entity is not tracked")
	// ErrNoTracking reports SaveChanges, or a helper that gives it work such as
	// Add, on a context with tracking off, such as the one Open returns, where
	// it would save nothing. A Session is a unit of work that tracks.
	ErrNoTracking = errors.New(
		"ant: this context does not track changes, so there is nothing to save; " +
			"use a session, ant.Session(db), for a unit of work",
	)
	// ErrNotInTx reports Commit, Rollback, or a savepoint outside a transaction.
	ErrNotInTx = errors.New("ant: not in a transaction")
	// ErrTxDone reports use of a transaction after it ended.
	ErrTxDone = errors.New("ant: transaction has ended")
	// ErrTxType reports a Tx closure whose parameter is not this context's type.
	ErrTxType = errors.New("ant: Tx closure takes a different context type")
	// ErrNestedIsolation reports Isolation on a Tx nested in another Tx. A
	// nested Tx is a savepoint, and the isolation level of a transaction cannot
	// change once it has begun, so the option would be dropped.
	ErrNestedIsolation = errors.New(
		"ant: Isolation cannot be set on a Tx nested in another Tx; set it on the outer Tx",
	)
	// ErrIncludeInSubquery reports a query with Include or IncludeJoined used as
	// a subquery, a member of a set operation, or the source of From, FromCTE,
	// Recursive, or JoinSub.
	ErrIncludeInSubquery = errors.New("ant: subquery cannot use Include")
	// ErrCursor reports a cursor that this query cannot use. KindOf gives it
	// KindInvalid.
	ErrCursor = errors.New("ant: invalid cursor")
	// ErrPaging reports a page number, or a page or chunk size, below 1, or a
	// negative Limit or Offset. Such a value often comes from a request, as
	// ?page=0 does, so a handler can answer it as the client's mistake. KindOf
	// gives it KindInvalid.
	ErrPaging = errors.New("ant: invalid paging")
	// ErrNotManyToMany reports a link operation on another kind of relation.
	ErrNotManyToMany = errors.New("ant: relation is not many-to-many")
	// ErrReadOnly reports a write to a read-only model, such as a view, or a link
	// operation on a HasManyThrough relation.
	ErrReadOnly = errors.New("ant: model is read-only")
	// ErrNotSoftDeleted reports Restore on a model with no DeletedAt field.
	ErrNotSoftDeleted = errors.New("ant: model has no DeletedAt field")
	// ErrNoColumns reports a query whose selection leaves no columns.
	ErrNoColumns = errors.New("ant: query selects no columns")
)

// ConcurrencyError is the ErrConcurrency from SaveChanges, naming the row.
type ConcurrencyError struct {
	Model string
	Key   any

	// by names the row by the columns an Upsert conflicted on, when the entity
	// came without a key: its zero key is no row (#502).
	by string

	// redacted is set when the key has a Sensitive column, so Error prints
	// [redacted] for the row rather than its key (#740).
	redacted bool
}

// Error implements error.
func (e *ConcurrencyError) Error() string {
	if e.by != "" {
		return fmt.Sprintf("%v: %s with %s", ErrConcurrency, e.Model, e.by)
	}

	if e.redacted {
		return fmt.Sprintf("%v: %s [redacted]", ErrConcurrency, e.Model)
	}

	if e.Key == nil {
		return fmt.Sprintf("%v: %s", ErrConcurrency, e.Model)
	}

	return fmt.Sprintf("%v: %s %v", ErrConcurrency, e.Model, e.Key)
}

// concurrencyError is the ConcurrencyError of a row of model with the given key.
// The key stays in the Key field, but Error leaves it out when it is Sensitive.
func concurrencyError(model *meta.Model, key any) *ConcurrencyError {
	return &ConcurrencyError{Model: model.Type.Name(), Key: key, redacted: hasSensitiveKey(model)}
}

// hasSensitiveKey reports whether a column of the model's key is Sensitive.
func hasSensitiveKey(model *meta.Model) bool {
	for _, f := range model.Keys {
		if f.Sensitive {
			return true
		}
	}

	return false
}

// Unwrap makes errors.Is(err, ErrConcurrency) true.
func (e *ConcurrencyError) Unwrap() error { return ErrConcurrency }

// NotFoundError is the ErrNotFound a read or a delete returns, naming the model
// it looked in and, for a lookup by primary key, the key. errors.Is(err,
// ErrNotFound) matches it, and KindOf gives it KindNotFound. Condition values
// are left out, since they can be personal data.
type NotFoundError struct {
	// Model is the name of the model's Go type, or of the row type of a raw
	// statement.
	Model string
	// Key is the primary key looked up by Find, DeleteByID or Reload, or its
	// parts in key order for a composite key from FindKey. It is nil for a
	// query by conditions, and for a key whose column is Sensitive, which
	// Error prints as [redacted].
	Key any

	redacted bool
}

// Error implements error.
func (e *NotFoundError) Error() string {
	switch {
	case e.redacted:
		return fmt.Sprintf("%v: %s [redacted]", ErrNotFound, e.Model)
	case e.Key == nil:
		return fmt.Sprintf("%v: %s", ErrNotFound, e.Model)
	}

	return fmt.Sprintf("%v: %s %v", ErrNotFound, e.Model, e.Key)
}

// Unwrap makes errors.Is(err, ErrNotFound) true.
func (e *NotFoundError) Unwrap() error { return ErrNotFound }

// notFound returns the ErrNotFound of a query on model. key is the primary key
// it looked up, or nil for a query by conditions. A key with a Sensitive column
// is left out (decision 68).
func notFound(model *meta.Model, key any) error {
	e := &NotFoundError{Model: model.Type.Name(), Key: key}

	if key != nil && hasSensitiveKey(model) {
		e.Key = nil
		e.redacted = true
	}

	return e
}

// notFoundRow is notFound for an entity's own key: the value of a single key,
// or the parts of a composite one in key order.
func notFoundRow(model *meta.Model, entity unsafe.Pointer) error {
	parts := make([]any, 0, len(model.Keys))

	for _, f := range model.Keys {
		parts = append(parts, f.Value(entity).Interface())
	}

	switch len(parts) {
	case 0:
		return notFound(model, nil)
	case 1:
		return notFound(model, parts[0])
	}

	return notFound(model, parts)
}

// ValidationError reports a field that failed a rule from ModelBuilder.Validate.
// KindOf gives it KindInvalid.
//
// A write that fails several fields returns one for each, joined: errors.As
// reaches the first, and the joined error's Unwrap() []error reaches them all.
type ValidationError struct {
	Model string
	// Field names the failing field the way the client sends it: the json tag
	// name, with the nested path through embedded structs, such as
	// "profile.city" or "addr.zip". A field with no json tag, or with
	// json:"-", is named by its Go field name. This changed from the Go field
	// name alone, so Error() text changed with it.
	Field string
	Err   error
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("ant: %s.%s: %v", e.Model, e.Field, e.Err)
}

// Unwrap returns the rule's error.
func (e *ValidationError) Unwrap() error { return e.Err }

// noKey reports an operation that needs model's primary key, and says how to
// give it one. A field spelled Id, which is not taken as the key, is the usual
// cause (#301). A composite key is a key, but not one these operations take.
func noKey(model *meta.Model) error {
	name := model.Type.Name()

	if len(model.Keys) > 1 {
		return fmt.Errorf(
			"%w: %s has a composite key, and this needs a single-column one",
			ErrNoKey,
			name,
		)
	}

	for _, f := range model.Fields {
		if f.Short != "ID" && strings.EqualFold(f.Short, "id") {
			return fmt.Errorf(
				"%w: %s.%s is not the key: name it ID, or call b.Key(&...%s) in %s's Configure",
				ErrNoKey,
				name,
				f.Name,
				f.Short,
				name,
			)
		}
	}

	return fmt.Errorf(
		"%w: %s: a field named ID is the key; name another with b.Key in %s's Configure",
		ErrNoKey,
		name,
		name,
	)
}

// noContext reports a type given to Open, Wrap or SchemaOf that does not embed
// Context. A pointer to one that does is the usual cause: Open takes the struct
// type and returns the pointer (#301).
func noContext[DB any]() error {
	t := reflect.TypeFor[DB]()
	if t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.Struct &&
		t.Implements(handleType) {
		return fmt.Errorf(
			"%w: %s is a pointer: give the struct type, as Open[%s], which returns a %s",
			ErrNoContext,
			t,
			t.Elem(),
			t,
		)
	}

	return fmt.Errorf("%w: %s: Open takes a struct type that embeds ant.Context", ErrNoContext, t)
}
