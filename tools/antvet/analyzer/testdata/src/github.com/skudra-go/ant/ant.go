// Package ant is a stub with the signatures the analyzer looks at.
package ant

import (
	"context"
	"database/sql"
	"time"
)

// DeletedAt is the type of a soft delete field.
type DeletedAt struct {
	V     time.Time
	Valid bool
}

type Cond struct{}

func Fields[T any]() *T                                { return new(T) }
func Eq[V comparable](field *V, v V) Cond              { return Cond{} }
func Gt[V any](field *V, v V) Cond                     { return Cond{} }
func Contains[V any, S ~string](field *V, text S) Cond { return Cond{} }
func EqCol[V comparable](a, b *V) Cond                 { return Cond{} }
func EqColNullable[V comparable](n **V, r *V) Cond     { return Cond{} }
func AnyOf[V comparable](v V, fields ...*V) Cond       { return Cond{} }
func NoneOf[V comparable](v V, fields ...*V) Cond      { return Cond{} }
func Exists(q any) Cond                                { return Cond{} }
func Has[R any](rel *[]R, conds ...Cond) Cond          { return Cond{} }
func And(c ...Cond) Cond                               { return Cond{} }
func Or(c ...Cond) Cond                                { return Cond{} }
func Not(c Cond) Cond                                  { return Cond{} }
func Past(field *time.Time) Cond                       { return Cond{} }

type Sub[V any] struct{}

func SubOf[V any](q any, field *V) Sub[V]    { return Sub[V]{} }
func InSub[V any](field *V, sub Sub[V]) Cond { return Cond{} }

type Expr[V any] struct{}

func Col[V any](field *V) Expr[V] { return Expr[V]{} }

// Scalar expression functions take their first argument as a field pointer.
func Lower[V any](field *V) Expr[V]                       { return Expr[V]{} }
func Coalesce[V any](field *V, fallback V) Expr[V]        { return Expr[V]{} }
func CountDistinct[V any](field *V) Expr[int64]           { return Expr[int64]{} }
func DatePart[V any](field *V, part string) Expr[float64] { return Expr[float64]{} }
func Lag[V any](field *V) Expr[sql.Null[V]]               { return Expr[sql.Null[V]]{} }
func Lead[V any](field *V) Expr[sql.Null[V]]              { return Expr[sql.Null[V]]{} }

type Assignment struct{}

func Set[V any](field *V, v V) Assignment { return Assignment{} }

type Mapping struct{}

func Into[V any](dst *V, src *V) Mapping { return Mapping{} }

type Query[T any] struct{}

func (q *Query[T]) Where[C Cond](c ...C) *Query[T]                     { return q }
func (q *Query[T]) AllRows[L Lazy](_ ...L) *Query[T]                            { return q }
func (q *Query[T]) Unfiltered[L Lazy](_ ...L) *Query[T]                         { return q }
func (q *Query[T]) Join() *Query[T]                               { return q }
func (q *Query[T]) JoinUsing[J, V any](field *V) *Join2[T, J]     { return nil }
func (q *Query[T]) LeftJoin[J any](rel **J) *Join2[T, J]          { return nil }
func (q *Query[T]) All[Ctx context.Context](ctx Ctx) ([]*T, error)         { return nil, nil }
func (q *Query[T]) Count[Ctx context.Context](ctx Ctx) (int64, error)      { return 0, nil }
func (q *Query[T]) OrderBy[V any](field *V) *Query[T]             { return q }
func (q *Query[T]) Latest(field *time.Time) *Query[T]             { return q }
func (q *Query[T]) Oldest(field *time.Time) *Query[T]             { return q }
func (q *Query[T]) Recursive[R []T](rel *R) *Query[T]                  { return q }
func (q *Query[T]) RecursiveOne[R interface{ *T }](rel *R) *Query[T]                { return q }
func (q *Query[T]) Column[V any](field *V) *Query[T]              { return q }
func (q *Query[T]) With[V any](field *V, value Expr[V]) *Query[T] { return q }
func (q *Query[T]) IncludeJoined[R any](rel **R) *Query[T]        { return q }
func (q *Query[T]) Update[Ctx context.Context](ctx Ctx, a ...Assignment) (int64, error) {
	return 0, nil
}

func (q *Query[T]) Include[R any](rel *[]R, shape ...func(*Query[R]) *Query[R]) *Query[T] {
	return q
}

func (q *Query[T]) IncludeOne[R any](rel **R, shape ...func(*Query[R]) *Query[R]) *Query[T] {
	return q
}

func (q *Query[T]) When[B bool](ok B, f func(*Query[T]) *Query[T]) *Query[T] { return q }

func (q *Query[T]) GroupBy[V any](field *V) *Grouped { return nil }

type Grouped struct{}

func (g *Grouped) Having(c ...Cond) *Grouped { return g }

type Lazy interface{ struct{} }

type Table[T any] struct{}

func (t *Table[T]) Where[C Cond](c ...C) *Query[T]      { return nil }
func (t *Table[T]) AllRows[L Lazy](_ ...L) *Query[T]    { return nil }
func (t *Table[T]) Unfiltered[L Lazy](_ ...L) *Query[T] { return nil }
func (t *Table[T]) OrderBy[V any](field *V) *Query[T]   { return nil }
func (t *Table[T]) Find[K comparable](ctx context.Context, key K) (*T, error) {
	return nil, nil
}

func (t *Table[T]) Load[R any](ctx context.Context, rel *[]R, entities ...*T) error {
	return nil
}

func (t *Table[T]) LoadOne[R any](ctx context.Context, rel **R, entities ...*T) error {
	return nil
}

func (t *Table[T]) LoadMissing[R any](ctx context.Context, rel *[]R, entities ...*T) error {
	return nil
}

