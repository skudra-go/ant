// Package ant is a stub with the few signatures the sample uses, so the sample
// builds without the network.
package ant

import "context"

type Cond struct{}

func Fields[T any]() *T            { return new(T) }
func Gt[V any](field *V, v V) Cond { return Cond{} }

type Query[T any] struct{}

func (q *Query[T]) Where[C Cond](c ...C) *Query[T]             { return q }
func (q *Query[T]) All[Ctx context.Context](ctx Ctx) ([]*T, error) { return nil, nil }

type Table[T any] struct{}

func (t *Table[T]) Where[C Cond](c ...C) *Query[T] { return nil }
func (t *Table[T]) Find[K comparable](ctx context.Context, key K) (*T, error) {
	return nil, nil
}

type ModelBuilder[T any] struct{}

func (b *ModelBuilder[T]) Key[V any](field *V) *KeyBuilder { return nil }

type KeyBuilder struct{}
