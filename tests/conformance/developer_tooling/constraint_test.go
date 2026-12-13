package developer_tooling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Account has two unique keys, so a conflict has to say which one it hit.
type Account struct {
	ID     int64
	Email  string
	Org    string
	Handle string
	Age    int
	Nick   *string
}

func (Account) Configure(b *ant.ModelBuilder[Account]) {
	b.Column(&Accounts.Email).Unique()
	b.Index(&Accounts.Org).And(&Accounts.Handle).Unique().Name("accounts_org_handle_idx")
	b.Check("accounts_age_check", "age >= 0")
	b.Column(&Accounts.Nick).NotNull()
}

// Grant refers to an Account.
type Grant struct {
	ID        int64
	AccountID int64
	Account   *Account
}

func (Grant) Configure(b *ant.ModelBuilder[Grant]) {
	b.BelongsTo(&Grants.Account).ForeignKey(&Grants.AccountID)
}

var (
	Accounts = ant.Fields[Account]()
	Grants   = ant.Fields[Grant]()
)

// ConstraintDB holds Account and Grant.
type ConstraintDB struct {
	ant.Context
	Accounts ant.Table[Account]
	Grants   ant.Table[Grant]
}

// A violation names the constraint it broke where the database says, so a
// handler can answer "email already taken" without reading driver errors, and
// lists the columns where the database lists them instead (SQLite). Neither
// carries the value the database may quote in its own message (#302).
func TestConformanceConstraintNameAndColumns(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[ConstraintDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		nick := "n"
		require.NoError(t, db.Accounts.Insert(ctx, &Account{
			Email:  "ann@example.com",
			Org:    "acme",
			Handle: "ann",
			Nick:   &nick,
		}))

		sqlite := target.Dialect.Name() == "sqlite"

		cases := []struct {
			name    string
			err     error
			kind    func(error) bool
			want    string
			columns []string
		}{
			{
				name: "unique column",
				err: db.Accounts.Insert(ctx, &Account{
					Email:  "ann@example.com",
					Org:    "acme",
					Handle: "other",
					Nick:   &nick,
				}),
				kind:    ant.IsUniqueViolation,
				want:    "accounts_email_key",
				columns: []string{"email"},
			},
			{
				name: "unique index",
				err: db.Accounts.Insert(ctx, &Account{
					Email:  "bob@example.com",
					Org:    "acme",
					Handle: "ann",
					Nick:   &nick,
				}),
				kind:    ant.IsUniqueViolation,
				want:    "accounts_org_handle_idx",
				columns: []string{"org", "handle"},
			},
			{
				name: "check",
				err: db.Accounts.Insert(ctx, &Account{
					Email:  "cid@example.com",
					Org:    "acme",
					Handle: "cid",
					Age:    -1,
					Nick:   &nick,
				}),
				kind: ant.IsCheckViolation,
				want: "accounts_age_check",
			},
			{
				name: "foreign key",
				err:  db.Grants.Insert(ctx, &Grant{AccountID: 999999}),
				kind: ant.IsForeignKeyViolation,
				want: "grants_account_id_fkey",
			},
		}

		for _, c := range cases {
			require.Error(t, c.err, c.name)
			require.True(t, c.kind(c.err), "%s: %v", c.name, c.err)

			name := ant.ConstraintName(c.err)
			columns := ant.ConstraintColumns(c.err)

			switch {
			case sqlite && c.columns != nil:
				// SQLite names no unique constraint, only its columns.
				require.Empty(t, name, c.name)
				require.Equal(t, c.columns, columns, c.name)
			case sqlite && c.name == "foreign key":
				// SQLite says only "FOREIGN KEY constraint failed".
				require.Empty(t, name, c.name)
				require.Empty(t, columns, c.name)
			default:
				require.Equal(t, c.want, name, "%s: %v", c.name, c.err)
			}

			require.NotContains(t, name, "@example.com", c.name)

			for _, col := range columns {
				require.NotContains(t, col, "@example.com", c.name)
			}
		}

		// A NOT NULL failure names its column where the database does.
		err = db.Accounts.Insert(
			ctx,
			&Account{Email: "dee@example.com", Org: "acme", Handle: "dee"},
		)
		require.True(t, ant.IsNotNullViolation(err), "%v", err)
		require.Equal(t, []string{"nick"}, ant.ConstraintColumns(err), "%v", err)

		// Anything that is not a violation has neither.
		require.Empty(t, ant.ConstraintName(ant.ErrNotFound))
		require.Empty(t, ant.ConstraintColumns(ant.ErrNotFound))
		require.Empty(t, ant.ConstraintName(nil))
	})
}
