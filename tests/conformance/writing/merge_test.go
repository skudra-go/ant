package writing

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceMerge(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		source := ant.Values(app, fixture.Wanted{Name: "alice", Rank: 41})
		merge := ant.Merge(&app.Users, source, ant.EqCol(&fixture.Users.Name, &fixture.Wanteds.Name)).
			WhenMatched(ant.SetExpr(&fixture.Users.Age, ant.Col(&fixture.Wanteds.Rank)))
		changed, err := merge.Exec(ctx)

		if !fixture.Has(target, dialect.Merge) {
			require.ErrorIs(t, err, ant.ErrUnsupported)

			return
		}

		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		alice, err := app.Users.NoTracking().Where(ant.Eq(&fixture.Users.Name, "alice")).First(ctx)
		require.NoError(t, err)
		require.Equal(t, 41, alice.Age)

		// An inserted row gets its timestamps, as from Insert.
		_, err = ant.Merge(&app.Users, ant.Values(app, fixture.Wanted{Name: "dora", Rank: 22}), ant.EqCol(&fixture.Users.Name, &fixture.Wanteds.Name)).
			WhenNotMatched(
				ant.Into(&fixture.Users.Name, &fixture.Wanteds.Name),
				ant.Into(&fixture.Users.Email, &fixture.Wanteds.Name),
				ant.Into(&fixture.Users.Age, &fixture.Wanteds.Rank),
			).
			Exec(ctx)
		require.NoError(t, err)

		dora, err := app.Users.NoTracking().Where(ant.Eq(&fixture.Users.Name, "dora")).First(ctx)
		require.NoError(t, err)
		require.False(t, dora.CreatedAt.IsZero())
		require.True(t, dora.UpdatedAt.Equal(dora.CreatedAt))
	})
}

// A row of the other kind matches the same source key. Neither a conditional
// update nor an unconditional delete may change it or count it as written.
func TestConformanceMergeRespectsDiscriminator(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.Merge) {
			t.Skip("no MERGE on " + target.Name)
		}

		db := openAnimals(t, target)
		ctx := t.Context()
		require.NoError(t, db.Dogs.Insert(ctx, &ShareDog{Name: "Sam"}))
		require.NoError(t, db.Cats.Insert(ctx, &ShareCat{Name: "Sam"}))

		source := ant.Values(db, fixture.Wanted{Name: "Sam", Rank: 1})
		match := ant.Merge(&db.Dogs, source, ant.EqCol(&ShareDogs.Name, &fixture.Wanteds.Name))
		changed, err := match.WhenMatchedIf(ant.Eq(&fixture.Wanteds.Rank, 0), ant.Set(&ShareDogs.Name, "Skip")).
			Exec(ctx)
		require.NoError(t, err)
		require.Zero(t, changed)

		changed, err = match.WhenMatchedIf(ant.Eq(&fixture.Wanteds.Rank, 1), ant.Set(&ShareDogs.Name, "Rex")).
			Exec(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		dog, err := db.Dogs.NoTracking().First(ctx)
		require.NoError(t, err)
		require.Equal(t, "Rex", dog.Name)

		source = ant.Values(db, fixture.Wanted{Name: "Rex"}, fixture.Wanted{Name: "Sam"})
		changed, err = ant.Merge(&db.Dogs, source, ant.EqCol(&ShareDogs.Name, &fixture.Wanteds.Name)).
			WhenMatched().
			Delete().
			Exec(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		cat, err := db.Cats.NoTracking().First(ctx)
		require.NoError(t, err)
		require.NotNil(t, cat)
		require.Equal(t, "Sam", cat.Name)

		// The cat holds this key, so the dog is not found, and is not made
		// either: the row matches, and the action leaves it alone.
		source = ant.Values(db, fixture.Wanted{Name: "Sam"})
		changed, err = ant.Merge(&db.Dogs, source, ant.EqCol(&ShareDogs.Name, &fixture.Wanteds.Name)).
			WhenMatched().
			Delete().
			WhenNotMatched(ant.Into(&ShareDogs.Name, &fixture.Wanteds.Name)).
			Exec(ctx)
		require.NoError(t, err)
		require.Zero(t, changed)
	})
}

// MergeDog and MergeCat share a table, told apart by kind.
type MergeDog struct {
	ID   int64
	Kind string
	Name string
}

func (MergeDog) Configure(b *ant.ModelBuilder[MergeDog]) {
	b.Table("merge_pets")
	b.Discriminator(&MergeDogs.Kind, "dog")
}

