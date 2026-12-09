package schematest

import (
	"time"

	"github.com/skudra-go/ant/schema"
)

// Table names, all starting with prefix.
const (
	users  = prefix + "users"
	posts  = prefix + "posts"
	people = prefix + "people"
	orders = prefix + "orders"
)

// usersTable is the table most scenarios start from: a key the database fills,
// a name, an email that is unique, and an age.
func usersTable(k *kit) *schema.Table {
	id := column[int64](k, "id")
	id.Identity = true

	t := &schema.Table{
		Name: users,
		Columns: []*schema.Column{
			id,
			column[string](k, "name", schema.Facets{Length: 100}),
			column[string](k, "email", schema.Facets{Length: 200}),
			column[int32](k, "age"),
		},
	}

	t.PrimaryKey = &schema.Key{Name: schema.PrimaryKeyName(k.d, users), Columns: []string{"id"}}

	t.Uniques = []*schema.Key{
		{Name: schema.UniqueName(k.d, users, "email"), Columns: []string{"email"}},
	}

	return t
}

// postsTable belongs to a user, and goes when the user does.
func postsTable(k *kit) *schema.Table {
	id := column[int64](k, "id")
	id.Identity = true

	return &schema.Table{
		Name: posts,
		Columns: []*schema.Column{
			id,
			column[int64](k, "user_id"),
			column[string](k, "title", schema.Facets{Length: 100}),
		},
		PrimaryKey: &schema.Key{Name: schema.PrimaryKeyName(k.d, posts), Columns: []string{"id"}},
		Indexes: []*schema.Index{{
			Name:  schema.IndexName(k.d, posts, "user_id"),
			Parts: []schema.IndexPart{{Column: "user_id"}},
		}},
		ForeignKeys: []*schema.ForeignKey{{
			Name:       schema.ForeignKeyName(k.d, posts, "user_id"),
			Columns:    []string{"user_id"},
			RefTable:   users,
			RefColumns: []string{"id"},
			OnDelete:   "CASCADE",
		}},
	}
}

// tables makes a schema of the tables.
func tables(list ...*schema.Table) *schema.Schema {
	return &schema.Schema{Format: schema.Format, Tables: list}
}

// changed returns usersTable as change leaves it.
func changed(change func(k *kit, t *schema.Table)) func(k *kit) *schema.Schema {
	return func(k *kit) *schema.Schema {
		t := usersTable(k)
		change(k, t)

		return tables(t)
	}
}

func plain(k *kit) *schema.Schema { return tables(usersTable(k)) }

// two users, Ann and Bob.
func twoUsers(k *kit) {
	k.insert(
		users,
		row{"name": "Ann", "email": "ann@example.com", "age": int32(30)},
		row{"name": "Bob", "email": "bob@example.com", "age": int32(17)},
	)
}

func withoutColumn(t *schema.Table, name string) {
	for i, c := range t.Columns {
		if c.Name == name {
			t.Columns = append(t.Columns[:i:i], t.Columns[i+1:]...)

			return
		}
	}
}

