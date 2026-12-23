package change_tracking

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Purchase has lines and one receipt, whose rows hold its key.
type Purchase struct {
	ID      int64
	Name    string
	Lines   []PurchaseLine
	Receipt *Receipt
}

type PurchaseLine struct {
	ID         int64
	PurchaseID int64
	Quantity   int
	Note       *string
	Tags       ant.JSON[[]string]
	DueAt      *time.Time
	UpdatedAt  time.Time
	Product    *Product
	ProductID  *int64
}

type Receipt struct {
	ID         int64
	PurchaseID int64
	Code       string
}

type Product struct {
	ID    int64
	Title string
}

type PurchaseDB struct {
	ant.Context
	Purchases ant.Table[Purchase]
	Lines     ant.Table[PurchaseLine]
	Receipts  ant.Table[Receipt]
	Products  ant.Table[Product]
}

var Purchases = ant.Fields[Purchase]()

// A save writes only the foreign key of a row that was put into a relation
// without being loaded. It used to drop the other values, return nil and take
// them for saved (#624).
func TestConformanceUnloadedChildrenLoseNothing(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[PurchaseDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		note := "fragile"
		due := time.Date(2026, 12, 24, 18, 30, 0, 123456000, time.UTC)

		// seed stores a purchase with one line and a receipt, and loads it into a
		// session without them.
		seed := func(t *testing.T) (*PurchaseDB, *Purchase, PurchaseLine, Receipt) {
			t.Helper()

			product := &Product{Title: "lamp"}
			require.NoError(t, db.Products.Insert(ctx, product))

			stored := &Purchase{
				Name: "p",
				Lines: []PurchaseLine{{
					Quantity:  1,
					Note:      &note,
					Tags:      ant.JSON[[]string]{V: []string{"a"}},
					DueAt:     &due,
					ProductID: &product.ID,
				}},
				Receipt: &Receipt{Code: "R1"},
			}
			require.NoError(t, db.Purchases.Insert(ctx, stored))

			session := ant.Session(db)
			purchase, err := session.Purchases.Find(ctx, stored.ID)
			require.NoError(t, err)

			line, err := db.Lines.Find(ctx, stored.Lines[0].ID)
			require.NoError(t, err)

			return session, purchase, *line, *stored.Receipt
		}

		refused := func(t *testing.T, session *PurchaseDB, field string) {
			t.Helper()

			err := session.SaveChanges(ctx)
			require.ErrorIs(t, err, ant.ErrNotTracked)
			require.ErrorContains(t, err, field)

			pending, err := session.HasChanges(ctx)
			require.NoError(t, err)
			require.True(t, pending, "a refused save leaves its changes pending")
		}

		quantity := func(t *testing.T, id int64) int {
			t.Helper()

			line, err := db.Lines.Find(ctx, id)
			require.NoError(t, err)

			return line.Quantity
		}

		t.Run("values that would be lost are refused, by name", func(t *testing.T) {
			session, purchase, line, _ := seed(t)

			for name, given := range map[string]PurchaseLine{
				"Quantity": {ID: line.ID, Quantity: 30},
				"Note":     {ID: line.ID, Note: new(string)},
				"Tags":     {ID: line.ID, Tags: ant.JSON[[]string]{V: []string{"b"}}},
				"DueAt":    {ID: line.ID, DueAt: &time.Time{}},
			} {
				purchase.Lines = []PurchaseLine{given}

				refused(t, session, name)
			}

			require.Equal(t, 1, quantity(t, line.ID))

			// With the foreign key given, nothing at all was written.
			purchase.Lines = []PurchaseLine{
				{ID: line.ID, PurchaseID: purchase.ID, Quantity: 30},
			}

			err := session.SaveChanges(ctx)
			require.ErrorIs(t, err, ant.ErrNotTracked)
		})

		t.Run("a line of another purchase is not taken without its values", func(t *testing.T) {
			_, _, theirs, _ := seed(t)
			session, purchase, _, _ := seed(t)

			loaded, err := session.Purchases.Include(&Purchases.Lines).Find(ctx, purchase.ID)
			require.NoError(t, err)

			loaded.Lines = append(loaded.Lines, PurchaseLine{ID: theirs.ID, Quantity: 30})

			refused(t, session, "Quantity")

			line, err := db.Lines.Find(ctx, theirs.ID)
			require.NoError(t, err)
			require.Equal(t, theirs.PurchaseID, line.PurchaseID)
		})

		// The copy in the slice twice, or beside the loaded row, is compared with
		// what the save writes and not with the row as it was.
		t.Run("a second copy of a loaded row", func(t *testing.T) {
			_, stored, line, _ := seed(t)
			session := ant.Session(db)

			purchase, err := session.Purchases.Include(&Purchases.Lines).Find(ctx, stored.ID)
			require.NoError(t, err)

			purchase.Lines[0].Quantity = 5
			purchase.Lines = append(purchase.Lines, purchase.Lines[0])

			require.NoError(t, session.SaveChanges(ctx))
			require.Equal(t, 5, quantity(t, line.ID))
		})

		t.Run("Include first saves them", func(t *testing.T) {
			_, stored, line, _ := seed(t)
			session := ant.Session(db)

			purchase, err := session.Purchases.Include(&Purchases.Lines).Find(ctx, stored.ID)
			require.NoError(t, err)

			line.Quantity = 30
			purchase.Lines = []PurchaseLine{line}

			require.NoError(t, session.SaveChanges(ctx))
			require.Equal(t, 30, quantity(t, line.ID))
		})

		t.Run("a key alone links the row as it is", func(t *testing.T) {
			_, _, theirs, _ := seed(t)
			session, purchase, _, _ := seed(t)

			purchase.Lines = []PurchaseLine{{ID: theirs.ID}}

			require.NoError(t, session.SaveChanges(ctx))

			line, err := db.Lines.Find(ctx, theirs.ID)
			require.NoError(t, err)
			require.Equal(t, purchase.ID, line.PurchaseID)
			require.Equal(t, 1, line.Quantity)
		})

		t.Run("an unchanged copy loses nothing", func(t *testing.T) {
			_, _, theirs, _ := seed(t)
			session, purchase, mine, _ := seed(t)

			purchase.Lines = []PurchaseLine{mine, theirs}

			require.NoError(t, session.SaveChanges(ctx))

			line, err := db.Lines.Find(ctx, theirs.ID)
			require.NoError(t, err)
			require.Equal(t, purchase.ID, line.PurchaseID)
		})

		t.Run("has-one", func(t *testing.T) {
			session, purchase, _, receipt := seed(t)

			purchase.Receipt = &Receipt{ID: receipt.ID, PurchaseID: purchase.ID, Code: "R2"}
			err := session.SaveChanges(ctx)
			require.ErrorIs(t, err, ant.ErrNotTracked)
			require.ErrorContains(t, err, "Code")

			purchase.Receipt = &Receipt{ID: receipt.ID, Code: "R1"}

			require.NoError(t, session.SaveChanges(ctx))
		})

		t.Run("under a parent the save inserts", func(t *testing.T) {
			_, _, line, _ := seed(t)

			parent := &Purchase{Name: "new", Lines: []PurchaseLine{{ID: line.ID, Quantity: 30}}}
			err := db.Purchases.Insert(ctx, parent)
			require.ErrorIs(t, err, ant.ErrNotTracked)
			require.Zero(t, parent.ID, "the insert is rolled back")

			parent.Lines[0].Quantity = 0
			require.NoError(t, db.Purchases.Insert(ctx, parent))
			require.Equal(t, 1, quantity(t, line.ID))
		})

		// A row that is only referred to is not written, so a copy of it that is
		// out of date, as from a cache, is no reason to refuse the save.
		t.Run("a parent that is only referred to is not checked", func(t *testing.T) {
			session, _, line, _ := seed(t)

			loaded, err := session.Lines.Find(ctx, line.ID)
			require.NoError(t, err)

			other := &Product{Title: "chair"}
			require.NoError(t, db.Products.Insert(ctx, other))

			loaded.Product = &Product{ID: other.ID, Title: "an old title"}

			require.NoError(t, session.SaveChanges(ctx))
			require.Equal(t, other.ID, *loaded.ProductID)
		})
	})
}
