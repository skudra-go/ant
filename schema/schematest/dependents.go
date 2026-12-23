package schematest

import (
	"github.com/skudra-go/ant/schema"
)

// line is an order line under some column names, with everything that can read
// a column or be on one: a total the database computes, a check that reads the
// price and one that reads the total, a unique constraint and an index on the
// total, and a receipt that refers to it.
type line struct {
	price, total string
	// table is what the orders are called, if not that.
	table string
	// change edits the table once it is made.
	change func(k *kit, t *schema.Table)
}

func (l line) schema(k *kit) *schema.Schema {
	t := lineTable(k, true)
	t.Name = l.name()

	t.Column("price").Name = l.price
	total := t.Column("total")
	total.Name = l.total
	total.Generated = k.d.Quote("qty") + " * " + k.d.Quote(l.price)
	total.Comment = "what the line costs"

	t.Checks = []*schema.Check{
		{Name: prefix + "price_is_positive", Expr: k.d.Quote(l.price) + " >= 0"},
		{Name: prefix + "total_is_small", Expr: k.d.Quote(l.total) + " < 1000"},
	}

	t.Uniques = []*schema.Key{
		{Name: schema.UniqueName(k.d, t.Name, l.total), Columns: []string{l.total}},
	}

	t.Indexes = []*schema.Index{{
		Name:  schema.IndexName(k.d, t.Name, l.total, "qty"),
		Parts: []schema.IndexPart{{Column: l.total}, {Column: "qty"}},
	}}

	if l.change != nil {
		l.change(k, t)
	}

	receipt := &schema.Table{
		Name: receipts,
		Columns: []*schema.Column{
			column[int64](k, "id"),
			column[int64](k, "paid"),
		},
		PrimaryKey: &schema.Key{
			Name:    schema.PrimaryKeyName(k.d, receipts),
			Columns: []string{"id"},
		},
		Indexes: []*schema.Index{{
			Name:  schema.IndexName(k.d, receipts, "paid"),
			Parts: []schema.IndexPart{{Column: "paid"}},
		}},
		ForeignKeys: []*schema.ForeignKey{{
			Name:       schema.ForeignKeyName(k.d, receipts, "paid"),
			Columns:    []string{"paid"},
			RefTable:   t.Name,
			RefColumns: []string{l.total},
		}},
	}

	return tables(t, receipt)
}

func (l line) name() string {
	if l.table == "" {
		return orders
	}

	return l.table
}

// fill writes two lines and a receipt for the first, before a change.
func (l line) fill(k *kit) {
	k.insert(
		orders,
		row{"id": int64(1), "qty": int64(3), l.price: int64(5)},
		row{"id": int64(2), "qty": int64(1), l.price: int64(4)},
	)

	k.insert(receipts, row{"id": int64(1), "paid": int64(15)})
}

// holds checks after a change that the lines kept their values, that the
// database still computes the total, and that both checks still refuse a row.
func (l line) holds(k *kit) {
	k.t.Helper()

	k.rows(
		l.name(),
		row{
			"id":    int64(1),
			"qty":   int64(3),
			l.price: int64(5),
			l.total: int64(15),
		},
		row{
			"id":    int64(2),
			"qty":   int64(1),
			l.price: int64(4),
			l.total: int64(4),
		},
	)

	set := "UPDATE " + k.d.Quote(l.name()) + " SET " + k.d.Quote(l.price) + " = "
	where := " WHERE " + k.d.Quote("id") + " = 2"

	_, err := k.db.ExecContext(k.t.Context(), set+"9"+where)
	k.fatal(err, "change the price")

	k.rows(
		l.name(),
		row{"id": int64(1), l.total: int64(15)},
		row{"id": int64(2), l.total: int64(9)},
	)

	for _, price := range []string{"-1", "1000"} {
		if _, err := k.db.ExecContext(k.t.Context(), set+price+where); err == nil {
			k.t.Fatalf("a check let a price of %s in", price)
		}
	}
}

