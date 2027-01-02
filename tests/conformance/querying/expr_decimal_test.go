package querying

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type Offer struct {
	ID    int64
	Price decimal.NullDecimal
	Base  decimal.Decimal
	Label decimal.Decimal
}

func (Offer) Configure(b *ant.ModelBuilder[Offer]) {
	b.Column(&Offers.Label).Type("varchar(40)")
}

type OffersDB struct {
	ant.Context

	Offers ant.Table[Offer]
}

var Offers = ant.Fields[Offer]()

func openOffers(t *testing.T, target testdb.Target) (*OffersDB, []int64) {
	t.Helper()

	db, err := ant.Open[OffersDB](t.Context(), target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	var ids []int64

	for _, price := range []string{"100", "", "10.5", "7.25"} {
		offer := &Offer{Base: decimal.NewFromInt(2), Label: decimal.NewFromInt(1)}

		if price != "" {
			offer.Price = null(price)
		}

		require.NoError(t, db.Offers.Insert(t.Context(), offer))
		ids = append(ids, offer.ID)
	}

	return db, ids
}

func null(text string) decimal.NullDecimal {
	return decimal.NewNullDecimal(decimal.RequireFromString(text))
}

// The driver binds a decimal as text. Beside a column the database reads it as a number,
// but the result of a CASE or a COALESCE was text: 100 came before 9, and no price was
// over 9, with no error.
func TestConformanceDecimalsInExpressions(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, ids := openOffers(t, target)

		// Each gives 100, 9, 10.5 and 7.25, in the order of the rows.
		exprs := map[string]ant.Expr[decimal.NullDecimal]{
			"Coalesce": ant.Coalesce(&Offers.Price, null("9")),
			"Case with a column": ant.Case[decimal.NullDecimal]().
				When(ant.IsNull(&Offers.Price), null("9")).
				ElseExpr(ant.Col(&Offers.Price)),
			"Case of values": ant.Case[decimal.NullDecimal]().
				When(ant.Eq(&Offers.ID, ids[0]), null("100")).
				When(ant.Eq(&Offers.ID, ids[1]), null("9")).
				When(ant.Eq(&Offers.ID, ids[2]), null("10.5")).
				Else(null("7.25")),
			"Case in a Case": ant.Case[decimal.NullDecimal]().
				When(ant.Eq(&Offers.ID, ids[0]), null("100")).
				ElseExpr(
					ant.Case[decimal.NullDecimal]().
						When(ant.Eq(&Offers.ID, ids[1]), null("9")).
						When(ant.Eq(&Offers.ID, ids[2]), null("10.5")).
						Else(null("7.25")),
				),
		}

		type row struct{ Price decimal.NullDecimal }

		R := ant.Fields[row]()

		for name, e := range exprs {
			t.Run(name, func(t *testing.T) {
				ordered, err := ant.Pluck(ctx, db.Offers.Query().Order(e.Asc()), &Offers.ID)
				require.NoError(t, err)
				require.Equal(t, []int64{ids[3], ids[1], ids[2], ids[0]}, ordered, "Order")

				over, err := ant.Pluck(
					ctx,
					db.Offers.Where(e.Gt(null("9"))).OrderBy(&Offers.ID),
					&Offers.ID,
				)
				require.NoError(t, err)
				require.Equal(t, []int64{ids[0], ids[2]}, over, "Gt")

				read, err := ant.Project[row](
					db.Offers.Query().OrderBy(&Offers.ID),
					ant.IntoExpr(&R.Price, e),
				).All(ctx)
				require.NoError(t, err)

				for i, want := range []string{"100", "9", "10.5", "7.25"} {
					require.Equal(t, want, read[i].Price.Decimal.String())
				}
			})
		}
	})
}

// A CASE of decimals is written to a column, and compared with one. PostgreSQL refused
// both, as the column is a number and the CASE was text.
func TestConformanceDecimalCaseMeetsAColumn(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, ids := openOffers(t, target)

		twos, err := db.Offers.Where(ant.Col(&Offers.Base).EqExpr(
			ant.Case[decimal.Decimal]().
				When(ant.Eq(&Offers.ID, ids[1]), decimal.RequireFromString("2.0")).
				Else(decimal.NewFromInt(7)),
		)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, twos)

		_, err = db.Offers.AllRows().Update(
			ctx,
			ant.SetExpr(&Offers.Price, ant.Case[decimal.NullDecimal]().
				When(ant.Eq(&Offers.ID, ids[1]), null("9.5")).
				Else(null("3"))),
			ant.SetExpr(&Offers.Base, ant.Case[decimal.Decimal]().
				When(ant.Eq(&Offers.ID, ids[1]), decimal.RequireFromString("4.25")).
				ElseExpr(ant.Col(&Offers.Base))),
			// A column that holds the text keeps it as it is given.
			ant.SetExpr(&Offers.Label, ant.Case[decimal.Decimal]().
				When(ant.Eq(&Offers.ID, ids[1]), decimal.RequireFromString("12.5")).
				ElseExpr(ant.Col(&Offers.Label))),
		)
		require.NoError(t, err)

		got, err := db.Offers.Find(ctx, ids[1])
		require.NoError(t, err)
		require.Equal(t, "9.5", got.Price.Decimal.String())
		require.Equal(t, "4.25", got.Base.String())

		labels, err := db.Offers.Where(ant.SQLCond("label = ?", "12.5")).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, labels)
	})
}

// MariaDB added the text of a decimal as a float, so a large amount lost its last digits.
func TestConformanceDecimalArithmeticKeepsItsDigits(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, ids := openOffers(t, target)

		amount, sum, product := "12345678901234567.89", "12345678901234567.9", "13580246791358024.679"

		if target.Dialect.Name() == "sqlite" {
			// SQLite keeps a decimal with a fraction as a float (decision 235).
			amount, sum, product = "1234567.89", "1234567.9", "1358024.679"
		}

		cent := decimal.RequireFromString("0.01")
		price := ant.Col(&Offers.Price)

		for name, c := range map[string]struct {
			set  ant.Assignment
			want string
		}{
			"Inc":   {ant.Inc(&Offers.Price, cent), sum},
			"Dec":   {ant.Dec(&Offers.Price, cent.Neg()), sum},
			"Plus":  {ant.SetExpr(&Offers.Price, price.Plus(null("0.01"))), sum},
			"Minus": {ant.SetExpr(&Offers.Price, price.Minus(null("-0.01"))), sum},
			"Times": {ant.SetExpr(&Offers.Price, price.Times(null("1.1"))), product},
		} {
			first := db.Offers.Where(ant.Eq(&Offers.ID, ids[0]))

			_, err := first.Update(ctx, ant.Set(&Offers.Price, null(amount)))
			require.NoError(t, err)

			_, err = first.Update(ctx, c.set)
			require.NoError(t, err, name)

			got, err := db.Offers.Find(ctx, ids[0])
			require.NoError(t, err)
			require.Equal(t, c.want, got.Price.Decimal.String(), name)
		}
	})
}