func scenarios() []scenario {
	return []scenario{
		{
			name:   "create tables",
			before: func(*kit) *schema.Schema { return tables() },
			after: func(k *kit) *schema.Schema {
				return tables(usersTable(k), postsTable(k))
			},
			check: func(k *kit) {
				twoUsers(k)
				k.insert(posts, row{"user_id": int64(2), "title": "Hello"})

				k.rows(users,
					row{"id": int64(1), "name": "Ann"},
					row{"id": int64(2), "name": "Bob"},
				)

				k.rows(posts, row{"id": int64(1), "user_id": int64(2), "title": "Hello"})
			},
		},
		{
			name:   "add a nullable column",
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				bio := column[string](k, "bio")
				bio.Nullable = true
				t.Columns = append(t.Columns, bio)
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.rows(
					users,
					row{"id": int64(1), "name": "Ann"},
					row{"id": int64(2), "name": "Bob"},
				)
			},
		},
		{
			name:   "add a required column, which fills the rows there with its zero value",
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Columns = append(
					t.Columns,
					column[int64](k, "points"),
					column[string](k, "nick", schema.Facets{Length: 50}),
				)
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.rows(users,
					row{"id": int64(1), "points": int64(0), "nick": ""},
					row{"id": int64(2), "points": int64(0), "nick": ""},
				)
			},
		},
		{
			name:   "add a column with a default, which fills the rows there",
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				active := column[bool](k, "active")
				active.Default = k.d.Literal(true)
				t.Columns = append(t.Columns, active)
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.rows(
					users,
					row{"id": int64(1), "active": true},
					row{"id": int64(2), "active": true},
				)
			},
		},
		{
			name: "drop a column",
			before: changed(func(k *kit, t *schema.Table) {
				bio := column[string](k, "bio", schema.Facets{Length: 100})
				bio.Nullable = true
				t.Columns = append(t.Columns, bio)
			}),
			after: plain,
			fill:  twoUsers,
			check: func(k *kit) {
				k.rows(
					users,
					row{"id": int64(1), "name": "Ann"},
					row{"id": int64(2), "name": "Bob"},
				)
			},
		},
		{
			name:    "rename a column, keeping its values",
			before:  plain,
			renames: []string{users + ".name=full_name"},
			after: changed(func(k *kit, t *schema.Table) {
				t.Columns[1].Name = "full_name"
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.rows(
					users,
					row{"id": int64(1), "full_name": "Ann"},
					row{"id": int64(2), "full_name": "Bob"},
				)
			},
		},
		{
			name:    "rename a table, keeping its rows",
			before:  plain,
			renames: []string{users + "=" + people},
			after: func(k *kit) *schema.Schema {
				t := usersTable(k)
				t.Name = people
				t.PrimaryKey.Name = schema.PrimaryKeyName(k.d, people)
				t.Uniques[0].Name = schema.UniqueName(k.d, people, "email")

				return tables(t)
			},
			fill: twoUsers,
			check: func(k *kit) {
				k.rows(
					people,
					row{"id": int64(1), "name": "Ann"},
					row{"id": int64(2), "name": "Bob"},
				)
			},
		},
		{
			name:   "change the types of columns, keeping their values",
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Columns[1] = column[string](k, "name", schema.Facets{Length: 200})
				t.Columns[3] = column[int64](k, "age")
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.rows(users,
					row{"id": int64(1), "name": "Ann", "age": int64(30)},
					row{"id": int64(2), "name": "Bob", "age": int64(17)},
				)
			},
		},
		{
			name: "require a value in a column that held one in every row",
			before: changed(func(k *kit, t *schema.Table) {
				t.Columns[3].Nullable = true
			}),
			after: plain,
			fill:  twoUsers,
			check: func(k *kit) {
				k.rows(
					users,
					row{"id": int64(1), "age": int32(30)},
					row{"id": int64(2), "age": int32(17)},
				)
			},
		},
		{
			name:   "allow NULL in a column",
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Columns[3].Nullable = true
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.insert(users, row{"name": "Cid", "email": "cid@example.com"})

				k.rows(users,
					row{"id": int64(1), "name": "Ann"},
					row{"id": int64(2), "name": "Bob"},
					row{"id": int64(3), "name": "Cid"},
				)
			},
		},
		{
			name:   "give a column a default",
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Columns[3].Default = k.d.Literal(int64(18))
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.insert(users, row{"name": "Cid", "email": "cid@example.com"})

				k.rows(users,
					row{"id": int64(1), "age": int32(30)},
					row{"id": int64(2), "age": int32(17)},
					row{"id": int64(3), "age": int32(18)},
				)
			},
		},
		{
			name: "drop a column's default",
			before: changed(func(k *kit, t *schema.Table) {
				t.Columns[3].Default = k.d.Literal(int64(18))
			}),
			after: plain,
			fill:  twoUsers,
			check: func(k *kit) {
				k.rows(
					users,
					row{"id": int64(1), "age": int32(30)},
					row{"id": int64(2), "age": int32(17)},
				)
			},
		},
		{
			name:   "move a unique constraint to other columns",
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Uniques = []*schema.Key{{
					Name:    schema.UniqueName(k.d, users, "name", "age"),
					Columns: []string{"name", "age"},
				}}
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.insert(users, row{"name": "Ann", "email": "ann@example.com", "age": int32(31)})

				k.rows(users,
					row{"id": int64(1), "age": int32(30)},
					row{"id": int64(2), "age": int32(17)},
					row{"id": int64(3), "age": int32(31)},
				)
			},
		},
		{
			name:   "rename a unique constraint",
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Uniques[0].Name = prefix + "email_must_differ"
			}),
			fill: twoUsers,
		},
		{
			name:   "add indexes",
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Indexes = []*schema.Index{
					{
						Name:  schema.IndexName(k.d, users, "name"),
						Parts: []schema.IndexPart{{Column: "name"}},
					},
					{
						Name:   schema.IndexName(k.d, users, "age", "name"),
						Parts:  []schema.IndexPart{{Column: "age"}, {Column: "name"}},
						Unique: true,
					},
				}
			}),
			fill: twoUsers,
		},
		{
			name: "drop and rename indexes",
			before: changed(func(k *kit, t *schema.Table) {
				t.Indexes = []*schema.Index{
					{
						Name:  schema.IndexName(k.d, users, "name"),
						Parts: []schema.IndexPart{{Column: "name"}},
					},
					{
						Name:  schema.IndexName(k.d, users, "age"),
						Parts: []schema.IndexPart{{Column: "age"}},
					},
				}
			}),
			after: changed(func(k *kit, t *schema.Table) {
				t.Indexes = []*schema.Index{
					{Name: prefix + "by_name", Parts: []schema.IndexPart{{Column: "name"}}},
				}
			}),
			fill: twoUsers,
		},
		{
			name:   "add a descending index",
			needs:  []Feature{DescendingIndexes},
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Indexes = []*schema.Index{{
					Name:  schema.IndexName(k.d, users, "age", "name"),
					Parts: []schema.IndexPart{{Column: "age", Desc: true}, {Column: "name"}},
				}}
			}),
			fill: twoUsers,
		},
		{
			name:   "add a partial index",
			needs:  []Feature{PartialIndexes},
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Indexes = []*schema.Index{{
					Name:  schema.IndexName(k.d, users, "name"),
					Parts: []schema.IndexPart{{Column: "name"}},
					Where: k.d.Quote("age") + " >= 18",
				}}
			}),
			fill: twoUsers,
		},
		{
			name:   "add an index on an expression",
			needs:  []Feature{ExpressionIndexes},
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Indexes = []*schema.Index{{
					Name:  schema.IndexName(k.d, users, "lower_email"),
					Parts: []schema.IndexPart{{Expr: "lower(" + k.d.Quote("email") + ")"}},
				}}
			}),
			fill: twoUsers,
		},
		{
			name:   "add a check, and drop it",
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Checks = []*schema.Check{
					{Name: prefix + "age_is_positive", Expr: k.d.Quote("age") + " >= 0"},
				}
			}),
			fill: twoUsers,
			check: func(k *kit) {
				query := "INSERT INTO " + k.d.Quote(
					users,
				) + " (" + k.d.List(
					[]string{"name", "email", "age"},
				) +
					") VALUES (" + k.d.Literal(
					"Neg",
				) + ", " + k.d.Literal(
					"neg@example.com",
				) + ", -1)"

				if _, err := k.db.ExecContext(k.t.Context(), query); err == nil {
					k.t.Fatal("the check let a negative age in")
				}
			},
		},
		{
			name: "drop a check",
			before: changed(func(k *kit, t *schema.Table) {
				t.Checks = []*schema.Check{
					{Name: prefix + "age_is_positive", Expr: k.d.Quote("age") + " >= 0"},
				}
			}),
			after: plain,
			fill:  twoUsers,
		},
		{
			name: "add a foreign key to a table with rows",
			before: func(k *kit) *schema.Schema {
				p := postsTable(k)
				p.ForeignKeys = nil

				return tables(usersTable(k), p)
			},
			after: func(k *kit) *schema.Schema { return tables(usersTable(k), postsTable(k)) },
			fill: func(k *kit) {
				twoUsers(k)
				k.insert(posts, row{"user_id": int64(1), "title": "First"})
			},
			check: func(k *kit) {
				query := "DELETE FROM " + k.d.Quote(users) + " WHERE " + k.d.Quote("id") + " = 1"
				_, err := k.db.ExecContext(k.t.Context(), query)
				k.fatal(err, "%s", query)
				k.count(posts, 0)
			},
		},
		{
			name:   "drop a foreign key",
			before: func(k *kit) *schema.Schema { return tables(usersTable(k), postsTable(k)) },
			after: func(k *kit) *schema.Schema {
				p := postsTable(k)
				p.ForeignKeys = nil

				return tables(usersTable(k), p)
			},
			fill: func(k *kit) {
				twoUsers(k)
				k.insert(posts, row{"user_id": int64(1), "title": "First"})
			},
			check: func(k *kit) {
				k.insert(posts, row{"user_id": int64(99), "title": "Orphan"})
				k.count(posts, 2)
			},
		},
		{
			name: "change a table that other tables refer to, keeping their rows and the key",
			before: func(k *kit) *schema.Schema {
				return tables(usersTable(k), postsTable(k))
			},
			after: func(k *kit) *schema.Schema {
				u := usersTable(k)
				u.Columns[1] = column[string](k, "name", schema.Facets{Length: 150})

				u.Checks = []*schema.Check{
					{Name: prefix + "age_is_positive", Expr: k.d.Quote("age") + " >= 0"},
				}

				return tables(u, postsTable(k))
			},
			fill: func(k *kit) {
				twoUsers(k)

				k.insert(
					posts,
					row{"user_id": int64(1), "title": "First"},
					row{"user_id": int64(2), "title": "Second"},
				)
			},
			check: func(k *kit) {
				k.rows(posts,
					row{"id": int64(1), "user_id": int64(1), "title": "First"},
					row{"id": int64(2), "user_id": int64(2), "title": "Second"},
				)

				query := "INSERT INTO " + k.d.Quote(
					posts,
				) + " (" + k.d.List(
					[]string{"user_id", "title"},
				) +
					") VALUES (99, " + k.d.Literal(
					"Orphan",
				) + ")"

				if _, err := k.db.ExecContext(k.t.Context(), query); err == nil {
					k.t.Fatal("the foreign key let a post of no user in")
				}

				k.insert(users, row{"name": "Cid", "email": "cid@example.com", "age": int32(5)})

				k.rows(users,
					row{"id": int64(1), "name": "Ann"},
					row{"id": int64(2), "name": "Bob"},
					row{"id": int64(3), "name": "Cid"},
				)
			},
		},
		{
			name: "make several changes to one table at once",
			before: changed(func(k *kit, t *schema.Table) {
				bio := column[string](k, "bio", schema.Facets{Length: 100})
				bio.Nullable = true
				t.Columns = append(t.Columns, bio)
			}),
			after: changed(func(k *kit, t *schema.Table) {
				t.Columns[3] = column[int64](k, "age")
				t.Columns[3].Default = k.d.Literal(int64(0))
				t.Columns = append(t.Columns, column[int64](k, "points"))

				t.Checks = []*schema.Check{
					{Name: prefix + "points_are_positive", Expr: k.d.Quote("points") + " >= 0"},
				}

				t.Indexes = []*schema.Index{
					{
						Name:  schema.IndexName(k.d, users, "points"),
						Parts: []schema.IndexPart{{Column: "points"}},
					},
				}
			}),
			fill: twoUsers,
			check: func(k *kit) {
				k.rows(users,
					row{
						"id":     int64(1),
						"name":   "Ann",
						"age":    int64(30),
						"points": int64(0),
					},
					row{
						"id":     int64(2),
						"name":   "Bob",
						"age":    int64(17),
						"points": int64(0),
					},
				)
			},
		},
		{
			name: "give a table a primary key",
			before: changed(func(k *kit, t *schema.Table) {
				t.PrimaryKey = nil
				t.Columns[0] = column[int64](k, "id")
			}),
			after: changed(func(k *kit, t *schema.Table) {
				t.Columns[0] = column[int64](k, "id")
			}),
			fill: func(k *kit) {
				k.insert(users,
					row{
						"id":    int64(1),
						"name":  "Ann",
						"email": "ann@example.com",
						"age":   int32(30),
					},
					row{
						"id":    int64(2),
						"name":  "Bob",
						"email": "bob@example.com",
						"age":   int32(17),
					},
				)
			},
			check: func(k *kit) {
				k.rows(
					users,
					row{"id": int64(1), "name": "Ann"},
					row{"id": int64(2), "name": "Bob"},
				)
			},
		},
		{
			name:   "drop a table",
			before: func(k *kit) *schema.Schema { return tables(usersTable(k), postsTable(k)) },
			after:  plain,
			fill: func(k *kit) {
				twoUsers(k)
				k.insert(posts, row{"user_id": int64(1), "title": "First"})
			},
			check: func(k *kit) {
				k.rows(
					users,
					row{"id": int64(1), "name": "Ann"},
					row{"id": int64(2), "name": "Bob"},
				)
			},
		},
		{
			name: "quote names that need it everywhere",
			before: func(k *kit) *schema.Schema {
				return tables(oddTable(k, false))
			},
			after: func(k *kit) *schema.Schema {
				return tables(oddTable(k, true))
			},
			fill: func(k *kit) {
				k.insert(prefix+`Odd "Name"`, row{`Key Column`: int64(1), `Some "Value"`: "x"})
			},
			check: func(k *kit) {
				k.rows(prefix+`Odd "Name"`, row{`Key Column`: int64(1), `Some "Value"`: "x"})
			},
		},
		{
			name:   "hold the values of each Go type",
			before: func(*kit) *schema.Schema { return tables() },
			after:  func(k *kit) *schema.Schema { return tables(valuesTable(k)) },
			check: func(k *kit) {
				stamp := time.Date(2026, 12, 9, 10, 11, 12, 0, time.UTC)
				values := row{
					"id":      int64(1),
					"flag":    true,
					"small":   int16(-7),
					"count":   int32(70000),
					"big":     int64(1) << 40,
					"ratio":   0.25,
					"label":   "ünïcode 'quoted'",
					"payload": []byte{0, 1, 2, 255},
					"amount":  "12.34",
					"at":      stamp,
				}

				k.insert(orders, values)
				k.rows(orders, values)
			},
		},
		{
			name:   "keep a column to the values of an enum",
			needs:  []Feature{Enums},
			before: func(k *kit) *schema.Schema { return enumSchema(k, "draft", "sent") },
			after:  func(k *kit) *schema.Schema { return enumSchema(k, "draft", "sent", "paid") },
			fill: func(k *kit) {
				k.insert(orders, row{"id": int64(1), "state": "sent"})
			},
			check: func(k *kit) {
				k.insert(orders, row{"id": int64(2), "state": "paid"})

				k.rows(
					orders,
					row{"id": int64(1), "state": "sent"},
					row{"id": int64(2), "state": "paid"},
				)

				query := "INSERT INTO " + k.d.Quote(
					orders,
				) + " (" + k.d.List(
					[]string{"id", "state"},
				) +
					") VALUES (3, " + k.d.Literal(
					"lost",
				) + ")"

				if _, err := k.db.ExecContext(k.t.Context(), query); err == nil {
					k.t.Fatal("the enum let a value it does not have in")
				}
			},
		},
		{
			name:   "add a generated column",
			needs:  []Feature{Generated},
			before: func(k *kit) *schema.Schema { return tables(lineTable(k, false)) },
			after:  func(k *kit) *schema.Schema { return tables(lineTable(k, true)) },
			fill: func(k *kit) {
				k.insert(orders, row{"id": int64(1), "qty": int64(3), "price": int64(5)})
			},
			check: func(k *kit) {
				k.rows(orders, row{"id": int64(1), "total": int64(15)})
			},
		},
		{
			name:   "comment on tables and columns",
			needs:  []Feature{Comments},
			before: plain,
			after: changed(func(k *kit, t *schema.Table) {
				t.Comment = "people who sign in"
				t.Columns[1].Comment = "what they're called"
			}),
			fill: twoUsers,
		},
		{
			name:   "take values from a sequence",
			needs:  []Feature{Sequences},
			before: plain,
			after: func(k *kit) *schema.Schema {
				t := usersTable(k)

				next, err := k.d.Types.NextValue(k.d, prefix+"tickets")
				if err != nil && k.config.lacks[Sequences] {
					next = "0" // the DDL must refuse the sequence itself
				} else {
					k.fatal(err, "NextValue")
				}

				ticket := column[int64](k, "ticket")
				ticket.Default = next
				t.Columns = append(t.Columns, ticket)

				s := tables(t)
				s.Sequences = []*schema.Sequence{{Name: prefix + "tickets", Start: 100}}

				return s
			},
			fill: twoUsers,
			check: func(k *kit) {
				k.insert(users, row{"name": "Cid", "email": "cid@example.com", "age": int32(5)})

				query := "SELECT " + k.d.Quote("ticket") + " FROM " + k.d.Quote(users) +
					" WHERE " + k.d.Quote("id") + " = 3"

				var ticket int64
				k.fatal(k.db.QueryRowContext(k.t.Context(), query).Scan(&ticket), "%s", query)

				if ticket != 102 {
					k.t.Errorf("the third row took %d from the sequence, want 102", ticket)
				}
			},
		},
	}
}

