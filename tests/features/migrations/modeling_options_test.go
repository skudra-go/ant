package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// Receipt takes its numbers from a sequence that counts in tens.
type Receipt struct {
	ID     int64
	Number int64
}

func (Receipt) Configure(b *ant.ModelBuilder[Receipt]) {
	b.Column(&Receipts.Number).
		Sequence("receipt_numbers", ant.StartAt(100), ant.IncrementBy(10))
}

// Receipts is Receipt's probe.
var Receipts = ant.Fields[Receipt]()

// ReceiptDB holds it.
type ReceiptDB struct {
	ant.Context
	Receipts ant.Table[Receipt]
}

func TestSequenceIncrement(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[ReceiptDB](p, "diff", "start")

		require.Contains(
			t,
			p.read("versions/0001_start.up.sql"),
			`CREATE SEQUENCE "receipt_numbers" INCREMENT BY 10 START WITH 100`,
		)

		must[ReceiptDB](p, "up")

		first, second := &Receipt{}, &Receipt{}
		db := open[ReceiptDB](p)
		require.NoError(t, db.Receipts.Insert(t.Context(), first))
		require.NoError(t, db.Receipts.Insert(t.Context(), second))
		require.EqualValues(t, 100, first.Number)
		require.EqualValues(t, 110, second.Number)
		require.Contains(t, must[ReceiptDB](p, "drift"), "No drift")
	})
}

// Click is a row in a table split evenly by its key.
type Click struct {
	ID   int64
	Page string
}

func (Click) Configure(b *ant.ModelBuilder[Click]) {
	b.PartitionByHash(ant.F(&Clicks.ID))
}

// Clicks is Click's probe.
var Clicks = ant.Fields[Click]()

// ClickDB holds it.
type ClickDB struct {
	ant.Context
	Clicks ant.Table[Click]
}

func TestHashPartitions(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[ClickDB](p, "diff", "start")

		require.Contains(
			t,
			p.read("versions/0001_start.up.sql"),
			`PARTITION BY HASH ("id")`,
		)

		must[ClickDB](p, "up")
		p.sql(`CREATE TABLE clicks_0 PARTITION OF clicks FOR VALUES WITH (MODULUS 2, REMAINDER 0)`)
		p.sql(`CREATE TABLE clicks_1 PARTITION OF clicks FOR VALUES WITH (MODULUS 2, REMAINDER 1)`)

		db := open[ClickDB](p)
		require.NoError(t, db.Clicks.Insert(t.Context(), &Click{Page: "a"}, &Click{Page: "b"}))

		count, err := db.Clicks.Count(t.Context())
		require.NoError(t, err)
		require.EqualValues(t, 2, count)
		require.Contains(t, must[ClickDB](p, "drift"), "No drift")
	})
}

// Parcel refers to a depot by its code, which no relation has as its key.
type Parcel struct {
	ID        int64
	DepotCode string
}

func (Parcel) Configure(b *ant.ModelBuilder[Parcel]) {
	b.Column(&Parcels.DepotCode).Length(20)

	b.ForeignKey(ant.F(&Parcels.DepotCode)).
		References(ant.F(&Depots.Code)).
		Name("parcels_depot").
		OnUpdate(ant.Cascade).
		NoIndex()
}

// Depot has a unique code.
type Depot struct {
	ID   int64
	Code string
}

func (Depot) Configure(b *ant.ModelBuilder[Depot]) {
	b.Column(&Depots.Code).Length(20)
	b.Index(&Depots.Code).Unique()
}

// Probes.
var (
	Parcels = ant.Fields[Parcel]()
	Depots  = ant.Fields[Depot]()
)

// ParcelDB holds them.
type ParcelDB struct {
	ant.Context
	Depots  ant.Table[Depot]
	Parcels ant.Table[Parcel]
}

func TestForeignKeyOptions(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		must[ParcelDB](p, "diff", "start")
		text := p.read("versions/0001_start.up.sql")
		require.Contains(t, text, p.quoted(`CONSTRAINT "parcels_depot" FOREIGN KEY ("depot_code")`))
		require.Contains(t, text, "ON UPDATE CASCADE")
		require.NotContains(t, text, "parcels_depot_code_idx")

		must[ParcelDB](p, "up")

		ctx := t.Context()
		db := open[ParcelDB](p)
		require.NoError(t, db.Depots.Insert(ctx, &Depot{Code: "old"}))
		require.NoError(t, db.Parcels.Insert(ctx, &Parcel{DepotCode: "old"}))

		_, err := db.Depots.Where(ant.Eq(&Depots.Code, "old")).
			Update(ctx, ant.Set(&Depots.Code, "new"))
		require.NoError(t, err)

		parcel, err := db.Parcels.Single(ctx)
		require.NoError(t, err)
		require.Equal(t, "new", parcel.DepotCode)
		require.Contains(t, must[ParcelDB](p, "drift"), "No drift")
	})
}
