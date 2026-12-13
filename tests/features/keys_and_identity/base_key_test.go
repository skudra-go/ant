package keys_and_identity

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/ids"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Entity is an app's own base struct. Its Configure runs on every model that
// embeds it, so the key generator is said once, not in each model.
type Entity struct {
	ID        uuid.UUID
	CreatedAt time.Time
	UpdatedAt time.Time
}

var Entities = ant.Fields[Entity]()

func (Entity) Configure(b *ant.ModelBuilder[Entity]) {
	ant.GenerateKey(b, &Entities.ID, ids.UUIDv7[uuid.UUID])
}

// Customer needs no Configure for its key.
type Customer struct {
	Entity
	Name string
}

// Invoice has a Configure of its own, which runs after Entity's.
type Invoice struct {
	Entity
	Number string
}

var Invoices = ant.Fields[Invoice]()

func (Invoice) Configure(b *ant.ModelBuilder[Invoice]) { b.Index(&Invoices.Number).Unique() }

type BillingDB struct {
	ant.Context
	Customers ant.Table[Customer]
	Invoices  ant.Table[Invoice]
}

func TestBaseStructKey(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target testdb.Target) {
		db := fixture.Open[BillingDB](t, target)
		ctx := t.Context()
		require.NoError(t, db.EnsureCreated(ctx))

		customer := &Customer{Name: "Ada"}
		require.NoError(t, db.Customers.Insert(ctx, customer))
		require.Equal(t, uuid.Version(7), customer.ID.Version())

		invoice := &Invoice{Number: "2026-001"}
		require.NoError(t, db.Invoices.Insert(ctx, invoice))
		require.NotEqual(t, uuid.Nil, invoice.ID)
	})
}
