package model_definition

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/tests/features/fixture"
	"github.com/skudra-go/ant/tests/features/model_definition/modules/auth"
	"github.com/skudra-go/ant/tests/features/model_definition/modules/billing"
)

// By convention a type maps to its plural snake_case name: OrderItem to
// order_items.
type OrderItem struct {
	ID  int64
	Sku string
}

// Configure overrides the convention. Category would otherwise map to
// categories.
type Category struct {
	ID   int64
	Name string
}

func (Category) Configure(b *ant.ModelBuilder[Category]) {
	b.Table("product_groups")
}

type ShopDB struct {
	ant.Context
	OrderItems ant.Table[OrderItem]
	Categories ant.Table[Category]
}

var Categories = ant.Fields[Category]()

// A condition built before the database opens still uses the configured table.
var named = ant.Eq(&Categories.Name, "Tools")

func TestTableName(t *testing.T) {
	ddl := `CREATE TABLE order_items (id BIGSERIAL PRIMARY KEY, sku TEXT NOT NULL);
	        CREATE TABLE product_groups (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL)`
	fixture.RunWith(t, ddl, func(t *testing.T, db *ShopDB) {
		ctx := t.Context()

		t.Run("convention", func(t *testing.T) {
			require.NoError(t, db.OrderItems.Insert(ctx, &OrderItem{Sku: "A1"}))
			items, err := db.OrderItems.All(ctx)
			require.NoError(t, err)
			require.Len(t, items, 1)
		})

		t.Run("override", func(t *testing.T) {
			require.NoError(t, db.Categories.Insert(ctx, &Category{Name: "Tools"}))
			found, err := db.Categories.Where(named).Single(ctx)
			require.NoError(t, err)
			require.Equal(t, "Tools", found.Name)
		})
	})
}

// Two modules can each have an Account. Both would map to accounts by
// convention, which is never meant, so opening the context refuses them and
// names both types. Naming one table with b.Table settles it.
type ModulesDB struct {
	ant.Context
	BillingAccounts ant.Table[billing.Account]
	AuthAccounts    ant.Table[auth.Account]
}

// AccountSecret names the accounts table itself, which splits the table between
// two models on purpose.
type AccountSecret struct {
	ID       int64
	Password string
}

func (AccountSecret) Configure(b *ant.ModelBuilder[AccountSecret]) {
	b.Table("accounts")
}

type SplitDB struct {
	ant.Context
	Accounts ant.Table[auth.Account]
	Secrets  ant.Table[AccountSecret]
}

// Models that share a table through b.Discriminator may share a type name too.
type PlansDB struct {
	ant.Context
	BillingPlans ant.Table[billing.Plan]
	AuthPlans    ant.Table[auth.Plan]
}

// A model reached only through a relation counts when the schema is built.
type Ledger struct {
	ID        int64
	AccountID int64
	Account   *billing.Account
}

type LedgersDB struct {
	ant.Context
	Ledgers  ant.Table[Ledger]
	Accounts ant.Table[auth.Account]
}

func TestSameTypeNameInTwoPackages(t *testing.T) {
	const refused = `models billing.Account and auth.Account both map to table "accounts"`

	t.Run("refused when the context opens", func(t *testing.T) {
		_, err := ant.Wrap[ModulesDB](postgres.Dialect, nil)
		require.ErrorContains(t, err, refused)
		require.ErrorContains(t, err, "b.Table")
	})

	t.Run("refused when the schema is built", func(t *testing.T) {
		_, err := ant.SchemaOf[ModulesDB](postgres.Dialect)
		require.ErrorContains(t, err, refused)

		_, err = ant.SchemaOf[LedgersDB](postgres.Dialect)
		require.ErrorContains(
			t,
			err,
			`auth.Account and billing.Account both map to table "accounts"`,
		)
	})

	t.Run("a table named with b.Table can be shared", func(t *testing.T) {
		_, err := ant.Wrap[SplitDB](postgres.Dialect, nil)
		require.NoError(t, err)

		_, err = ant.SchemaOf[SplitDB](postgres.Dialect)
		require.NoError(t, err)
	})

	t.Run("so can one shared with a discriminator", func(t *testing.T) {
		_, err := ant.Wrap[PlansDB](postgres.Dialect, nil)
		require.NoError(t, err)

		s, err := ant.SchemaOf[PlansDB](postgres.Dialect)
		require.NoError(t, err)
		require.Len(t, s.Tables, 1)
	})
}

// Initialisms keep the shape Go gives them: a plural s or a version digit stays
// with its initialism, and OAuth is one word (#207).
type APIKey struct {
	ID          int64
	UserIDs     []byte
	IPv4Address string
	OAuthToken  string
}

// A generic model is named by its type and its type arguments, without their
// packages: Revision[OrderItem] maps to revision_order_items (#207).
type Revision[T any] struct {
	ID    int64
	Data  ant.JSON[T]
	Notes []RevisionNote
}

// RevisionNote finds its owner by the same name: RevisionOrderItemID.
type RevisionNote struct {
	ID                  int64
	RevisionOrderItemID int64
	Text                string
}

type NamesDB struct {
	ant.Context
	Keys      ant.Table[APIKey]
	Revisions ant.Table[Revision[OrderItem]]
	Notes     ant.Table[RevisionNote]
}

func TestDefaultNames(t *testing.T) {
	s, err := ant.SchemaOf[NamesDB](postgres.Dialect)
	require.NoError(t, err)

	columns := map[string][]string{}

	for _, table := range s.Tables {
		for _, c := range table.Columns {
			columns[table.Name] = append(columns[table.Name], c.Name)
		}
	}

	require.Equal(
		t,
		[]string{"id", "user_ids", "ipv4_address", "oauth_token"},
		columns["api_keys"],
	)

	require.Equal(t, []string{"id", "data"}, columns["revision_order_items"])

	require.Equal(
		t,
		[]string{"id", "revision_order_item_id", "text"},
		columns["revision_notes"],
	)

	for _, table := range s.Tables {
		if table.Name == "revision_notes" {
			require.Len(t, table.ForeignKeys, 1)
			require.Equal(t, "revision_order_items", table.ForeignKeys[0].RefTable)
		}
	}

	// Raw maps columns to fields by these names, so a field such as UserIDs
	// is filled rather than silently left empty.
	ddl := `CREATE TABLE api_keys (id BIGSERIAL PRIMARY KEY, user_ids BYTEA NOT NULL,
		ipv4_address TEXT NOT NULL, oauth_token TEXT NOT NULL)`
	fixture.RunWith(t, ddl, func(t *testing.T, db *NamesDB) {
		require.NoError(t, db.Keys.Insert(
			t.Context(),
			&APIKey{UserIDs: []byte("x"), IPv4Address: "10.0.0.1", OAuthToken: "t"},
		))

		key, err := ant.Raw[APIKey](
			db,
			`SELECT id, user_ids, ipv4_address, oauth_token FROM api_keys`,
		).First(t.Context())
		require.NoError(t, err)
		require.Equal(t, []byte("x"), key.UserIDs)
		require.Equal(t, "10.0.0.1", key.IPv4Address)
		require.Equal(t, "t", key.OAuthToken)
	})
}