// dependents change a column that something else reads: a check, a generated
// column, or an index on an expression. Some databases follow a rename through
// all of them, and others refuse it until they are gone.
func dependents() []scenario {
	start := line{price: "price", total: "total"}

	cost := line{price: "cost", total: "total"}
	sum := line{price: "price", total: "sum"}
	both := line{price: "cost", total: "sum"}

	// The new schema of a scenario changes more than names.
	with := func(l line, change func(k *kit, t *schema.Table)) line {
		l.change = change

		return l
	}

	nullable := with(start, func(_ *kit, t *schema.Table) {
		t.Column("price").Nullable = true
		t.Column("total").Nullable = true
	})

	// The base alone may hold NULL, as MySQL and SQL Server let the total stay
	// NOT NULL, and every database lets a total be nullable that never is.
	loose := with(start, func(_ *kit, t *schema.Table) { t.Column("total").Nullable = true })

	retyped := with(cost, func(k *kit, t *schema.Table) {
		t.Column("cost").Type = column[int32](k, "cost").Type
	})

	doubled := with(cost, func(k *kit, t *schema.Table) {
		t.Column("total").Generated = k.d.Quote("cost") + " * " + k.d.Quote("qty") + " + 0"
		t.Checks[0].Expr = k.d.Quote("cost") + " > -1"
	})

	// A check often says in its name which column it is about.
	named := with(both, func(_ *kit, t *schema.Table) {
		t.Checks[0].Name = prefix + "cost_is_positive"
		t.Checks[1].Name = prefix + "sum_is_small"
	})

	spaced := line{price: "Unit price", total: "Line total"}
	respaced := line{price: "Unit cost", total: "Line sum"}
	moved := line{price: "cost", total: "sum", table: prefix + "lines"}

	return []scenario{
		{
			name:    "rename a column that a check, a generated column and its keys depend on",
			needs:   []Feature{Generated},
			renames: []string{orders + ".price=cost"},
			before:  start.schema,
			after:   cost.schema,
			fill:    start.fill,
			check:   cost.holds,
		},
		{
			name:    "rename a generated column",
			needs:   []Feature{Generated},
			renames: []string{orders + ".total=sum"},
			before:  start.schema,
			after:   sum.schema,
			fill:    start.fill,
			check:   sum.holds,
		},
		{
			name:    "rename a column and the generated column that reads it",
			needs:   []Feature{Generated},
			renames: []string{orders + ".price=cost", orders + ".total=sum"},
			before:  start.schema,
			after:   both.schema,
			fill:    start.fill,
			check:   both.holds,
		},
		{
			name:    "rename a column and change its type under a generated column",
			needs:   []Feature{Generated},
			renames: []string{orders + ".price=cost"},
			before:  start.schema,
			after:   retyped.schema,
			fill:    start.fill,
			check: func(k *kit) {
				k.rows(
					orders,
					row{"id": int64(1), "cost": int32(5), "total": int64(15)},
					row{"id": int64(2), "cost": int32(4), "total": int64(4)},
				)
			},
		},
		{
			name:    "rename a column and change what reads it",
			needs:   []Feature{Generated},
			renames: []string{orders + ".price=cost"},
			before:  start.schema,
			after:   doubled.schema,
			fill:    start.fill,
			check:   cost.holds,
		},
		{
			name:    "rename columns with the checks and keys named after them",
			needs:   []Feature{Generated},
			renames: []string{orders + ".price=cost", orders + ".total=sum"},
			before:  start.schema,
			after:   named.schema,
			fill:    start.fill,
			check:   named.holds,
		},
		{
			name:  "rename columns whose names need quotes",
			needs: []Feature{Generated},
			renames: []string{
				orders + `."Unit price"=Unit cost`,
				orders + `."Line total"=Line sum`,
			},
			before: spaced.schema,
			after:  respaced.schema,
			fill:   spaced.fill,
			check:  respaced.holds,
		},
		{
			name:  "rename a table and its columns that something reads",
			needs: []Feature{Generated},
			renames: []string{
				orders + "=" + moved.table,
				orders + ".price=cost",
				orders + ".total=sum",
			},
			before: start.schema,
			after:  moved.schema,
			fill:   start.fill,
			check:  moved.holds,
		},
		{
			name:    "swap the names of two columns that a check and a generated column read",
			needs:   []Feature{Generated},
			renames: []string{orders + ".price=qty", orders + ".qty=price"},
			before:  start.schema,
			after: with(start, func(k *kit, t *schema.Table) {
				t.Column("qty").Name, t.Column("price").Name = "price", "qty"
				t.Column("total").Generated = k.d.Quote("price") + " * " + k.d.Quote("qty")
				t.Checks[0].Expr = k.d.Quote("qty") + " >= 0"
				t.Indexes[0].Parts[1].Column = "price"
				t.Indexes[0].Name = schema.IndexName(k.d, orders, "total", "price")
			}).schema,
			fill: start.fill,
			check: func(k *kit) {
				k.rows(
					orders,
					row{
						"id":    int64(1),
						"qty":   int64(5),
						"price": int64(3),
						"total": int64(15),
					},
					row{
						"id":    int64(2),
						"qty":   int64(4),
						"price": int64(1),
						"total": int64(4),
					},
				)
			},
		},
		{
			name:    "rename a column and store what was generated from it",
			needs:   []Feature{Generated},
			renames: []string{orders + ".price=cost"},
			before:  start.schema,
			after: with(cost, func(_ *kit, t *schema.Table) {
				t.Column("total").Generated = ""
			}).schema,
			fill: start.fill,
			check: func(k *kit) {
				k.insert(
					orders,
					row{
						"id":    int64(3),
						"qty":   int64(1),
						"cost":  int64(1),
						"total": int64(8),
					},
				)

				k.rows(
					orders,
					row{"id": int64(1), "cost": int64(5), "total": int64(15)},
					row{"id": int64(2), "cost": int64(4), "total": int64(4)},
					row{"id": int64(3), "cost": int64(1), "total": int64(8)},
				)
			},
		},
		{
			name:    "rename a column and drop the generated column that reads it",
			needs:   []Feature{Generated},
			renames: []string{orders + ".price=cost"},
			before:  func(k *kit) *schema.Schema { return tables(lineTable(k, true)) },
			after: func(k *kit) *schema.Schema {
				t := lineTable(k, false)
				t.Column("price").Name = "cost"

				return tables(t)
			},
			fill: func(k *kit) {
				k.insert(orders, row{"id": int64(1), "qty": int64(3), "price": int64(5)})
			},
			check: func(k *kit) { k.rows(orders, row{"id": int64(1), "cost": int64(5)}) },
		},
		{
			name:   "allow NULL in a column that a generated column reads",
			needs:  []Feature{Generated},
			before: loose.schema,
			after:  nullable.schema,
			fill:   start.fill,
			check:  start.holds,
		},
		{
			name:   "require a value in a column that a generated column reads",
			needs:  []Feature{Generated},
			before: nullable.schema,
			after:  loose.schema,
			fill:   start.fill,
			check:  start.holds,
		},
		{
			name:   "rename an index on a column that changes its type",
			before: changed(func(k *kit, t *schema.Table) { t.Indexes = ageIndex("by_age") }),
			after: changed(func(k *kit, t *schema.Table) {
				t.Indexes = ageIndex("by_years")
				t.Column("age").Type = column[int64](k, "age").Type
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.rows(
					users,
					row{"id": int64(1), "age": int64(30)},
					row{"id": int64(2), "age": int64(17)},
				)
			},
		},
		{
			name:   "allow NULL in a generated column",
			needs:  []Feature{Generated},
			before: start.schema,
			after:  loose.schema,
			fill:   start.fill,
			check:  start.holds,
		},
		{
			name:    "rename a column that an index on an expression reads",
			needs:   []Feature{ExpressionIndexes},
			renames: []string{users + ".name=title"},
			before: changed(func(k *kit, t *schema.Table) {
				t.Indexes = nameIndexes(k, "name", "upper_name")
			}),
			after: changed(func(k *kit, t *schema.Table) {
				t.Column("name").Name = "title"
				t.Indexes = nameIndexes(k, "title", "upper_title")
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.rows(
					users,
					row{"id": int64(1), "title": "Ann"},
					row{"id": int64(2), "title": "Bob"},
				)
			},
		},
		{
			name:    "rename a column that a partial index reads",
			needs:   []Feature{PartialIndexes},
			renames: []string{users + ".age=years"},
			before: changed(func(k *kit, t *schema.Table) {
				t.Indexes = []*schema.Index{{
					Name:  schema.IndexName(k.d, users, "name"),
					Parts: []schema.IndexPart{{Column: "name"}},
					Where: k.d.Quote("age") + " > 18",
				}}
			}),
			after: changed(func(k *kit, t *schema.Table) {
				t.Column("age").Name = "years"

				t.Indexes = []*schema.Index{{
					Name:  schema.IndexName(k.d, users, "name"),
					Parts: []schema.IndexPart{{Column: "name"}},
					Where: k.d.Quote("years") + " > 18",
				}}
			}),
			fill: twoUsers,
		},
	}
}

func ageIndex(name string) []*schema.Index {
	return []*schema.Index{{Name: prefix + name, Parts: []schema.IndexPart{{Column: "age"}}}}
}

// nameIndexes are two indexes on expressions that read a column. The second is
// unique, and has the name given.
func nameIndexes(k *kit, column, unique string) []*schema.Index {
	return []*schema.Index{
		{
			Name:  prefix + "lower",
			Parts: []schema.IndexPart{{Expr: "lower(" + k.d.Quote(column) + ")"}},
		},
		{
			Name:   prefix + unique,
			Unique: true,
			Parts:  []schema.IndexPart{{Expr: "upper(" + k.d.Quote(column) + ")"}},
		},
	}
}
