package schema

import (
	"context"
	"errors"
	"strings"
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// Attributes mirrors compare.Attributes.
type Attributes struct {
	Color string   `json:"color"`
	Sizes []string `json:"sizes"`
}

// Customer mirrors compare.Customer.
type Customer struct {
	ent.Schema
}

// Fields of Customer.
func (Customer) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Time("created_at").
			Default(time.Now),
		field.String("name"),
		field.String("email"),
		field.String("tier"),
	}
}

// Edges of Customer.
func (Customer) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("orders", Order.Type),
	}
}

// Product mirrors compare.Product.
type Product struct {
	ent.Schema
}

// Fields of Product.
func (Product) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("sku"),
		field.String("name"),
		field.Int64("price"),
		field.Int64("stock"),
		field.JSON("attributes", Attributes{}),
	}
}

// Order mirrors compare.Order.
type Order struct {
	ent.Schema
}

// Fields of Order.
func (Order) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Time("created_at").
			Default(time.Now),
		field.Time("updated_at").
			Default(time.Now).
			UpdateDefault(time.Now),
		field.Time("deleted_at").
			Optional().
			Nillable(),
		field.Int64("customer_id"),
		field.String("status"),
		field.Time("placed_at"),
		field.Int64("total"),
		field.String("note"),
		field.Int("version").
			Default(1),
	}
}

// Edges of Order.
func (Order) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("customer", Customer.Type).
			Ref("orders").
			Field("customer_id").
			Unique().
			Required(),
		edge.To("items", Item.Type),
	}
}

// ErrEmptyOrder is what the hook of Order returns.
var ErrEmptyOrder = errors.New("an order needs a customer and a total")

// Hooks of Order check it as compare's checkOrder does. A mutation holds only the
// fields that are set.
func (Order) Hooks() []ent.Hook {
	return []ent.Hook{
		func(next ent.Mutator) ent.Mutator {
			return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
				if total, ok := m.Field("total"); ok && total.(int64) <= 0 {
					return nil, ErrEmptyOrder
				}

				if note, ok := m.Field("note"); ok {
					if err := m.SetField("note", strings.TrimSpace(note.(string))); err != nil {
						return nil, err
					}
				}

				return next.Mutate(ctx, m)
			})
		},
	}
}

// Item mirrors compare.Item.
type Item struct {
	ent.Schema
}

// Annotations of Item.
func (Item) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Annotation{Table: "items"}}
}

// Fields of Item.
func (Item) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("order_id"),
		field.Int64("product_id"),
		field.Int64("quantity"),
		field.Int64("price"),
	}
}

// Edges of Item.
func (Item) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("order", Order.Type).
			Ref("items").
			Field("order_id").
			Unique().
			Required(),
		edge.To("product", Product.Type).
			Field("product_id").
			Unique().
			Required(),
	}
}