// oddTable has names that every database must quote: a space, a double quote,
// and upper case.
func oddTable(k *kit, more bool) *schema.Table {
	name := prefix + `Odd "Name"`

	t := &schema.Table{
		Name: name,
		Columns: []*schema.Column{
			column[int64](k, `Key Column`),
			column[string](k, `Some "Value"`, schema.Facets{Length: 50}),
		},
		PrimaryKey: &schema.Key{
			Name:    schema.PrimaryKeyName(k.d, name),
			Columns: []string{`Key Column`},
		},
		Indexes: []*schema.Index{{
			Name:  prefix + `Odd "Index"`,
			Parts: []schema.IndexPart{{Column: `Some "Value"`}},
		}},
	}

	if more {
		extra := column[string](k, `More "Text"`, schema.Facets{Length: 50})
		extra.Nullable = true
		t.Columns = append(t.Columns, extra)
		t.Columns[1] = column[string](k, `Some "Value"`, schema.Facets{Length: 80})

		t.Checks = []*schema.Check{
			{Name: prefix + `Odd "Check"`, Expr: k.d.Quote(`Key Column`) + " > 0"},
		}
	}

	return t
}

// valuesTable has a column of each common Go type.
func valuesTable(k *kit) *schema.Table {
	return &schema.Table{
		Name: orders,
		Columns: []*schema.Column{
			column[int64](k, "id"),
			column[bool](k, "flag"),
			column[int16](k, "small"),
			column[int32](k, "count"),
			column[int64](k, "big"),
			column[float64](k, "ratio"),
			column[string](k, "label", schema.Facets{Length: 100}),
			column[[]byte](k, "payload"),
			column[string](k, "amount", schema.Facets{Precision: 10, Scale: 2}),
			column[time.Time](k, "at"),
		},
		PrimaryKey: &schema.Key{Name: schema.PrimaryKeyName(k.d, orders), Columns: []string{"id"}},
	}
}

