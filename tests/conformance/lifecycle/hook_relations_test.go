package lifecycle

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Parcel runs in its hooks what the ctx carries.
type Parcel struct {
	ID       int64
	Name     string
	SenderID *int64
	Sender   *Sender
	Items    []ParcelItem
	Label    *ParcelLabel
	Stamps   []ParcelStamp
}

// ParcelItem runs its hooks as well, through the parcel it points to.
type ParcelItem struct {
	ID       int64
	ParcelID int64
	SKU      string
	Parcel   *Parcel
}

// ParcelLabel is the one label of a parcel.
type ParcelLabel struct {
	ID       int64
	ParcelID int64
	Text     string
}

// ParcelStamp is on many parcels.
type ParcelStamp struct {
	ID   int64
	Name string
}

// Sender has many parcels.
type Sender struct {
	ID   int64
	Name string
}

// ParcelDB holds them.
type ParcelDB struct {
	ant.Context
	Parcels ant.Table[Parcel]
	Items   ant.Table[ParcelItem]
	Labels  ant.Table[ParcelLabel]
	Stamps  ant.Table[ParcelStamp]
	Senders ant.Table[Sender]
}

var (
	parcels     = ant.Fields[Parcel]()
	parcelItems = ant.Fields[ParcelItem]()
)

func (Parcel) Configure(b *ant.ModelBuilder[Parcel]) {
	b.ManyToMany(&parcels.Stamps).Through("parcel_stamp_links")
}

// parcelHooks is what the hooks of a parcel, and the insert hook of an item, do.
type parcelHooks struct {
	beforeInsert, afterInsert, beforeUpdate, afterUpdate func(ctx context.Context, p *Parcel) error
	item                                                 func(i *ParcelItem)
}

type parcelHooksKey struct{}

func runParcelHook(
	ctx context.Context,
	p *Parcel,
	pick func(h parcelHooks) func(context.Context, *Parcel) error,
) error {
	h, _ := ctx.Value(parcelHooksKey{}).(parcelHooks)

	if run := pick(h); run != nil {
		return run(ctx, p)
	}

	return nil
}

func (p *Parcel) BeforeInsert(ctx context.Context) error {
	return runParcelHook(ctx, p, func(h parcelHooks) func(context.Context, *Parcel) error {
		return h.beforeInsert
	})
}

func (p *Parcel) AfterInsert(ctx context.Context) error {
	return runParcelHook(ctx, p, func(h parcelHooks) func(context.Context, *Parcel) error {
		return h.afterInsert
	})
}

func (p *Parcel) BeforeUpdate(ctx context.Context) error {
	return runParcelHook(ctx, p, func(h parcelHooks) func(context.Context, *Parcel) error {
		return h.beforeUpdate
	})
}

func (p *Parcel) AfterUpdate(ctx context.Context) error {
	return runParcelHook(ctx, p, func(h parcelHooks) func(context.Context, *Parcel) error {
		return h.afterUpdate
	})
}

func (i *ParcelItem) BeforeInsert(ctx context.Context) error {
	if h, _ := ctx.Value(parcelHooksKey{}).(parcelHooks); h.item != nil {
		h.item(i)
	}

	return nil
}