type MergeCat struct {
	ID   int64
	Kind string
	Name string
}

func (MergeCat) Configure(b *ant.ModelBuilder[MergeCat]) {
	b.Table("merge_pets")
	b.Discriminator(&MergeCats.Kind, "cat")
}

// MergeProduct is soft-deleted.
type MergeProduct struct {
	ID        int64
	SKU       string
	Status    string
	DeletedAt ant.DeletedAt
}

func (MergeProduct) Configure(b *ant.ModelBuilder[MergeProduct]) { b.Table("merge_products") }

var (
	MergeDogs     = ant.Fields[MergeDog]()
	MergeCats     = ant.Fields[MergeCat]()
	MergeProducts = ant.Fields[MergeProduct]()
)

type MergeFiltersDB struct {
	ant.Context
	Dogs     ant.Table[MergeDog]
	Cats     ant.Table[MergeCat]
	Products ant.Table[MergeProduct]
	Labels   ant.Table[MergeLabel]
}

// openMergeFilters makes the tables and opens a context over them, or skips
// where the database has no MERGE.
func openMergeFilters(t *testing.T, target testdb.Target) *MergeFiltersDB {
	t.Helper()

	if !fixture.Has(target, dialect.Merge) {
		t.Skip("no MERGE on " + target.Name)
	}

	ctx := t.Context()

	for _, stmt := range []string{
		`CREATE TABLE merge_pets (id ` + fixture.Serials[target.Name] +
			`, kind VARCHAR(20) NOT NULL, name VARCHAR(50) NOT NULL)`,
		`CREATE TABLE merge_products (id ` + fixture.Serials[target.Name] +
			`, sku VARCHAR(20) NOT NULL UNIQUE, status VARCHAR(20) NOT NULL, deleted_at ` +
			fixture.Timestamps[target.Name] + ` NULL)`,
	} {
		_, err := target.DB.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}

	db, err := ant.Open[MergeFiltersDB](ctx, target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	return db
}

// A merge through a discriminated model matches only its own kind's rows: the
// cat named like the source row is neither renamed nor deleted (#458).
func TestConformanceMergeLeavesOtherKindsAlone(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openMergeFilters(t, target)
		ctx := t.Context()

		tom := &MergeCat{Name: "Tom"}
		require.NoError(t, db.Cats.Insert(ctx, tom))

		rex := &MergeDog{Name: "Tom"}
		require.NoError(t, db.Dogs.Insert(ctx, rex))

		source := ant.Values(db, fixture.Wanted{Name: "Tom", Rank: 1})

		n, err := ant.Merge(&db.Dogs, source, ant.EqCol(&MergeDogs.Name, &fixture.Wanteds.Name)).
			WhenMatched(ant.Set(&MergeDogs.Name, "Rex")).
			Exec(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n, "only the dog")

		cat, err := db.Cats.Find(ctx, tom.ID)
		require.NoError(t, err)
		require.Equal(t, "Tom", cat.Name)

		_, err = ant.Merge(
			&db.Dogs,
			ant.Values(db, fixture.Wanted{Name: "cat", Rank: 1}),
			ant.EqCol(&MergeDogs.Kind, &fixture.Wanteds.Name),
		).WhenMatched().Delete().Exec(ctx)
		require.NoError(t, err)

		_, err = db.Cats.Find(ctx, tom.ID)
		require.NoError(t, err, "a delete through Dogs leaves the cat")
	})
}

// A merge through a soft-deleted model leaves deleted rows alone, and its
// Delete is a soft delete, as Query.Delete is (#380).
func TestConformanceMergeKeepsSoftDeletes(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openMergeFilters(t, target)
		ctx := t.Context()

		gone := &MergeProduct{SKU: "MUG-1", Status: "old"}
		live := &MergeProduct{SKU: "CUP-1", Status: "old"}

		require.NoError(t, db.Products.Insert(ctx, gone))
		require.NoError(t, db.Products.Insert(ctx, live))

		_, err := db.Products.Where(ant.Eq(&MergeProducts.ID, gone.ID)).Delete(ctx)
		require.NoError(t, err)

		feed := ant.Values(
			db,
			fixture.Wanted{Name: "MUG-1", Rank: 1},
			fixture.Wanted{Name: "CUP-1", Rank: 2},
		)

		n, err := ant.Merge(&db.Products, feed, ant.EqCol(&MergeProducts.SKU, &fixture.Wanteds.Name)).
			WhenMatched(ant.Set(&MergeProducts.Status, "in stock")).
			Exec(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n, "only the live product")

		deleted, err := db.Products.WithDeleted().
			Where(ant.Eq(&MergeProducts.ID, gone.ID)).
			First(ctx)
		require.NoError(t, err)
		require.Equal(t, "old", deleted.Status)
		require.True(t, deleted.DeletedAt.Valid)

		_, err = ant.Merge(&db.Products, feed, ant.EqCol(&MergeProducts.SKU, &fixture.Wanteds.Name)).
			WhenMatchedIf(ant.Eq(&fixture.Wanteds.Rank, 2)).
			Delete().
			Exec(ctx)
		require.NoError(t, err)

		all, err := db.Products.WithDeleted().OrderBy(&MergeProducts.ID).All(ctx)
		require.NoError(t, err)
		require.Len(t, all, 2, "the merge's delete keeps the row")
		require.True(t, all[1].DeletedAt.Valid, "and soft-deletes it")

		count, err := db.Products.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, count)
	})
}

