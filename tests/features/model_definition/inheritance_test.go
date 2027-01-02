package model_definition

import (
	"bytes"
	"context"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/schema"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Dog and Cat share one table. Go has no inheritance, so each is a plain struct
// that says what its rows hold in the discriminator.
type Dog struct {
	ID    int64
	Kind  string
	Name  string
	Barks *int
}

func (Dog) Configure(b *ant.ModelBuilder[Dog]) {
	b.Table("animals")
	b.Discriminator(&Dogs.Kind, "dog")
}

// Cat shares the table.
type Cat struct {
	ID    int64
	Kind  string
	Name  string
	Lives *int
}

func (Cat) Configure(b *ant.ModelBuilder[Cat]) {
	b.Table("animals")
	b.Discriminator(&Cats.Kind, "cat")
}

// AnimalsDB holds both.
type AnimalsDB struct {
	ant.Context
	Dogs ant.Table[Dog]
	Cats ant.Table[Cat]
}

// Probes.
var (
	Dogs = ant.Fields[Dog]()
	Cats = ant.Fields[Cat]()
)

// Single-table inheritance: inserts set the discriminator, and queries see only
// their own rows.
func TestSingleTableInheritance(t *testing.T) {
	const ddl = `CREATE TABLE animals (id BIGSERIAL PRIMARY KEY, kind TEXT NOT NULL, name TEXT NOT NULL, barks INT, lives INT)`
	fixture.RunWith(t, ddl, func(t *testing.T, db *AnimalsDB) {
		ctx := t.Context()
		require.NoError(t, db.Dogs.Insert(ctx, &Dog{Name: "Rex"}))
		require.NoError(t, db.Cats.Insert(ctx, &Cat{Name: "Tom"}, &Cat{Name: "Kit"}))

		dogs, err := db.Dogs.All(ctx)
		require.NoError(t, err)
		require.Len(t, dogs, 1)
		require.Equal(t, "dog", dogs[0].Kind)

		cats, err := db.Cats.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, cats)
	})
}

// Migrations see one table, with a column only one model declares allowing NULL.
func TestSharedTableSchema(t *testing.T) {
	s, err := ant.SchemaOf[AnimalsDB](postgres.Dialect)
	require.NoError(t, err)
	require.Len(t, s.Tables, 1)
	table := s.Table(schema.Ref{Name: "animals"})
	require.False(t, table.Column("name").Nullable)
	require.True(t, table.Column("barks").Nullable)
	require.True(t, table.Column("lives").Nullable)
}

// Timestamps is meant to be embedded, and brings its index with it.
type Timestamps struct {
	Created int64
}

// ConfigureMixin implements ant.MixinConfigurer.
func (Timestamps) ConfigureMixin(m *ant.Mixin) {
	m.Index("created").Name(m.Table() + "_created_mixin_idx")
	m.Check(m.Table()+"_created_positive", "created >= 0")
}

// Stamped embeds the mixin.
type Stamped struct {
	ID int64
	Timestamps
}

// MixinDB holds it.
type MixinDB struct {
	ant.Context
	Rows ant.Table[Stamped]
}

// A mixin is an embedded struct that brings its configuration along, for what
// many models share. It works by column name, not knowing who embeds it.
func TestMixin(t *testing.T) {
	s, err := ant.SchemaOf[MixinDB](postgres.Dialect)
	require.NoError(t, err)

	table := s.Table(schema.Ref{Name: "stampeds"})
	require.Equal(t, "stampeds_created_mixin_idx", table.Indexes[0].Name)
	require.Equal(t, "stampeds_created_positive", table.Checks[0].Name)
}

// Renamed is named by a strategy.
type Renamed struct {
	RowID    int64 `ant:"column=row_id"`
	FullName string
	Address  struct {
		ZipCode string
	} `ant:"embedded,prefix=addr_"`
}

func (Renamed) Configure(b *ant.ModelBuilder[Renamed]) { b.Key(&Renameds.RowID) }

// Renameds is Renamed's probe.
var Renameds = ant.Fields[Renamed]()

// NamingDB holds it.
type NamingDB struct {
	ant.Context
	Rows ant.Table[Renamed]
}

// A naming strategy can prefix the conventional names. Explicit names stay.
func TestNamingStrategy(t *testing.T) {
	fixture.Serial(t) // the naming is process-wide while it is set

	strategy := ant.WithNaming(ant.Naming{
		Table:  func(_, defaultName string) string { return "tbl_" + defaultName },
		Column: func(_, defaultName string) string { return "col_" + defaultName },
	})

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := context.Background()

		db := fixture.OpenWith[NamingDB](
			t,
			target,
			`CREATE TABLE tbl_renameds (
				row_id BIGSERIAL PRIMARY KEY, col_full_name TEXT NOT NULL, addr_col_zip_code TEXT NOT NULL
			)`,
			strategy,
		)
		// Metadata is global, so the test leaves things as it found them.
		plain, err := ant.Open[NamingDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithNaming(ant.Naming{}),
		)
		require.NoError(t, err)
		require.NoError(t, plain.Close())

		row := &Renamed{FullName: "x"}
		row.Address.ZipCode = "01234"
		require.NoError(t, db.Rows.Insert(ctx, row))
		require.NotZero(t, row.RowID)

		loaded, err := db.Rows.Where(ant.Eq(&Renameds.FullName, "x")).First(ctx)
		require.NoError(t, err)
		require.Equal(t, row.RowID, loaded.RowID)
		require.Equal(t, row.Address, loaded.Address)
	})
}