func openParcels(t *testing.T, target testdb.Target) *ParcelDB {
	t.Helper()

	db, err := ant.Open[ParcelDB](t.Context(), target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db
}

func parcelSKUs(t *testing.T, db *ParcelDB, id int64) []string {
	t.Helper()

	skus, err := ant.Pluck(
		t.Context(),
		db.Items.Where(ant.Eq(&parcelItems.ParcelID, id)).OrderBy(&parcelItems.ID),
		&parcelItems.SKU,
	)
	require.NoError(t, err)

	return skus
}

type parcelEdit = func(ctx context.Context, p *Parcel) error

func editing(edit func(p *Parcel)) parcelEdit {
	return func(_ context.Context, p *Parcel) error {
		edit(p)

		return nil
	}
}

// A save takes the rows its relations hold before its hooks run, so a hook that
// changes them is refused. The rows it added were not stored, the others were given no
// key in memory, and the next save inserted them again (#835).
func TestConformanceHookThatChangesARelationIsRefused(t *testing.T) {
	addItem := func(p *Parcel) { p.Items = append(p.Items, ParcelItem{SKU: "shipping"}) }

	inserts := map[string]parcelHooks{
		"BeforeInsert adds to a slice": {beforeInsert: editing(addItem)},
		"BeforeInsert sets a has-one": {
			beforeInsert: editing(func(p *Parcel) {
				p.Label = &ParcelLabel{Text: "fragile"}
			}),
		},
		"BeforeInsert sets a new parent": {
			beforeInsert: editing(func(p *Parcel) {
				p.Sender = &Sender{Name: "late"}
			}),
		},
		"BeforeInsert links a new row": {
			beforeInsert: editing(func(p *Parcel) {
				p.Stamps = append(p.Stamps, ParcelStamp{Name: "late"})
			}),
		},
		"BeforeInsert empties a slice": {beforeInsert: editing(func(p *Parcel) { p.Items = nil })},
		"BeforeInsert takes one out in place": {
			beforeInsert: editing(func(p *Parcel) {
				p.Items = slices.Delete(p.Items, 0, 1)
			}),
		},
		"BeforeInsert copies a slice": {
			beforeInsert: editing(func(p *Parcel) {
				p.Items = slices.Clone(p.Items)
			}),
		},
		"AfterInsert moves a slice": {afterInsert: editing(addItem)},
		"a child's hook adds to its parent": {
			item: func(i *ParcelItem) {
				if i.Parcel != nil {
					i.Parcel.Items = append(i.Parcel.Items, ParcelItem{SKU: "shipping"})
				}
			},
		},
	}

	updates := map[string]parcelHooks{
		"BeforeUpdate adds to a slice": {beforeUpdate: editing(addItem)},
		"BeforeUpdate empties a slice": {beforeUpdate: editing(func(p *Parcel) { p.Items = nil })},
		"BeforeUpdate sorts a slice": {
			beforeUpdate: editing(func(p *Parcel) {
				slices.Reverse(p.Items)
			}),
		},
		"BeforeUpdate clears a has-one": {beforeUpdate: editing(func(p *Parcel) { p.Label = nil })},
		"BeforeUpdate unlinks a row": {
			beforeUpdate: editing(func(p *Parcel) { p.Stamps = nil }),
		},
		"BeforeUpdate sets another parent": {
			beforeUpdate: editing(func(p *Parcel) {
				p.Sender = &Sender{ID: p.Sender.ID + 1, Name: "other"}
			}),
		},
		"AfterUpdate empties a slice": {afterUpdate: editing(func(p *Parcel) { p.Items = nil })},
	}

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		root := openParcels(t, target)
		ctx := t.Context()

		fresh := func() *Parcel {
			p := &Parcel{Name: "new", Items: []ParcelItem{{SKU: "book"}, {SKU: "pen"}}}
			for i := range p.Items {
				p.Items[i].Parcel = p
			}

			return p
		}

		for name, hooks := range inserts {
			hooked := context.WithValue(ctx, parcelHooksKey{}, hooks)

			for path, write := range map[string]func(p *Parcel) error{
				"Insert": func(p *Parcel) error { return root.Parcels.Insert(hooked, p) },
				"SaveChanges": func(p *Parcel) error {
					s := ant.Session(root)
					if err := ant.Add(ctx, s, p); err != nil {
						return err
					}

					return s.SaveChanges(hooked)
				},
				"Tx": func(p *Parcel) error {
					return root.Tx(ctx, func(tx *ParcelDB) error {
						return tx.Parcels.Insert(hooked, p)
					})
				},
			} {
				t.Run(name+"/"+path, func(t *testing.T) {
					p := fresh()
					require.ErrorContains(t, write(p), "changed Parcel.")
					require.Zero(t, p.ID, "the key is taken back")

					parcels, err := root.Parcels.Count(ctx)
					require.NoError(t, err)
					require.Zero(t, parcels)

					items, err := root.Items.Count(ctx)
					require.NoError(t, err)
					require.Zero(t, items)
				})
			}
		}

		for name, hooks := range updates {
			t.Run(name, func(t *testing.T) {
				stored := &Parcel{
					Name:   "old",
					Sender: &Sender{Name: "ann"},
					Items:  []ParcelItem{{SKU: "book"}, {SKU: "pen"}},
					Label:  &ParcelLabel{Text: "fragile"},
					Stamps: []ParcelStamp{{Name: "one"}},
				}
				require.NoError(t, root.Parcels.Insert(ctx, stored))

				s := ant.Session(root)
				p, err := s.Parcels.
					IncludeOne(&parcels.Sender).
					IncludeOne(&parcels.Label).
					Include(&parcels.Stamps).
					Include(&parcels.Items, func(q *ant.Query[ParcelItem]) *ant.Query[ParcelItem] {
						return q.OrderBy(&parcelItems.ID)
					}).
					Find(ctx, stored.ID)
				require.NoError(t, err)

				p.Name = "new"
				p.Items[0].SKU = "novel"

				err = s.SaveChanges(context.WithValue(ctx, parcelHooksKey{}, hooks))
				require.ErrorContains(t, err, "changed Parcel.")
				require.Equal(t, []string{"book", "pen"}, parcelSKUs(t, root, stored.ID))

				read, err := root.Parcels.Find(ctx, stored.ID)
				require.NoError(t, err)
				require.Equal(t, "old", read.Name)
			})
		}
	})
}

