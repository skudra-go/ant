package performance

import (
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type (
	// CursorMoney has a form in the database and none in JSON, where it is {}.
	CursorMoney struct{ cents int64 }

	// CursorCode is stored as text.
	CursorCode struct{ text string }

	// CursorGrade rounds in JSON, for people to read.
	CursorGrade struct{ tenths int64 }

	// CursorSale is ordered by columns of these types.
	CursorSale struct {
		ID     int64
		Amount CursorMoney
		Code   CursorCode
		Grade  CursorGrade
		Tip    *CursorMoney
		Fee    sql.Null[CursorMoney]
	}
)

var CursorSales = ant.Fields[CursorSale]()

func (m CursorMoney) Value() (driver.Value, error) { return m.cents, nil }

func (m *CursorMoney) Scan(src any) error {
	n, ok := src.(int64)
	if !ok {
		return fmt.Errorf("money from %T", src)
	}

	m.cents = n

	return nil
}

func (c CursorCode) Value() (driver.Value, error) { return c.text, nil }

func (c *CursorCode) Scan(src any) error {
	switch src := src.(type) {
	case []byte:
		c.text = string(src)
	case string:
		c.text = src
	default:
		return fmt.Errorf("code from %T", src)
	}

	return nil
}

func (g CursorGrade) Value() (driver.Value, error) { return g.tenths, nil }

func (g *CursorGrade) Scan(src any) error {
	n, ok := src.(int64)
	if !ok {
		return fmt.Errorf("grade from %T", src)
	}

	g.tenths = n

	return nil
}

func (g CursorGrade) MarshalJSON() ([]byte, error) {
	return fmt.Appendf(nil, "%d", g.tenths/10), nil
}

func (g *CursorGrade) UnmarshalJSON(text []byte) error {
	_, err := fmt.Sscan(string(text), &g.tenths)
	g.tenths *= 10

	return err
}

func (CursorSale) Configure(b *ant.ModelBuilder[CursorSale]) {
	b.Table("conf_cursor_sales")
	b.Key(&CursorSales.ID).NotGenerated()
	b.Column(&CursorSales.Amount).Type("bigint")
	b.Column(&CursorSales.Code).Type("varchar(20)")
	b.Column(&CursorSales.Grade).Type("bigint")
	b.Column(&CursorSales.Tip).Type("bigint")
	b.Column(&CursorSales.Fee).Type("bigint")
}

// After pages by a column whose type has a database form of its own and no JSON
// one, or a JSON one that leaves something out. Its cursor held {}, which started
// every page at the zero value: the same page came back forever.
func TestConformanceAfterOrdersByATypeWithNoJSONForm(t *testing.T) {
	type db struct {
		ant.Context
		Sales ant.Table[CursorSale]
	}

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		app, err := ant.Open[db](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { app.Close() })
		require.NoError(t, app.EnsureCreated(ctx))

		want := make([]int64, 6)

		for i := range want {
			n := int64(i + 1)
			want[i] = n

			sale := &CursorSale{
				ID:     n,
				Amount: CursorMoney{n * 100},
				Code:   CursorCode{fmt.Sprintf("code %d", n)},
				Grade:  CursorGrade{10 + n},
			}

			if n > 2 {
				sale.Tip = &CursorMoney{n}
				sale.Fee = sql.Null[CursorMoney]{V: CursorMoney{n}, Valid: true}
			}

			require.NoError(t, app.Sales.Insert(ctx, sale))
		}

		for name, order := range map[string]ant.Sort{
			"no JSON form":     ant.Col(&CursorSales.Amount).Asc(),
			"text":             ant.Col(&CursorSales.Code).Asc(),
			"a rounded JSON":   ant.Col(&CursorSales.Grade).Asc(),
			"a pointer to one": ant.Col(&CursorSales.Tip).Asc().NullsFirst(),
			"sql.Null of one":  ant.Col(&CursorSales.Fee).Asc().NullsFirst(),
		} {
			t.Run(name, func(t *testing.T) {
				var got []int64

				cursor := ""

				for range len(want) {
					page, err := app.Sales.Query().NoTracking().Order(order).After(ctx, cursor, 2)
					require.NoError(t, err)

					for _, s := range page.Items {
						got = append(got, s.ID)
					}

					if cursor = page.Next; cursor == "" {
						break
					}
				}

				require.Equal(t, want, got)
			})
		}

		// A cursor of a changed or foreign query is still the caller's mistake.
		t.Run("a value the type cannot scan", func(t *testing.T) {
			cursor := base64.RawURLEncoding.EncodeToString([]byte(`[{"ant_text":"x"},1]`))
			_, err := app.Sales.Query().OrderBy(&CursorSales.Amount).After(ctx, cursor, 2)
			require.ErrorIs(t, err, ant.ErrCursor)
		})
	})
}
