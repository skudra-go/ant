package migrations

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// A new NOT NULL column on a table with rows fills them with a value its Go
// type reads back. JSON stored as text, and a UUID in char(36), got '' and
// every old row failed to load (#471).

type InvoiceV1 struct {
	ID     int64
	Number string
}

func (InvoiceV1) Configure(b *ant.ModelBuilder[InvoiceV1]) { b.Table("invoices") }

type InvoiceV1DB struct {
	ant.Context
	Invoices ant.Table[InvoiceV1]
}

type InvoiceV2 struct {
	ID     int64
	Number string
	Meta   ant.JSON[map[string]int]
	Ref    uuid.UUID
}

func (InvoiceV2) Configure(b *ant.ModelBuilder[InvoiceV2]) { b.Table("invoices") }

type InvoiceV2DB struct {
	ant.Context
	Invoices ant.Table[InvoiceV2]
}

func TestRequiredColumnFillsReadableValues(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		must[InvoiceV1DB](p, "diff", "start")
		must[InvoiceV1DB](p, "up")
		p.sql("INSERT INTO invoices (number) VALUES ('A-1'), ('A-2')")

		must[InvoiceV2DB](p, "diff", "add_meta")
		must[InvoiceV2DB](p, "up")

		db, err := ant.Open[InvoiceV2DB](t.Context(), p.target.Dialect, p.target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		rows, err := db.Invoices.OrderBy(&InvoiceV2s.ID).All(t.Context())
		require.NoError(t, err)
		require.Len(t, rows, 2)
		require.Nil(t, rows[0].Meta.V, "the old rows read as JSON null")
	})
}

var InvoiceV2s = ant.Fields[InvoiceV2]()