func (t *Table[T]) LoadMissingOne[R any](ctx context.Context, rel **R, entities ...*T) error {
	return nil
}

type Join2[A, B any] struct{}

func (j *Join2[A, B]) Where(c ...Cond) *Join2[A, B]                  { return j }
func (j *Join2[A, B]) OrderBy[V any](field *V) *Join2[A, B]          { return j }
func (j *Join2[A, B]) Select[R any](f func(*A, *B) R) *Projection[R] { return nil }
func (j *Join2[A, B]) JoinOn[C any](on ...Cond) *Join3[A, B, C]      { return nil }

type Join3[A, B, C any] struct{}

func (j *Join3[A, B, C]) JoinOn[D any](on ...Cond) *Join4[A, B, C, D] { return nil }

type Join4[A, B, C, D any] struct{}

func (j *Join4[A, B, C, D]) Where(c ...Cond) *Join4[A, B, C, D] { return j }
func (j *Join4[A, B, C, D]) Select[R any](f func(*A, *B, *C, *D) R) *Projection[R] {
	return nil
}

func JoinSub[T, J any](q *Query[T], sub *Query[J], on ...Cond) *Join2[T, J]     { return nil }
func JoinLateral[T, J any](q *Query[T], sub *Query[J], on ...Cond) *Join2[T, J] { return nil }

type Projection[R any] struct{}

func (p *Projection[R]) All(ctx context.Context) ([]R, error) { return nil, nil }

func Project[R any](q any, mappings ...Mapping) *Projection[R] { return nil }

func SumOf[T any, V any](ctx context.Context, q *Query[T], field *V) (V, error) {
	var v V

	return v, nil
}

func Pluck[T, V any](ctx context.Context, q *Query[T], field *V) ([]V, error) { return nil, nil }

type Merger[T any] struct{}

func Merge[T, S any](t *Table[T], source *Query[S], on ...Cond) *Merger[T] { return nil }

func (m *Merger[T]) WhenMatched(set ...Assignment) *Merger[T] { return m }
func (m *Merger[T]) Exec(ctx context.Context) (int64, error)  { return 0, nil }

// Add takes an entity, not a field.
func Add[T any](h any, entity *T) error { return nil }

type FieldRef struct{}

func F[V any](field *V) FieldRef { return FieldRef{} }

type ModelBuilder[T any] struct{}

func (b *ModelBuilder[T]) Table[S string](name S)               {}
func (b *ModelBuilder[T]) Key[V any](field *V) *KeyBuilder      { return nil }
func (b *ModelBuilder[T]) CompositeKey[F FieldRef](fields ...F) {}
func (b *ModelBuilder[T]) NoKey[L Lazy](_ ...L)                 {}

type KeyBuilder struct{}

func (k *KeyBuilder) NotGenerated() *KeyBuilder { return k }

func GenerateKey[E, V any](b *ModelBuilder[E], field *V, fn func() V) {}

// Context is what an application's context type embeds.
type Context struct{}

func (c *Context) SaveChanges(ctx context.Context) error { return nil }

func Session[DB any](db *DB, options ...any) *DB                   { return db }
func Begin[DB any](ctx context.Context, db *DB) (*DB, error)       { return db, nil }
func Attach[T any](ctx context.Context, h any, entity *T) error    { return nil }
func (q *Query[T]) First[Ctx context.Context](ctx Ctx) (*T, error)          { return nil, nil }
func (t *Table[T]) First[Ctx context.Context](ctx Ctx) (*T, error) { return nil, nil }

// JSON is a JSON column; a probe reaches inside it through V.
type JSON[V any] struct{ V V }

func JSONText[V any](field *V, path ...string) Expr[string] { return Expr[string]{} }
func JSONContains[V any](field *V, value any) Cond          { return Cond{} }
func JSONHasKey[V any](field *V, key string) Cond           { return Cond{} }
func JSONHas[V any](field *V) Cond                          { return Cond{} }
func JSONLength[V any](field *V) Expr[int]                  { return Expr[int]{} }

// What writes take: the fields of an UpdateMany, a conflict and a merge.
func InTuples(fields []FieldRef, tuples ...[]any) Cond  { return Cond{} }
func SetExpr[V any](field *V, value Expr[V]) Assignment { return Assignment{} }
func Inc[V, N any](field *V, n N) Assignment            { return Assignment{} }
func IntoExpr[V any](dst *V, value Expr[V]) Mapping     { return Mapping{} }

type Conflict struct{}

func OnConflict[V any](field *V) *Conflict                { return nil }
func (c *Conflict) And(ref FieldRef) *Conflict            { return c }
func (c *Conflict) DoNothing() *Conflict                  { return c }
func (c *Conflict) DoUpdate(fields ...FieldRef) *Conflict { return c }
func (c *Conflict) Set(a ...Assignment) *Conflict         { return c }

type InsertOption func()

func WithConflict(c *Conflict) InsertOption { return nil }
func BatchSize(n int) InsertOption          { return nil }

func (t *Table[T]) Upsert(ctx context.Context, e *T, conflict *Conflict) (bool, error) {
	return false, nil
}

func (t *Table[T]) InsertMany(ctx context.Context, entities []*T, options ...InsertOption) (int64, error) {
	return 0, nil
}

func (t *Table[T]) InsertFrom(ctx context.Context, rows *Projection[T], options ...InsertOption) (int64, error) {
	return 0, nil
}

func (t *Table[T]) UpdateMany(ctx context.Context, entities []*T, fields ...FieldRef) (int64, error) {
	return 0, nil
}

func (m *Merger[T]) WhenMatchedIf(c Cond, set ...Assignment) *Merger[T] { return m }
func (m *Merger[T]) WhenNotMatched(insert ...Mapping) *Merger[T]        { return m }
