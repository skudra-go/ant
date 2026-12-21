// Package models holds the models whose migrations the last release wrote, for
// the test one folder up. It builds against that release too, so it uses only
// what both have.
package models

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/skudra-go/ant"
)

// Status is held as an enum.
type Status string

// Shop has a column of each common Go type.
type Shop struct {
	ant.Base
	Name     string `ant:"unique"`
	Code     string
	Motto    *string
	Open     bool
	Small    int16
	Medium   int32
	Big      uint32
	Rate     float32
	Score    float64
	Turnover decimal.Decimal
	Photo    []byte
	Settings json.RawMessage
	Tags     ant.JSON[[]string]
	Since    time.Time
	Closed   *time.Time
	Timeout  time.Duration
	Token    uuid.UUID
	Status   Status
	Visits   int `ant:"default=0"`
	Version  int `ant:"version"`

	DeletedAt ant.DeletedAt

	Products []Product
	Labels   []Label
}

// Product belongs to a shop.
type Product struct {
	ID     int64
	ShopID int64
	Shop   *Shop
	Title  string
	Price  int
}

// Label is on many shops, through a join table ant makes.
type Label struct {
	ID   uuid.UUID
	Text string
}

// Visit has a key of two columns.
type Visit struct {
	ShopID int64
	Day    time.Time
	Count  int
}

// ShopDB is the whole application.
type ShopDB struct {
	ant.Context
	Shops    ant.Table[Shop]
	Products ant.Table[Product]
	Labels   ant.Table[Label]
	Visits   ant.Table[Visit]
}

// Fields of the models.
var (
	Shops    = ant.Fields[Shop]()
	Products = ant.Fields[Product]()
	Labels   = ant.Fields[Label]()
	Visits   = ant.Fields[Visit]()
)

// Configure implements ant's model configuration.
func (Shop) Configure(b *ant.ModelBuilder[Shop]) {
	b.Column(&Shops.Code).Length(20)
	b.Column(&Shops.Turnover).Precision(12, 2)
	b.Column(&Shops.Status).Enum("shop_status", "new", "open", "it's shut").Default("'new'")
	b.HasMany(&Shops.Products).ForeignKey(&Products.ShopID).OnDelete(ant.Cascade)
	b.ManyToMany(&Shops.Labels).Through("shop_labels")
	b.Index(&Shops.Code).And(&Shops.Open)
	b.Index(&Shops.Since)
}

// Configure implements ant's model configuration.
func (Product) Configure(b *ant.ModelBuilder[Product]) {
	b.BelongsTo(&Products.Shop).ForeignKey(&Products.ShopID)
	b.Column(&Products.Title).Length(100)
	b.Check("products_price", "price >= 0")
	b.Index(&Products.ShopID).And(&Products.Title).Unique()
}

// Configure implements ant's model configuration.
func (Label) Configure(b *ant.ModelBuilder[Label]) {
	ant.GenerateKey(b, &Labels.ID, uuid.New)
	b.Column(&Labels.Text).Length(50)
}

// Configure implements ant's model configuration.
func (Visit) Configure(b *ant.ModelBuilder[Visit]) {
	b.CompositeKey(ant.F(&Visits.ShopID), ant.F(&Visits.Day))
}