// MergeLabel reads the products' table, and may not write it.
type MergeLabel struct {
	ID  int64
	SKU string
}

func (MergeLabel) Configure(b *ant.ModelBuilder[MergeLabel]) {
	b.View("merge_products")
}

// MergeLabels is MergeLabel's probe.
var MergeLabels = ant.Fields[MergeLabel]()

// A merge that cannot be right is refused before it runs, as every other write
// in bulk is: one into a read-only model, and one whose matched clause nothing
// narrows, which would change or delete every row the model's queries see.
func TestConformanceMergeRefusals(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openMergeFilters(t, target)
		ctx := t.Context()

		require.NoError(t, db.Products.Insert(
			ctx,
			&MergeProduct{SKU: "MUG-1", Status: "old"},
			&MergeProduct{SKU: "CUP-1", Status: "old"},
		))

		source := ant.Values(db, fixture.Wanted{Name: "MUG-1", Rank: 1})
		sameSKU := ant.EqCol(&MergeProducts.SKU, &fixture.Wanteds.Name)
		rename := ant.Set(&MergeProducts.Status, "new")

		refused := []struct {
			name string
			run  func() (int64, error)
			want error
			text string
		}{
			{
				name: "a read-only model",
				want: ant.ErrReadOnly,
				run: func() (int64, error) {
					return ant.Merge(&db.Labels, source, ant.EqCol(&MergeLabels.SKU, &fixture.Wanteds.Name)).
						WhenMatched(ant.Set(&MergeLabels.SKU, "x")).
						Exec(ctx)
				},
			},
			{
				name: "no condition, with a delete",
				want: ant.ErrNoCondition,
				run: func() (int64, error) {
					return ant.Merge(&db.Products, source).WhenMatched().Delete().Exec(ctx)
				},
			},
			{
				name: "a condition every row meets",
				want: ant.ErrNoCondition,
				run: func() (int64, error) {
					return ant.Merge(&db.Products, source, ant.And(), ant.NotIn(&MergeProducts.ID)).
						WhenMatchedIf(ant.And(), rename).
						Exec(ctx)
				},
			},
			{
				name: "a second clause nothing narrows",
				want: ant.ErrNoCondition,
				run: func() (int64, error) {
					return ant.Merge(&db.Products, source).
						WhenMatchedIf(sameSKU, rename).
						WhenMatched().
						Delete().
						Exec(ctx)
				},
			},
			{
				name: "itself as the source",
				text: "a source other than MergeProduct",
				run: func() (int64, error) {
					return ant.Merge(&db.Products, db.Products.Query(), sameSKU).
						WhenMatched(rename).
						Exec(ctx)
				},
			},
			{
				name: "a source that failed",
				want: ant.ErrThenWithoutOrder,
				run: func() (int64, error) {
					return ant.Merge(&db.Products, source.ThenBy(&fixture.Wanteds.Rank), sameSKU).
						WhenMatched(rename).
						Exec(ctx)
				},
			},
			{
				name: "a condition that is no column",
				want: ant.ErrNotProbe,
				run: func() (int64, error) {
					return ant.Merge(&db.Products, source, ant.Eq(new(string), "x")).
						WhenMatched(rename).
						Exec(ctx)
				},
			},
			// Only the column's name goes into the statement, so a field of
			// another model wrote the column it shares a name with (#852).
			{
				name: "an assignment to a field of another model",
				want: ant.ErrWrongModel,
				text: "MergeLabel.SKU is not a field of MergeProduct, so Merger.WhenMatched cannot use it",
				run: func() (int64, error) {
					return ant.Merge(&db.Products, source, sameSKU).
						//antvet:ignore a field of another model, on purpose: the test checks the error
						WhenMatched(ant.Set(&MergeLabels.SKU, "x")).
						Exec(ctx)
				},
			},
			{
				name: "a conditional assignment to a field of another model",
				want: ant.ErrWrongModel,
				text: "so Merger.WhenMatchedIf cannot use it",
				run: func() (int64, error) {
					return ant.Merge(&db.Products, source, sameSKU).
						//antvet:ignore a field of another model, on purpose: the test checks the error
						WhenMatchedIf(ant.Eq(&fixture.Wanteds.Rank, 1), rename, ant.Set(&MergeLabels.SKU, "x")).
						Exec(ctx)
				},
			},
			{
				name: "a mapping to a field of another model",
				want: ant.ErrWrongModel,
				text: "MergeLabel.SKU is not a field of MergeProduct, so Merger.WhenNotMatched cannot use it",
				run: func() (int64, error) {
					return ant.Merge(&db.Products, ant.Values(db, fixture.Wanted{Name: "PEN-1", Rank: 1}), sameSKU).

						//antvet:ignore a field of another model, on purpose: the test checks the error
						WhenNotMatched(ant.Into(&MergeLabels.SKU, &fixture.Wanteds.Name)).
						Exec(ctx)
				},
			},
			{
				name: "a mapping that is no column",
				want: ant.ErrNotProbe,
				run: func() (int64, error) {
					return ant.Merge(&db.Products, source, sameSKU).
						WhenNotMatched(ant.Into(&MergeProducts.SKU, new(string))).
						Exec(ctx)
				},
			},
		}

		for _, r := range refused {
			t.Run(r.name, func(t *testing.T) {
				n, err := r.run()
				require.Error(t, err)
				require.Zero(t, n)

				if r.want != nil {
					require.ErrorIs(t, err, r.want)
				}

				require.ErrorContains(t, err, r.text)

				old, err := db.Products.Where(ant.Eq(&MergeProducts.Status, "old")).Count(ctx)
				require.NoError(t, err)
				require.EqualValues(t, 2, old, "nothing changed")

				same, err := db.Products.Where(ant.In(&MergeProducts.SKU, "MUG-1", "CUP-1")).
					Count(ctx)
				require.NoError(t, err)
				require.EqualValues(t, 2, same, "nothing renamed")

				total, err := db.Products.Count(ctx)
				require.NoError(t, err)
				require.EqualValues(t, 2, total, "nothing inserted")
			})
		}

		t.Run("a clause with a condition of its own runs", func(t *testing.T) {
			n, err := ant.Merge(&db.Products, source).WhenMatchedIf(sameSKU, rename).Exec(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})
	})
}