// enumSchema has a column that holds one of values.
func enumSchema(k *kit, values ...string) *schema.Schema {
	e := &schema.Enum{Name: prefix + "state", Values: values}
	held := k.d.Types.Enum(k.d, "state", e)

	t := &schema.Table{
		Name: orders,
		Columns: []*schema.Column{
			column[int64](k, "id"),
			{Name: "state", Type: held.Type},
		},
		PrimaryKey: &schema.Key{Name: schema.PrimaryKeyName(k.d, orders), Columns: []string{"id"}},
	}

	s := tables(t)

	if held.Named {
		s.Enums = []*schema.Enum{e}
	}

	if held.Check != "" {
		t.Checks = []*schema.Check{{Name: schema.CheckName(k.d, orders, "state"), Expr: held.Check}}
	}

	return s
}

// lineTable is an order line whose total is computed.
func lineTable(k *kit, total bool) *schema.Table {
	t := &schema.Table{
		Name: orders,
		Columns: []*schema.Column{
			column[int64](k, "id"),
			column[int64](k, "qty"),
			column[int64](k, "price"),
		},
		PrimaryKey: &schema.Key{Name: schema.PrimaryKeyName(k.d, orders), Columns: []string{"id"}},
	}

	if total {
		c := column[int64](k, "total")
		c.Generated = k.d.Quote("qty") + " * " + k.d.Quote("price")
		t.Columns = append(t.Columns, c)
	}

	return t
}