// Lengthy has strings a convention limits.
type Lengthy struct {
	ID   int64
	Name string
	Note string
}

func (Lengthy) Configure(b *ant.ModelBuilder[Lengthy]) { b.Column(&Lengthies.Note).Type("text") }

// Lengthies is Lengthy's probe.
var Lengthies = ant.Fields[Lengthy]()

// ConventionDB holds it.
type ConventionDB struct {
	ant.Context
	Rows ant.Table[Lengthy]
}

// A convention applies a rule to every model, and Configure can override it.
func TestBulkConvention(t *testing.T) {
	fixture.Serial(t) // conventions are process-wide

	opened := false // once, for the first database: a model is configured once too

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		rule := func(m *ant.ModelConvention) {
			if m.Name() != "Lengthy" {
				return
			}

			for _, f := range m.Fields() {
				if f.Type.Kind() == reflect.String {
					f.SetLength(100)
				}
			}

			opened = true
		}

		fixture.OpenWith[ConventionDB](
			t,
			target,
			`CREATE TABLE lengthies (id BIGSERIAL PRIMARY KEY, name VARCHAR(100), note TEXT)`,
			ant.WithConvention(rule),
		)

		require.True(t, opened)

		// SchemaOf needs no connection, so PostgreSQL's types are read on every
		// database.
		s, err := ant.SchemaOf[ConventionDB](postgres.Dialect)
		require.NoError(t, err)

		table := s.Table(schema.Ref{Name: "lengthies"})
		require.Equal(t, "varchar(100)", table.Column("name").Type)
		require.Equal(t, "text", table.Column("note").Type, "Configure wins")
	})
}

// Prefixed is used by the test below alone.
type Prefixed struct {
	ID   int64
	Name string
}

// PrefixedDB holds it.
type PrefixedDB struct {
	ant.Context
	Rows ant.Table[Prefixed]
}

// One option given twice, as to Open and to the migrate program, is one rule, so
// a rule that is not safe to repeat still runs once on each model.
func TestConventionGivenTwice(t *testing.T) {
	fixture.Serial(t) // conventions are process-wide

	prefix := ant.WithConvention(func(m *ant.ModelConvention) {
		if m.Name() == "Prefixed" {
			m.SetTable("app_" + m.Table())
		}
	})

	s, err := ant.SchemaOf[PrefixedDB](postgres.Dialect, prefix, prefix)
	require.NoError(t, err)
	require.NotNil(t, s.Table(schema.Ref{Name: "app_prefixeds"}))

	_, table, err := ant.TableOf[Prefixed]()
	require.NoError(t, err)
	require.Equal(t, "app_prefixeds", table)
}

// Credential is used by the test below alone.
type Credential struct {
	ID     int64
	Secret string
	Note   string
}

// CredentialDB holds it.
type CredentialDB struct {
	ant.Context
	Rows ant.Table[Credential]
}

// A convention can choose a column's type and keep its values out of logs.
func TestConventionSetsTypeAndSensitive(t *testing.T) {
	fixture.Serial(t) // conventions are process-wide

	rule := ant.WithConvention(func(m *ant.ModelConvention) {
		for _, f := range m.Fields() {
			if m.Name() == "Credential" && f.Name == "Secret" {
				f.SetType("varchar(40)")
				f.SetSensitive()
			}
		}
	})

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		var log bytes.Buffer

		db := fixture.OpenWith[CredentialDB](
			t,
			target,
			`CREATE TABLE credentials (id BIGSERIAL PRIMARY KEY, secret VARCHAR(40) NOT NULL, note TEXT NOT NULL)`,
			rule,
			ant.WithDevelopmentLogger(&log, nil, ant.LogValues()),
		)

		require.NoError(
			t,
			db.Rows.Insert(t.Context(), &Credential{Secret: "hunter2", Note: "shown"}),
		)

		require.Contains(t, log.String(), "shown")
		require.NotContains(t, log.String(), "hunter2")

		s, err := ant.SchemaOf[CredentialDB](postgres.Dialect)
		require.NoError(t, err)

		require.Equal(
			t,
			"varchar(40)",
			s.Table(schema.Ref{Name: "credentials"}).Column("secret").Type,
		)
	})
}