// What a hook does to relations that loses nothing stays allowed.
func TestConformanceHookMayReadAndWriteRelatedRows(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		root := openParcels(t, target)
		ctx := t.Context()

		hooked := func(h parcelHooks) context.Context {
			return context.WithValue(ctx, parcelHooksKey{}, h)
		}

		t.Run("write a row of its own", func(t *testing.T) {
			p := &Parcel{Name: "a", Items: []ParcelItem{{SKU: "book"}}}

			require.NoError(t, root.Parcels.Insert(
				hooked(parcelHooks{
					afterInsert: func(ctx context.Context, p *Parcel) error {
						return root.Items.Insert(ctx, &ParcelItem{ParcelID: p.ID, SKU: "shipping"})
					},
				}),
				p,
			))

			require.NotZero(t, p.Items[0].ID)
			require.ElementsMatch(t, []string{"book", "shipping"}, parcelSKUs(t, root, p.ID))
		})

		t.Run("load a relation", func(t *testing.T) {
			stored := &Parcel{
				Name:   "b",
				Sender: &Sender{Name: "ann"},
				Items:  []ParcelItem{{SKU: "book"}, {SKU: "pen"}},
			}
			require.NoError(t, root.Parcels.Insert(ctx, stored))

			s := ant.Session(root)
			p, err := s.Parcels.Find(ctx, stored.ID)
			require.NoError(t, err)

			p.Name = "c"

			require.NoError(t, s.SaveChanges(hooked(parcelHooks{
				beforeUpdate: func(ctx context.Context, p *Parcel) error {
					if err := root.Parcels.Load(ctx, &parcels.Items, p); err != nil {
						return err
					}

					return root.Parcels.LoadOne(ctx, &parcels.Sender, p)
				},
			})))

			require.Len(t, p.Items, 2)
			require.Equal(t, "ann", p.Sender.Name)

			changed, err := s.HasChanges(ctx)
			require.NoError(t, err)
			require.False(t, changed)
			require.Equal(t, []string{"book", "pen"}, parcelSKUs(t, root, p.ID))
		})

		t.Run("change the rows a relation holds", func(t *testing.T) {
			p := &Parcel{Name: "d", Items: []ParcelItem{{SKU: "book"}, {SKU: "pen"}}}

			require.NoError(t, root.Parcels.Insert(
				hooked(parcelHooks{
					beforeInsert: editing(func(p *Parcel) {
						for i := range p.Items {
							p.Items[i].SKU += "!"
						}
					}),
				}),
				p,
			))

			require.Equal(t, []string{"book!", "pen!"}, parcelSKUs(t, root, p.ID))
		})

		t.Run("an After hook adds the first row, for the next save", func(t *testing.T) {
			s := ant.Session(root)
			p := &Parcel{Name: "e"}
			require.NoError(t, ant.Add(ctx, s, p))

			require.NoError(t, s.SaveChanges(hooked(parcelHooks{
				afterInsert: editing(func(p *Parcel) {
					p.Items = append(p.Items, ParcelItem{SKU: "shipping"})
				}),
			})))

			require.NoError(t, s.SaveChanges(ctx))
			require.Equal(t, []string{"shipping"}, parcelSKUs(t, root, p.ID))
		})

		t.Run("InsertOnly leaves relations alone", func(t *testing.T) {
			p := &Parcel{Name: "f"}

			require.NoError(t, root.Parcels.InsertOnly(
				hooked(parcelHooks{
					beforeInsert: editing(func(p *Parcel) {
						p.Items = append(p.Items, ParcelItem{SKU: "shipping"})
					}),
				}),
				p,
			))

			require.Empty(t, parcelSKUs(t, root, p.ID))
		})
	})
}

// shippingInterceptor adds an item to each new parcel it is shown.
type shippingInterceptor struct{}

func (shippingInterceptor) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	return ctx, nil
}