// Several clauses may update or delete, and a row gets the first that fits, also on
// SQL Server, which takes one update and one delete in a MERGE.
func TestConformanceMergeTakesTheFirstClauseThatFits(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openMergeFilters(t, target)
		ctx := t.Context()
		tom := &MergeCat{Name: "Tom"}

		require.NoError(t, db.Cats.Insert(ctx, tom))

		var (
			wanted []fixture.Wanted
			names  = []string{"a", "b", "c", "d", "e", "f"}
		)

		for i, name := range names {
			require.NoError(t, db.Dogs.Insert(ctx, &MergeDog{Name: name}))
			wanted = append(wanted, fixture.Wanted{Name: name, Rank: i})
		}

		rank := &fixture.Wanteds.Rank

		n, err := ant.Merge(
			&db.Dogs,
			ant.Values(db, append(wanted, fixture.Wanted{Name: "new"})...),
			ant.EqCol(&MergeDogs.Name, &fixture.Wanteds.Name),
		).
			WhenMatchedIf(ant.Eq(rank, 0), ant.Set(&MergeDogs.Name, "first")).
			WhenMatchedIf(ant.Lt(rank, 2)).Delete().
			WhenMatchedIf(ant.Lt(rank, 4), ant.SetExpr(&MergeDogs.Name, ant.Upper(&MergeDogs.Name))).
			WhenMatchedIf(ant.Eq(rank, 3)).Delete().
			WhenMatchedIf(ant.Eq(rank, 4)).Delete().
			WhenNotMatched(ant.Into(&MergeDogs.Name, &fixture.Wanteds.Name)).
			Exec(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 6, n)

		dogs, err := ant.Pluck(ctx, db.Dogs.OrderBy(&MergeDogs.ID), &MergeDogs.Name)
		require.NoError(t, err)
		require.Equal(t, []string{"first", "C", "D", "f", "new"}, dogs)
	})
}
