package model_definition

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Models written with the habits of a generator or another ORM. ant would map
// each of them another way than its author meant, so Open refuses it and says
// what to write.

// Parcel spells its key as protoc-gen-go does. It got a table with no primary
// key, and every row had id 0.
type Parcel struct {
	Id    int64 //nolint:revive // the point of the test
	Label string
}

// Scan has a column that is spelled Id and is no key, and says so.
type Scan struct {
	Id   int64 //nolint:revive // the point of the test
	Gate string
}

func (Scan) Configure(b *ant.ModelBuilder[Scan]) { b.NoKey() }

// Crate names its key itself.
type Crate struct {
	Id    int64 //nolint:revive // the point of the test
	Label string
}

func (Crate) Configure(b *ant.ModelBuilder[Crate]) { b.Key(&Crates.Id) }

// Depot is a table elsewhere, named as GORM and Bun have it.
type Depot struct {
	ID   int64
	Name string
}

func (Depot) TableName() string { return "stock.depots_v1" }

// Yard is shared with GORM, and names the same table for ant.
type Yard struct {
	ID   int64
	Name string
}

func (Yard) TableName() string { return "yards_v1" }

func (Yard) Configure(b *ant.ModelBuilder[Yard]) { b.Table("yards_v1") }

// Dock has a TableName that says what ant does by itself.
type Dock struct{ ID int64 }

func (*Dock) TableName() string { return "docks" }

// Stamp stands for a message protoc-gen-go generated, which has this method.
type Stamp struct {
	Seconds int64
	Nanos   int32
}

func (*Stamp) ProtoReflect() {}

type Delivery struct {
	ID int64
	At *Stamp
}

type TypedDelivery struct {
	ID int64
	At *Stamp
}

func (TypedDelivery) Configure(b *ant.ModelBuilder[TypedDelivery]) {
	b.Column(&TypedDeliveries.At).Type("timestamptz")
}

// Van is a message of plain columns, keyed as protoc-gen-go spells it.
type Van struct {
	Id    int64 //nolint:revive // the point of the test
	Plate string
}

func (*Van) ProtoReflect() {}

type isContact interface{ isContact() }

// Rider is a message with a oneof, which encoding/json can't read back.
type Rider struct {
	Name    string
	Contact isContact `protobuf_oneof:"contact"`
}

func (*Rider) ProtoReflect() {}

type Shift struct {
	ID     int64
	Riders ant.JSON[[]*Rider]
}

// Reading a message is its own business when it has the methods for it.
type ReadsItself struct{ Rider }

func (*ReadsItself) UnmarshalJSON([]byte) error { return nil }

type OwnShift struct {
	ID    int64
	Rider ant.JSON[*ReadsItself]
}

// Date is what OpenAPI generators make of a date.
type Date struct{ time.Time }

type Lease struct {
	ID   int64
	Ends *Date
}

type Coin struct {
	Amount   int64
	Currency string
}

type Statement struct {
	ID    int64
	Total *Coin
}

type Volume struct {
	ID       int64
	AuthorId int64 //nolint:revive // the point of the test
	Author   *Scribe
}

type Scribe struct{ ID int64 }

type Tagged struct {
	ID     int64
	Labels []Scribe `ant:"many2many:tagged_labels"`
}

type Blank struct {
	//lint:ignore U1000 a model whose only field ant doesn't map
	note string
}

var (
	Crates          = ant.Fields[Crate]()
	TypedDeliveries = ant.Fields[TypedDelivery]()
)

type one[T any] struct {
	ant.Context
	Rows ant.Table[T]
}

func TestModelsWithOtherHabitsAreRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		open func(*testing.T) error
		is   error
		want []string
	}{
		{
			"a key spelled Id",
			open[one[Parcel]],
			ant.ErrNoKey,
			[]string{"Parcel.Id is not the key: name it ID, or call b.Key(&...Id)", "b.NoKey()"},
		},
		{
			"a TableName method",
			open[one[Depot]],
			ant.ErrBadSchema,
			[]string{`returns "stock.depots_v1"`, `b.Schema("stock") and b.Table("depots_v1")`},
		},
		{
			"a tag on a table",
			open[struct {
				ant.Context
				Docks ant.Table[Dock] `ant:"piers"`
			}],
			ant.ErrBadSchema,
			[]string{`table Docks has the tag ant:"piers"`, "b.Table("},
		},
		{
			"a protobuf message as a field",
			open[one[Delivery]],
			ant.ErrBadSchema,
			[]string{"Delivery.At: model_definition.Stamp is a protobuf message", "ant.JSON"},
		},
		{
			"a protobuf message given a column type",
			open[one[TypedDelivery]],
			ant.ErrNotColumn,
			[]string{"TypedDelivery.At: model_definition.Stamp is a protobuf message"},
		},
		{
			"a protobuf message with a oneof as a model",
			open[one[Rider]],
			ant.ErrBadSchema,
			[]string{"model_definition.Rider is a protobuf message", "keep a model of your own"},
		},
		{
			"a protobuf message keyed Id",
			open[one[Van]],
			ant.ErrBadSchema,
			[]string{"model_definition.Van is a protobuf message", "keep a model of your own"},
		},
		{
			"a oneof in a JSON column",
			open[one[Shift]],
			ant.ErrBadSchema,
			[]string{"Shift.Riders: Contact is a protobuf oneof", "protojson"},
		},
		{
			"a struct that hides a time",
			open[one[Lease]],
			ant.ErrNoColumnType,
			[]string{"Lease.Ends has Go type *model_definition.Date", "time.Time"},
		},
		{
			"a pointer to a value struct",
			open[one[Statement]],
			ant.ErrNoForeignKey,
			[]string{"if Coin is a value of the row", "ant.JSON[Coin]"},
		},
		{
			"a foreign key spelled Id",
			open[one[Volume]],
			ant.ErrNoForeignKey,
			[]string{"looked for Volume.AuthorID", "Volume.AuthorId is spelled another way"},
		},
		{
			"GORM's many2many tag",
			open[one[Tagged]],
			ant.ErrBadSchema,
			[]string{`b.ManyToMany(&...Labels).Through("tagged_labels")`},
		},
		{
			"a model with no columns",
			open[one[Blank]],
			ant.ErrBadSchema,
			[]string{"Blank has no exported field"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := c.open(t)
			require.ErrorIs(t, err, c.is)

			for _, want := range c.want {
				require.ErrorContains(t, err, want)
			}
		})
	}
}

func TestModelsThatSayWhatTheyMeanOpen(t *testing.T) {
	require.NoError(t, open[one[Scan]](t))
	require.NoError(t, open[one[Yard]](t))
	require.NoError(t, open[one[Dock]](t))
	require.NoError(t, open[one[OwnShift]](t))
	require.NoError(t, open[one[Stamp]](t), "a message of plain columns is a model")
}

// b.Key makes a field of any name the key.
func TestKeyNamesAnotherField(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target testdb.Target) {
		db := fixture.Open[one[Crate]](t, target)
		require.NoError(t, db.EnsureCreated(t.Context()))

		a, b := &Crate{Label: "a"}, &Crate{Label: "b"}
		require.NoError(t, db.Rows.Insert(t.Context(), a))
		require.NoError(t, db.Rows.Insert(t.Context(), b))
		require.NotEqual(t, a.Id, b.Id)

		found, err := db.Rows.Find(t.Context(), b.Id)
		require.NoError(t, err)
		require.Equal(t, "b", found.Label)
	})
}