func (shippingInterceptor) After(context.Context, *ant.Statement, ant.Outcome) {}

func (shippingInterceptor) SavingChanges(_ context.Context, changes []ant.Change) error {
	for _, c := range changes {
		if p, ok := c.Entity.(*Parcel); ok {
			p.Items = append(p.Items, ParcelItem{SKU: "shipping"})
		}
	}

	return nil
}

// An interceptor and the Saving event are shown the entities once the save took their
// rows, as a hook is.
func TestConformanceInterceptorThatChangesARelationIsRefused(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		openParcels(t, target)

		ctx := t.Context()

		for name, option := range map[string]ant.Option{
			"interceptor": ant.WithInterceptor(shippingInterceptor{}),
			"event": ant.WithEvents(ant.Events{
				Saving: func(ctx context.Context, changes []ant.Change) {
					_ = shippingInterceptor{}.SavingChanges(ctx, changes)
				},
			}),
		} {
			t.Run(name, func(t *testing.T) {
				db, err := ant.Open[ParcelDB](ctx, target.Dialect, target.DSN, option)
				require.NoError(t, err)

				defer db.Close()

				p := &Parcel{Name: "a", Items: []ParcelItem{{SKU: "book"}}}
				require.ErrorContains(t, db.Parcels.Insert(ctx, p), "changed Parcel.Items")

				n, err := db.Parcels.Count(ctx)
				require.NoError(t, err)
				require.Zero(t, n)
			})
		}
	})
}

// Driver has a licence whose key is the driver's own.
type Driver struct {
	ID      int64
	Name    string
	License *License
	Badges  []Badge
}

// License is keyed by its driver.
type License struct {
	DriverID int64
	Number   string
}

// Badge is keyed by its driver and a number.
type Badge struct {
	DriverID int64
	Number   int64
	Text     string
}

// DriverDB holds them.
type DriverDB struct {
	ant.Context
	Drivers  ant.Table[Driver]
	Licenses ant.Table[License]
	Badges   ant.Table[Badge]
}

var (
	drivers  = ant.Fields[Driver]()
	licenses = ant.Fields[License]()
	badges   = ant.Fields[Badge]()
)

func (License) Configure(b *ant.ModelBuilder[License]) {
	b.Key(&licenses.DriverID).NotGenerated()
}

func (Badge) Configure(b *ant.ModelBuilder[Badge]) {
	b.CompositeKey(ant.F(&badges.DriverID), ant.F(&badges.Number))
}

func (Driver) Configure(b *ant.ModelBuilder[Driver]) {
	b.HasOne(&drivers.License).ForeignKey(&licenses.DriverID)
}

// BeforeUpdate gives the driver what its ctx says.
func (d *Driver) BeforeUpdate(ctx context.Context) error {
	if give, ok := ctx.Value(parcelHooksKey{}).(func(*Driver)); ok {
		give(d)
	}

	return nil
}

// A row that has its parent's key for its own says nothing of whether it is stored. One
// that a hook gives to a loaded relation is refused, and one in a relation that was not
// loaded is looked for by the next save.
func TestConformanceHookThatGivesARowKeyedByItsParent(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[DriverDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)

		defer db.Close()

		require.NoError(t, db.EnsureCreated(ctx))

		license := func(d *Driver) { d.License = &License{DriverID: d.ID, Number: "1"} }

		badge := func(d *Driver) {
			d.Badges = append(d.Badges, Badge{DriverID: d.ID, Number: 2, Text: "late"})
		}

		stored := &Driver{Name: "ann", Badges: []Badge{{Number: 1, Text: "first"}}}
		require.NoError(t, db.Drivers.Insert(ctx, stored))

		s := ant.Session(db)
		d, err := s.Drivers.Include(&drivers.Badges).Find(ctx, stored.ID)
		require.NoError(t, err)

		d.Name = "bob"
		err = s.SaveChanges(context.WithValue(ctx, parcelHooksKey{}, badge))
		require.ErrorContains(t, err, "changed Driver.Badges")

		s = ant.Session(db)
		d, err = s.Drivers.Find(ctx, stored.ID)
		require.NoError(t, err)

		d.Name = "bob"

		require.NoError(t, s.SaveChanges(context.WithValue(ctx, parcelHooksKey{}, license)))
		require.NoError(t, s.SaveChanges(ctx))

		l, err := db.Licenses.Find(ctx, stored.ID)
		require.NoError(t, err)
		require.Equal(t, "1", l.Number)
	})
}
