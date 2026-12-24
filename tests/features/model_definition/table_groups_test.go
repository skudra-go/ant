package model_definition

import (
	"database/sql"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// A large application can group each domain's tables in a struct of its own,
// embedded in the context or as a named field.
type Bill struct {
	ID    int64
	Total int64
}

type Cust struct {
	ID   int64
	Name string
}

type BillingTables struct {
	Bills ant.Table[Bill]
}

type SalesTables struct {
	Custs ant.Table[Cust]
}

type GroupedDB struct {
	ant.Context
	BillingTables
	Sales SalesTables
}

func TestTableGroups(t *testing.T) {
	const ddl = `
		CREATE TABLE bills (id BIGSERIAL PRIMARY KEY, total BIGINT NOT NULL);
		CREATE TABLE custs (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL)`

	fixture.RunWith(t, ddl, func(t *testing.T, db *GroupedDB) {
		ctx := t.Context()

		require.NoError(t, db.Bills.Insert(ctx, &Bill{Total: 10}))
		require.NoError(t, db.Sales.Custs.Insert(ctx, &Cust{Name: "Ada"}))

		n, err := db.Bills.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n, "an embedded group")

		n, err = db.Sales.Custs.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n, "a named group")

		t.Run("in a transaction and a session", func(t *testing.T) {
			require.NoError(t, db.Tx(ctx, func(tx *GroupedDB) error {
				_, err := tx.Sales.Custs.Count(ctx)

				return err
			}))

			_, err := ant.Session(db).Bills.Count(ctx)
			require.NoError(t, err)
		})
	})

	t.Run("the schema has every group's tables", func(t *testing.T) {
		s, err := ant.SchemaOf[GroupedDB](postgres.Dialect)
		require.NoError(t, err)

		var names []string

		for _, table := range s.Tables {
			names = append(names, table.Name)
		}

		require.ElementsMatch(t, []string{"bills", "custs"}, names)
	})
}

// An unexported Table would be left unbound, and fail at first use with an
// error about something else.
type hiddenTables struct {
	Custs ant.Table[Cust]
}

type HiddenFieldDB struct {
	ant.Context
	custs ant.Table[Cust]
}

type HiddenGroupDB struct {
	ant.Context
	sales hiddenTables
}

func TestUnexportedTablesAreRefused(t *testing.T) {
	_, err := ant.Wrap[HiddenFieldDB](postgres.Dialect, nil)
	require.ErrorIs(t, err, ant.ErrBadSchema)
	require.ErrorContains(t, err, "custs")

	_, err = ant.Wrap[HiddenGroupDB](postgres.Dialect, nil)
	require.ErrorIs(t, err, ant.ErrBadSchema)
	require.ErrorContains(t, err, "sales.Custs")

	_, err = ant.SchemaOf[HiddenFieldDB](postgres.Dialect)
	require.ErrorIs(t, err, ant.ErrBadSchema)

	var (
		_ = HiddenFieldDB{}.custs
		_ = HiddenGroupDB{}.sales
	)
}

// ant makes a new context struct for each session and transaction, and fills no
// pointer in it. Tables behind one panicked at first use, and the schema left them
// out, so the next migration dropped them (#692).
type (
	EmbeddedPointerDB struct {
		ant.Context
		*BillingTables
	}

	NamedPointerDB struct {
		ant.Context
		Sales *SalesTables
	}

	UnexportedPointerDB struct {
		ant.Context
		sales *SalesTables
	}

	ShopTables struct {
		Sales *SalesTables
	}

	PointerInGroupDB struct {
		ant.Context
		Shop ShopTables
	}

	PointerChain struct {
		*BillingTables
	}

	PointerChainDB struct {
		ant.Context
		All *PointerChain
	}

	GroupInPointer struct {
		Billing BillingTables
	}

	GroupInPointerDB struct {
		ant.Context
		All *GroupInPointer
	}
)

func TestTablesBehindAPointerAreRefused(t *testing.T) {
	_ = UnexportedPointerDB{}.sales

	for _, c := range []struct {
		name  string
		check func(*testing.T) []error
		want  []string
	}{
		{"embedded", refusals[EmbeddedPointerDB], []string{"BillingTables.Bills", "declare it as model_definition.BillingTables"}},
		{"named", refusals[NamedPointerDB], []string{"Sales.Custs", "declare it as model_definition.SalesTables"}},
		{"unexported", refusals[UnexportedPointerDB], []string{"sales.Custs"}},
		{"in a group", refusals[PointerInGroupDB], []string{"Shop.Sales.Custs"}},
		{"in a struct that embeds a pointer", refusals[PointerChainDB], []string{"All.BillingTables.Bills"}},
		{"in a group behind a pointer", refusals[GroupInPointerDB], []string{"All.Billing.Bills"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, err := range c.check(t) {
				require.ErrorIs(t, err, ant.ErrBadSchema)

				for _, want := range c.want {
					require.ErrorContains(t, err, want)
				}
			}
		})
	}
}

type (
	PointerContextDB struct {
		*ant.Context
		Custs ant.Table[Cust]
	}

	BaseDB struct {
		ant.Context
	}

	PointerBaseDB struct {
		*BaseDB
		Custs ant.Table[Cust]
	}

	pointerContext struct {
		*ant.Context
	}

	DeepPointerDB struct {
		pointerContext
		Custs ant.Table[Cust]
	}

	InterfaceDB struct {
		ant.Handle
		Custs ant.Table[Cust]
	}
)

func TestAContextBehindAPointerIsRefused(t *testing.T) {
	for _, c := range []struct {
		name  string
		check func(*testing.T) []error
		want  string
	}{
		{
			"the context",
			refusals[PointerContextDB],
			"model_definition.PointerContextDB embeds *ant.Context, a pointer that nothing fills: embed ant.Context",
		},
		{
			"a struct that embeds it",
			refusals[PointerBaseDB],
			"model_definition.PointerBaseDB embeds *model_definition.BaseDB, a pointer that nothing fills: " +
				"embed model_definition.BaseDB",
		},
		{
			"in an embedded struct",
			refusals[DeepPointerDB],
			"model_definition.pointerContext embeds *ant.Context",
		},
		{
			"an interface",
			refusals[InterfaceDB],
			"model_definition.InterfaceDB embeds ant.Handle, an interface that nothing fills: embed ant.Context",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, err := range c.check(t) {
				require.ErrorIs(t, err, ant.ErrNoContext)
				require.ErrorContains(t, err, c.want)
			}
		})
	}
}

// refusals returns what each way in says to a context struct.
func refusals[DB any](t *testing.T) []error {
	t.Helper()

	_, opened := ant.Open[DB](t.Context(), postgres.Dialect, "")
	_, wrapped := ant.Wrap[DB](postgres.Dialect, nil)
	_, schema := ant.SchemaOf[DB](postgres.Dialect)

	return []error{opened, wrapped, schema}
}

// ReportsDB is a context of its own, opened on another database.
type ReportsDB struct {
	ant.Context
	Bills ant.Table[Bill]
}

// Cache holds a table it was given, which is no group of the context's.
type Cache struct {
	custs *ant.Table[Cust]
	next  *Cache
}

// OwnPointersDB has pointers that are the application's business.
type OwnPointersDB struct {
	ant.Context
	*ReportsDB

	Custs   ant.Table[Cust]
	Log     *slog.Logger
	Pool    *sql.DB
	Replica *ReportsDB
	Parent  *OwnPointersDB
	Cache   *Cache
}

func TestPointersWithNoTablesOfTheContextAreAllowed(t *testing.T) {
	cache := Cache{}
	_, _ = cache.custs, cache.next

	s, err := ant.SchemaOf[OwnPointersDB](postgres.Dialect)
	require.NoError(t, err)
	require.Len(t, s.Tables, 1)
	require.Equal(t, "custs", s.Tables[0].Name)

	db, err := ant.Wrap[OwnPointersDB](postgres.Dialect, nil)
	require.NoError(t, err)
	require.NotNil(t, ant.Session(db))
}
