package schema_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/schema"
)

func ddl(t *testing.T) *schema.Dialect {
	t.Helper()

	d, err := schema.Of(postgres.Dialect)
	require.NoError(t, err)

	return d
}

func users() *schema.Table {
	return &schema.Table{
		Name: "users",
		Columns: []*schema.Column{
			{Name: "id", Type: "bigint", Identity: true},
			{Name: "name", Type: "text"},
			{Name: "email", Type: "text"},
			{Name: "bio", Type: "text", Nullable: true},
		},
		PrimaryKey: &schema.Key{Name: "users_pkey", Columns: []string{"id"}},
		Uniques:    []*schema.Key{{Name: "users_email_key", Columns: []string{"email"}}},
	}
}

func posts() *schema.Table {
	return &schema.Table{
		Name: "posts",
		Columns: []*schema.Column{
			{Name: "id", Type: "bigint", Identity: true},
			{Name: "user_id", Type: "bigint"},
		},
		PrimaryKey: &schema.Key{Name: "posts_pkey", Columns: []string{"id"}},
		Indexes: []*schema.Index{
			{Name: "posts_user_id_idx", Parts: []schema.IndexPart{{Column: "user_id"}}},
		},
		ForeignKeys: []*schema.ForeignKey{{
			Name:       "posts_user_id_fkey",
			Columns:    []string{"user_id"},
			RefTable:   "users",
			RefColumns: []string{"id"},
			OnDelete:   "CASCADE",
		}},
	}
}

func of(tables ...*schema.Table) *schema.Schema { return &schema.Schema{Tables: tables} }

// run returns the statements of the plan between two schemas.
func run(t *testing.T, from, to *schema.Schema, renames ...string) []string {
	t.Helper()
	d := ddl(t)
	plan, err := schema.Diff(from, to, renames...)
	require.NoError(t, err)
	schema.Backfill(d, plan)
	out, err := schema.Statements(d, plan)
	require.NoError(t, err)

	return out
}

func TestNewTablesComeBeforeTheirForeignKeys(t *testing.T) {
	// posts sorts first, and refers to users, which only works because foreign
	// keys come after every table.
	got := run(t, nil, of(posts(), users()))
	require.Len(t, got, 4)
	require.Contains(t, got[0], `CREATE TABLE "posts"`)
	require.Contains(t, got[1], `CREATE TABLE "users"`)
	require.Equal(t, `CREATE INDEX "posts_user_id_idx" ON "posts" ("user_id")`, got[2])

	require.Equal(
		t,
		`ALTER TABLE "posts" ADD CONSTRAINT "posts_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE`,
		got[3],
	)
}

func TestDroppedTableLosesItsForeignKeysFirst(t *testing.T) {
	got := run(t, of(users(), posts()), of(users()))
	require.Equal(
		t,
		[]string{`ALTER TABLE "posts" DROP CONSTRAINT "posts_user_id_fkey"`, `DROP TABLE "posts"`},
		got,
	)
}

func TestNoChanges(t *testing.T) {
	require.Empty(t, run(t, of(users(), posts()), of(posts(), users())))
}

func TestColumnChanges(t *testing.T) {
	t.Run("a nullable column has nothing to fill", func(t *testing.T) {
		next := users()
		next.Columns = append(
			next.Columns,
			&schema.Column{Name: "nick", Type: "text", Nullable: true},
		)

		require.Equal(
			t,
			[]string{`ALTER TABLE "users" ADD COLUMN "nick" text`},
			run(t, of(users()), of(next)),
		)
	})

	t.Run("a NOT NULL column fills existing rows, then stops having a default", func(t *testing.T) {
		next := users()
		next.Columns = append(next.Columns, &schema.Column{Name: "age", Type: "bigint"})

		require.Equal(
			t,
			[]string{
				`ALTER TABLE "users" ADD COLUMN "age" bigint NOT NULL DEFAULT 0`,
				`ALTER TABLE "users" ALTER COLUMN "age" DROP DEFAULT`,
			},
			run(t, of(users()), of(next)),
		)
	})

	t.Run("a column with its own default keeps it", func(t *testing.T) {
		next := users()
		next.Columns = append(
			next.Columns,
			&schema.Column{Name: "role", Type: "text", Default: "'member'"},
		)

		require.Equal(
			t,
			[]string{`ALTER TABLE "users" ADD COLUMN "role" text NOT NULL DEFAULT 'member'`},
			run(t, of(users()), of(next)),
		)
	})

	t.Run("a type with no zero value says so", func(t *testing.T) {
		next := users()
		next.Columns = append(next.Columns, &schema.Column{Name: "status", Type: "user_status"})
		plan, err := schema.Diff(of(users()), of(next))
		require.NoError(t, err)
		schema.Backfill(ddl(t), plan)
		require.Contains(t, plan.Warnings()[0], "fails if the table has rows")
	})

	t.Run("each facet alters alone", func(t *testing.T) {
		next := users()
		next.Column("name").Type = "varchar(100)"
		next.Column("bio").Nullable = false
		next.Column("email").Default = "''"

		require.Equal(
			t,
			[]string{
				`ALTER TABLE "users" ALTER COLUMN "name" TYPE varchar(100)`,
				`ALTER TABLE "users" ALTER COLUMN "email" SET DEFAULT ''`,
				`ALTER TABLE "users" ALTER COLUMN "bio" SET NOT NULL`,
			},
			run(t, of(users()), of(next)),
		)
	})

	t.Run("a generated column is replaced", func(t *testing.T) {
		next := users()
		next.Column("name").Generated = "upper(email)"

		require.Equal(
			t,
			[]string{
				`ALTER TABLE "users" DROP COLUMN "name"`,
				`ALTER TABLE "users" ADD COLUMN "name" text NOT NULL GENERATED ALWAYS AS (upper(email)) STORED`,
			},
			run(t, of(users()), of(next)),
		)
	})
}

// A replaced column takes along every index and constraint that uses it, so the
// plan drops them first and makes them again after.
func TestReplacedColumns(t *testing.T) {
	// slugged has a generated name, and objects that use it in every way an
	// object can, beside some that do not.
	slugged := func(expr string) *schema.Table {
		t := users()
		t.Columns = append(t.Columns, &schema.Column{Name: "username", Type: "text"})
		t.Column("name").Generated = expr
		t.Column("name").Comment = "shown to others"

		t.Checks = []*schema.Check{
			{Name: "users_name_check", Expr: "length(name) > 0"},
			{Name: "users_username_check", Expr: "username <> ''"},
		}

		t.Indexes = []*schema.Index{
			{Name: "users_lower_idx", Parts: []schema.IndexPart{{Expr: "lower(NAME)"}}},
			{
				Name:  "users_bio_idx",
				Parts: []schema.IndexPart{{Column: "bio"}},
				Where: `"name" IS NOT NULL`,
			},
			{
				Name:       "users_email_idx",
				Parts:      []schema.IndexPart{{Column: "email"}},
				Include:    []string{"name"},
				Concurrent: true,
			},
			{Name: "users_username_idx", Parts: []schema.IndexPart{{Column: "username"}}},
		}

		return t
	}

	t.Run("a new expression rebuilds what uses the column", func(t *testing.T) {
		require.Equal(
			t,
			[]string{
				`ALTER TABLE "users" DROP CONSTRAINT "users_name_check"`,
				`DROP INDEX "users_lower_idx"`,
				`DROP INDEX "users_bio_idx"`,
				`DROP INDEX "users_email_idx"`,
				`ALTER TABLE "users" DROP COLUMN "name"`,
				`ALTER TABLE "users" ADD COLUMN "name" text NOT NULL GENERATED ALWAYS AS (upper(email)) STORED`,
				`ALTER TABLE "users" ADD CONSTRAINT "users_name_check" CHECK (length(name) > 0)`,
				`CREATE INDEX "users_lower_idx" ON "users" ((lower(NAME)))`,
				`CREATE INDEX "users_bio_idx" ON "users" ("bio") WHERE "name" IS NOT NULL`,
				`CREATE INDEX "users_email_idx" ON "users" ("email") INCLUDE ("name")`,
				`COMMENT ON COLUMN "users"."name" IS 'shown to others'`,
			},
			run(t, of(slugged("lower(email)")), of(slugged("upper(email)"))),
		)
	})

	t.Run("every index in the plan stays in its transaction", func(t *testing.T) {
		// The concurrent index stops including name, and another table gets a
		// concurrent index of its own. Built online, either would take the
		// transaction away from the replaced column.
		next := slugged("upper(email)")
		next.Indexes[2].Include = nil
		other := posts()
		other.Indexes[0].Concurrent = true

		other.Indexes = append(other.Indexes, &schema.Index{
			Name:       "posts_id_idx",
			Parts:      []schema.IndexPart{{Column: "id"}},
			Concurrent: true,
		})

		plan, err := schema.Diff(of(slugged("lower(email)"), posts()), of(next, other))
		require.NoError(t, err)
		require.False(t, plan.Online())

		got := run(t, of(slugged("lower(email)"), posts()), of(next, other))
		require.Contains(t, got, `DROP INDEX "users_email_idx"`)
		require.Contains(t, got, `CREATE INDEX "users_email_idx" ON "users" ("email")`)
		require.Contains(t, got, `CREATE INDEX "posts_id_idx" ON "posts" ("id")`)

		require.Contains(
			t,
			strings.Join(plan.Warnings(), "\n"),
			"posts_id_idx is built without CONCURRENTLY, which blocks writes to posts while it builds",
		)
	})

	t.Run("without a replaced column, indexes stay online", func(t *testing.T) {
		next := posts()
		next.Indexes = append(next.Indexes, &schema.Index{
			Name:       "posts_id_idx",
			Parts:      []schema.IndexPart{{Column: "id"}},
			Concurrent: true,
		})

		require.Equal(
			t,
			[]string{
				`DROP INDEX CONCURRENTLY IF EXISTS "posts_id_idx"`,
				`CREATE INDEX CONCURRENTLY "posts_id_idx" ON "posts" ("id")`,
			},
			run(t, of(posts()), of(next)),
		)
	})

	t.Run("a column that becomes generated does too", func(t *testing.T) {
		got := run(t, of(slugged("")), of(slugged("upper(email)")))
		require.Contains(t, got, `ALTER TABLE "users" DROP COLUMN "name"`)
		require.Contains(t, got, `CREATE INDEX "users_lower_idx" ON "users" ((lower(NAME)))`)
	})

	t.Run("a column that stops being generated keeps its values and indexes", func(t *testing.T) {
		require.Equal(
			t,
			[]string{`ALTER TABLE "users" ALTER COLUMN "name" DROP EXPRESSION`},
			run(t, of(slugged("lower(email)")), of(slugged(""))),
		)
	})

	t.Run("a renamed index is rebuilt under its new name", func(t *testing.T) {
		next := slugged("upper(email)")
		next.Indexes[0].Name = "users_name_lower_idx"
		got := run(t, of(slugged("lower(email)")), of(next))
		require.Contains(t, got, `DROP INDEX "users_lower_idx"`)
		require.Contains(t, got, `CREATE INDEX "users_name_lower_idx" ON "users" ((lower(NAME)))`)
		require.NotContains(t, strings.Join(got, "\n"), "RENAME")
	})

	t.Run("keys on the column are rebuilt, in this table and others", func(t *testing.T) {
		keyed := func(expr string) *schema.Table {
			t := users()
			t.Column("name").Generated = expr
			t.PrimaryKey.Columns = []string{"id", "name"}
			t.Uniques = []*schema.Key{{Name: "users_name_key", Columns: []string{"name"}}}

			return t
		}

		cards := &schema.Table{
			Name:    "cards",
			Columns: []*schema.Column{{Name: "user_name", Type: "text"}},
			ForeignKeys: []*schema.ForeignKey{{
				Name:       "cards_user_name_fkey",
				Columns:    []string{"user_name"},
				RefTable:   "users",
				RefColumns: []string{"name"},
			}},
		}

		require.Equal(
			t,
			[]string{
				`ALTER TABLE "cards" DROP CONSTRAINT "cards_user_name_fkey"`,
				`ALTER TABLE "users" DROP CONSTRAINT "users_pkey"`,
				`ALTER TABLE "users" DROP CONSTRAINT "users_name_key"`,
				`ALTER TABLE "users" DROP COLUMN "name"`,
				`ALTER TABLE "users" ADD COLUMN "name" text NOT NULL GENERATED ALWAYS AS (upper(email)) STORED`,
				`ALTER TABLE "users" ADD CONSTRAINT "users_pkey" PRIMARY KEY ("id", "name")`,
				`ALTER TABLE "users" ADD CONSTRAINT "users_name_key" UNIQUE ("name")`,
				`ALTER TABLE "cards" ADD CONSTRAINT "cards_user_name_fkey" FOREIGN KEY ("user_name") REFERENCES "users" ("name")`,
			},
			run(t, of(keyed("lower(email)"), cards), of(keyed("upper(email)"), cards)),
		)
	})

	t.Run("a name with a double quote in it is found quoted", func(t *testing.T) {
		quoted := func(expr string) *schema.Table {
			return &schema.Table{
				Name: "odd",
				Columns: []*schema.Column{
					{Name: "label", Type: "text"},
					{Name: `a"b`, Type: "text", Generated: expr},
				},
				Checks: []*schema.Check{{Name: "odd_check", Expr: `"a""b" <> ''`}},
			}
		}

		require.Contains(
			t,
			run(t, of(quoted("lower(label)")), of(quoted("upper(label)"))),
			`ALTER TABLE "odd" ADD CONSTRAINT "odd_check" CHECK ("a""b" <> '')`,
		)
	})

	t.Run("a name spelled in Unicode escapes is found", func(t *testing.T) {
		escaped := func(expr string) *schema.Table {
			return &schema.Table{
				Name: "tags",
				Columns: []*schema.Column{
					{Name: "label", Type: "text"},
					{Name: "slug", Type: "text", Generated: expr},
					{Name: "🐌", Type: "text", Generated: expr},
				},
				// One way each to write an escape, around a string that looks
				// like one, and with an escape letter that the name has too.
				Checks: []*schema.Check{
					{Name: "tags_slug_check", Expr: `'U&"' <> U&"sl\0075g"`},
					{Name: "tags_case_check", Expr: `U&"slL0075g" UESCAPE 'L' <> ''`},
					{Name: "tags_snail_check", Expr: `U&"\D83D\DC0C" <> ''`},
				},
				Indexes: []*schema.Index{
					{
						Name: "tags_lower_idx",
						Parts: []schema.IndexPart{
							{Expr: `lower(U&"sl!0075g" /* any escape */ UESCAPE '!')`},
						},
					},
					{
						Name:  "tags_label_idx",
						Parts: []schema.IndexPart{{Column: "label"}},
						Where: `u&"s\+00006Cug" IS NOT NULL`,
					},
				},
			}
		}

		require.Equal(
			t,
			[]string{
				`ALTER TABLE "tags" DROP CONSTRAINT "tags_slug_check"`,
				`ALTER TABLE "tags" DROP CONSTRAINT "tags_case_check"`,
				`ALTER TABLE "tags" DROP CONSTRAINT "tags_snail_check"`,
				`DROP INDEX "tags_lower_idx"`,
				`DROP INDEX "tags_label_idx"`,
				// Rebuilt columns go before other columns change, and come back after.
				`ALTER TABLE "tags" DROP COLUMN "slug"`,
				`ALTER TABLE "tags" DROP COLUMN "🐌"`,
				`ALTER TABLE "tags" ADD COLUMN "slug" text NOT NULL GENERATED ALWAYS AS (upper(label)) STORED`,
				`ALTER TABLE "tags" ADD COLUMN "🐌" text NOT NULL GENERATED ALWAYS AS (upper(label)) STORED`,
				`ALTER TABLE "tags" ADD CONSTRAINT "tags_slug_check" CHECK ('U&"' <> U&"sl\0075g")`,
				`ALTER TABLE "tags" ADD CONSTRAINT "tags_case_check" CHECK (U&"slL0075g" UESCAPE 'L' <> '')`,
				`ALTER TABLE "tags" ADD CONSTRAINT "tags_snail_check" CHECK (U&"\D83D\DC0C" <> '')`,
				`CREATE INDEX "tags_lower_idx" ON "tags" ((lower(U&"sl!0075g" /* any escape */ UESCAPE '!')))`,
				`CREATE INDEX "tags_label_idx" ON "tags" ("label") WHERE u&"s\+00006Cug" IS NOT NULL`,
			},
			run(t, of(escaped("lower(label)")), of(escaped("upper(label)"))),
		)
	})
}

// PostgreSQL will not drop a unique key while a foreign key depends on it, so a
// foreign key goes before the unique key it points at, and comes back after.
func TestForeignKeysFollowTheirUniqueKey(t *testing.T) {
	codes := func(include ...string) *schema.Table {
		return &schema.Table{
			Name: "codes",
			Columns: []*schema.Column{
				{Name: "region", Type: "text"},
				{Name: "code", Type: "text"},
				{Name: "label", Type: "text"},
			},
			Indexes: []*schema.Index{
				{
					Name:    "codes_key_idx",
					Parts:   []schema.IndexPart{{Column: "region"}, {Column: "code"}},
					Unique:  true,
					Include: include,
				},
				{
					Name:   "codes_label_idx",
					Parts:  []schema.IndexPart{{Column: "label"}},
					Unique: true,
				},
			},
		}
	}

	// The key names its columns in another order than the index, which still
	// counts, as it does for PostgreSQL.
	uses := &schema.Table{
		Name: "uses",
		Columns: []*schema.Column{
			{Name: "code", Type: "text"},
			{Name: "region", Type: "text"},
			{Name: "label", Type: "text"},
		},
		ForeignKeys: []*schema.ForeignKey{
			{
				Name:       "uses_code_fkey",
				Columns:    []string{"code", "region"},
				RefTable:   "codes",
				RefColumns: []string{"code", "region"},
			},
			{
				Name:       "uses_label_fkey",
				Columns:    []string{"label"},
				RefTable:   "codes",
				RefColumns: []string{"label"},
			},
		},
	}

	require.Equal(
		t,
		[]string{
			`ALTER TABLE "uses" DROP CONSTRAINT "uses_code_fkey"`,
			`DROP INDEX "codes_key_idx"`,
			`CREATE UNIQUE INDEX "codes_key_idx" ON "codes" ("region", "code") INCLUDE ("label")`,
			`ALTER TABLE "uses" ADD CONSTRAINT "uses_code_fkey" FOREIGN KEY ("code", "region") REFERENCES "codes" ("code", "region")`,
		},
		run(t, of(codes(), uses), of(codes("label"), uses)),
	)
}

func TestWarnings(t *testing.T) {
	warnings := func(t *testing.T, from, to *schema.Schema) string {
		plan, err := schema.Diff(from, to)
		require.NoError(t, err)

		return strings.Join(plan.Warnings(), "\n")
	}
	t.Run("dropping data", func(t *testing.T) {
		next := users()
		next.Columns = next.Columns[:3]
		require.Contains(t, warnings(t, of(users()), of(next)), "drops column users.bio")
		require.Contains(t, warnings(t, of(users()), of()), "drops table users")
	})

	t.Run("changing a type", func(t *testing.T) {
		next := users()
		next.Column("name").Type = "integer"
		require.Contains(t, warnings(t, of(users()), of(next)), "may fail or lose data")
	})

	t.Run("forbidding NULL", func(t *testing.T) {
		next := users()
		next.Column("bio").Nullable = false
		require.Contains(t, warnings(t, of(users()), of(next)), "fails if any row holds NULL")
	})

	t.Run("replacing a column", func(t *testing.T) {
		generated := users()
		generated.Column("name").Generated = "lower(email)"
		trimmed := users()
		trimmed.Column("name").Generated = "lower(trim(email))"

		require.Contains(
			t,
			warnings(t, of(users()), of(generated)),
			"stored values are replaced by computed ones",
		)

		require.Contains(
			t,
			warnings(t, of(generated), of(trimmed)),
			"users.name gets a new expression, so it is dropped and added again",
		)

		require.Empty(t, warnings(t, of(generated), of(users())))
	})

	t.Run("a new table has no rows to worry about", func(t *testing.T) {
		require.Empty(t, warnings(t, nil, of(users(), posts())))
	})
}

func TestRenames(t *testing.T) {
	t.Run("a rename keeps the data, and constraints follow it", func(t *testing.T) {
		next := users()
		next.Column("email").Name = "mail"
		next.Uniques[0] = &schema.Key{Name: "users_mail_key", Columns: []string{"mail"}}

		require.Equal(
			t,
			[]string{
				`ALTER TABLE "users" RENAME COLUMN "email" TO "mail"`,
				`ALTER TABLE "users" RENAME CONSTRAINT "users_email_key" TO "users_mail_key"`,
			},
			run(t, of(users()), of(next), "users.email=mail"),
		)
	})

	t.Run("a table rename updates foreign keys that point at it", func(t *testing.T) {
		people := users()
		people.Name = "people"
		people.PrimaryKey.Name = "people_pkey"
		people.Uniques[0].Name = "people_email_key"
		child := posts()
		child.ForeignKeys[0].RefTable = "people"

		require.Equal(
			t,
			[]string{
				`ALTER TABLE "users" RENAME TO "people"`,
				`ALTER TABLE "people" RENAME CONSTRAINT "users_pkey" TO "people_pkey"`,
				`ALTER TABLE "people" RENAME CONSTRAINT "users_email_key" TO "people_email_key"`,
			},
			run(t, of(users(), posts()), of(people, child), "users=people"),
		)
	})

	t.Run(
		"a rename that names nothing is an error, because it was meant to prevent a drop",
		func(t *testing.T) {
			_, err := schema.Diff(of(users()), of(users()), "users.nope=x")
			require.ErrorContains(t, err, "no column nope")
			_, err = schema.Diff(of(users()), of(users()), "ghosts=x")
			require.ErrorContains(t, err, "no table ghosts")
			_, err = schema.Diff(of(users()), of(users()), "users.email=x")
			require.ErrorContains(t, err, "models have no column users.x")
			_, err = schema.Diff(of(users()), of(users()), "nonsense")
			require.ErrorContains(t, err, "want table=new_name")
		},
	)

	// A rename is there to keep data. One whose new name the models do not have
	// would rename a table and then drop it as unknown, so it is refused, and so
	// is one onto a name that is already taken.
	t.Run(
		"a rename must land on a name the models have and the snapshot lacks",
		func(t *testing.T) {
			people := users()
			people.Name = "people"

			withMail := users()
			withMail.Column("email").Name = "mail"
			withMail.Column("bio").Name = "about"

			orders := &schema.Table{
				Schema:  "sales",
				Name:    "orders",
				Columns: []*schema.Column{{Name: "id", Type: "bigint"}},
			}

			purchases := &schema.Table{
				Schema:  "sales",
				Name:    "purchases",
				Columns: []*schema.Column{{Name: "id", Type: "bigint"}},
			}

			cases := []struct {
				name    string
				from    *schema.Schema
				to      *schema.Schema
				renames []string
				err     string
			}{
				{
					"a table, misspelled",
					of(users(), posts()),
					of(people, posts()),
					[]string{"users=peple"},
					"models have no table peple; new tables in the models: people",
				},
				{
					"a table, onto a table the snapshot has",
					of(users(), posts()),
					of(people, posts()),
					[]string{"users=posts"},
					"the snapshot already has a table posts",
				},
				{
					"a table, to its own name",
					of(users()),
					of(users()),
					[]string{"users=users"},
					"the snapshot already has a table users",
				},
				{
					"two tables to one name",
					of(users(), posts()),
					of(people),
					[]string{"users=people", "posts=people"},
					"the snapshot already has a table people",
				},
				{
					"a table onto one migrations leave alone",
					&schema.Schema{
						Tables:    []*schema.Table{users()},
						Unmanaged: []schema.Ref{{Name: "people"}},
					},
					of(people),
					[]string{"users=people"},
					"a table people already exists, outside migrations",
				},
				{
					"a table, where the only new one exists outside migrations",
					&schema.Schema{
						Tables:    []*schema.Table{users()},
						Unmanaged: []schema.Ref{{Name: "people"}},
					},
					of(people),
					[]string{"users=peple"},
					"models have no table peple; the models have no new table",
				},
				{
					"a table into another schema",
					of(orders),
					of(purchases),
					[]string{"sales.orders=archive.orders"},
					"models have no table archive.orders in schema sales",
				},
				{
					"a table, with nothing new to rename it to",
					of(users()),
					of(users()),
					[]string{"users=people"},
					"models have no table people; the models have no new table",
				},
				{
					"a column, onto a column the snapshot has",
					of(users()),
					of(withMail),
					[]string{"users.email=name"},
					"table users already has a column name",
				},
				{
					"a column, to its own name",
					of(users()),
					of(users()),
					[]string{"users.email=email"},
					"table users already has a column email",
				},
				{
					"two columns to one name",
					of(users()),
					of(withMail),
					[]string{"users.email=mail", "users.bio=mail"},
					"table users already has a column mail",
				},
				{
					"a column, misspelled",
					of(users()),
					of(withMail),
					[]string{"users.email=mial"},
					"models have no column users.mial; new columns of users in the models: mail, about",
				},
				{
					"a column, its new name qualified with the table",
					of(users()),
					of(withMail),
					[]string{"users.email=users.mail"},
					`ant: rename "users.email=users.mail": models have no column users.users.mail; give the new name without the table, as mail`,
				},
			}

			for _, tt := range cases {
				t.Run(tt.name, func(t *testing.T) {
					plan, err := schema.Diff(tt.from, tt.to, tt.renames...)
					require.ErrorContains(t, err, tt.err)
					require.Nil(t, plan)
				})
			}

			valid := []struct {
				name    string
				from    *schema.Schema
				to      *schema.Schema
				renames []string
				want    []string
			}{
				{
					"a table in a schema",
					of(orders),
					of(purchases),
					[]string{"sales.orders=purchases"},
					[]string{`ALTER TABLE "sales"."orders" RENAME TO "purchases"`},
				},
				{
					"a column of a table renamed before it",
					of(users()),
					of(func() *schema.Table {
						t := users()
						t.Name = "people"
						t.Column("email").Name = "mail"

						return t
					}()),
					[]string{"users=people", "people.email=mail"},
					[]string{
						`ALTER TABLE "users" RENAME TO "people"`,
						`ALTER TABLE "people" RENAME COLUMN "email" TO "mail"`,
					},
				},
			}

			for _, tt := range valid {
				t.Run("still allowed: "+tt.name, func(t *testing.T) {
					got := run(t, tt.from, tt.to, tt.renames...)
					require.Subset(t, got, tt.want)
				})
			}
		},
	)

	t.Run("a drop and add of one type is a hint, not a guess", func(t *testing.T) {
		next := users()
		next.Column("bio").Name = "about"
		plan, err := schema.Diff(of(users()), of(next))
		require.NoError(t, err)
		require.Len(t, plan.Hints, 1)
		require.Equal(t, "users.bio=about", plan.Hints[0].Flag())
		text, err := schema.Script(ddl(t), plan)
		require.NoError(t, err)
		require.Contains(t, text, `--   ALTER TABLE "users" RENAME COLUMN "bio" TO "about";`)
		require.Contains(t, text, `ALTER TABLE "users" DROP COLUMN "bio";`)
	})

	t.Run("a table with the same columns under a new name is a hint", func(t *testing.T) {
		people := users()
		people.Name = "people"
		plan, err := schema.Diff(of(users()), of(people))
		require.NoError(t, err)
		require.Len(t, plan.Hints, 1)
		require.Equal(t, "users=people", plan.Hints[0].Flag())
	})
}

func TestObjectsWithANewNameAreRenamed(t *testing.T) {
	t.Run("an index is not rebuilt for its name", func(t *testing.T) {
		next := posts()
		next.Indexes[0].Name = "posts_author_idx"

		require.Equal(
			t,
			[]string{`ALTER INDEX "posts_user_id_idx" RENAME TO "posts_author_idx"`},
			run(t, of(users(), posts()), of(users(), next)),
		)
	})

	t.Run("a changed index is replaced", func(t *testing.T) {
		next := posts()
		next.Indexes[0].Parts[0].Desc = true

		require.Equal(
			t,
			[]string{
				`DROP INDEX "posts_user_id_idx"`,
				`CREATE INDEX "posts_user_id_idx" ON "posts" ("user_id" DESC)`,
			},
			run(t, of(users(), posts()), of(users(), next)),
		)
	})

	t.Run("a changed foreign key is replaced", func(t *testing.T) {
		next := posts()
		next.ForeignKeys[0].OnDelete = "SET NULL"
		got := run(t, of(users(), posts()), of(users(), next))
		require.Equal(t, `ALTER TABLE "posts" DROP CONSTRAINT "posts_user_id_fkey"`, got[0])
		require.Contains(t, got[1], "ON DELETE SET NULL")
	})

	t.Run("building an index concurrently is not a schema change", func(t *testing.T) {
		next := posts()
		next.Indexes[0].Concurrent = true
		require.Empty(t, run(t, of(users(), posts()), of(users(), next)))
	})
}

func TestConcurrentIndex(t *testing.T) {
	index := &schema.Index{
		Name:       "users_bio_idx",
		Parts:      []schema.IndexPart{{Column: "bio"}},
		Concurrent: true,
	}

	next := users()
	next.Indexes = []*schema.Index{index}

	t.Run(
		"on an existing table it builds online, in a file with no transaction",
		func(t *testing.T) {
			plan, err := schema.Diff(of(users()), of(next))
			require.NoError(t, err)
			require.True(t, plan.Online())
			text, err := schema.Script(ddl(t), plan)
			require.NoError(t, err)
			require.Contains(t, text, schema.NoTransaction)
			require.Contains(t, text, "CREATE INDEX CONCURRENTLY")
		},
	)

	t.Run("on a new table there is nothing to wait for", func(t *testing.T) {
		plan, err := schema.Diff(nil, of(next))
		require.NoError(t, err)
		require.False(t, plan.Online())
	})
}

func TestSchemas(t *testing.T) {
	billing := &schema.Table{
		Schema:  "billing",
		Name:    "invoices",
		Columns: []*schema.Column{{Name: "id", Type: "bigint"}},
	}
	got := run(
		t,
		nil,
		&schema.Schema{Schemas: []string{"billing"}, Tables: []*schema.Table{billing}},
	)
	require.Equal(t, `CREATE SCHEMA IF NOT EXISTS "billing"`, got[0])
	require.Contains(t, got[1], `CREATE TABLE "billing"."invoices"`)
}

func TestSnapshot(t *testing.T) {
	s := of(users(), posts())
	s.Dialect = "postgres"

	t.Run("round trip", func(t *testing.T) {
		data, err := s.Encode()
		require.NoError(t, err)
		back, err := schema.Decode(data)
		require.NoError(t, err)
		require.Empty(t, run(t, s, back))
		require.Equal(t, schema.Format, back.Format)
	})

	t.Run("the same models always make the same bytes", func(t *testing.T) {
		a, err := of(users(), posts()).Encode()
		require.NoError(t, err)
		b, err := of(posts(), users()).Encode()
		require.NoError(t, err)
		require.Equal(t, string(a), string(b))
	})

	t.Run("a newer format is refused, not misread", func(t *testing.T) {
		_, err := schema.Decode([]byte(`{"format": 99}`))
		require.ErrorIs(t, err, schema.ErrNewerFormat)
	})

	t.Run("an empty file is an empty schema", func(t *testing.T) {
		got, err := schema.Decode(nil)
		require.NoError(t, err)
		require.Empty(t, got.Tables)
	})
}

func TestLongNames(t *testing.T) {
	d := ddl(t)
	long := strings.Repeat("x", 80)
	a, b := schema.IndexName(d, long, "a"), schema.IndexName(d, long, "b")
	require.LessOrEqual(t, len(a), 63)
	require.NotEqual(t, a, b, "two long names must not become one")
	require.Equal(t, "users_email_idx", schema.IndexName(d, "users", "email"))
	require.Equal(t, "users_pkey", schema.PrimaryKeyName(d, "users"))
	require.Equal(t, "users_email_key", schema.UniqueName(d, "users", "email"))
	require.Equal(t, "posts_user_id_fkey", schema.ForeignKeyName(d, "posts", "user_id"))
}

func TestUnsupportedDialect(t *testing.T) {
	_, err := schema.Of(struct{ named }{})
	require.ErrorIs(t, err, schema.ErrUnsupported)
	require.ErrorContains(t, err, "mysql")
}

type named struct{}

func (named) Name() string { return "mysql" }

func TestZeroValues(t *testing.T) {
	d := ddl(t)

	for columnType, want := range map[string]string{
		"bigint":        "0",
		"numeric(10,2)": "0",
		"text":          "''",
		"varchar(10)":   "''",
		"boolean":       "false",
		"timestamptz":   "now()",
		"jsonb":         "'null'",
		"text[]":        "'{}'",
		"uuid":          "gen_random_uuid()",
		"my_enum":       "",
	} {
		require.Equal(t, want, d.Types.Zero(d, columnType), columnType)
	}
}

func TestColumnTypes(t *testing.T) {
	d := ddl(t)

	type Status string

	check := func(want string, value any, facets ...schema.Facets) {
		t.Helper()

		var f schema.Facets

		if len(facets) > 0 {
			f = facets[0]
		}

		got, ok := d.Types.ColumnType(d, reflect.TypeOf(value), f)
		require.True(t, ok)
		require.Equal(t, want, got)
	}
	check("text", "")
	check("text", Status(""))
	check("varchar(20)", "", schema.Facets{Length: 20})
	check("bigint", 1)
	check("bigint", int64(1))
	check("integer", int32(1))
	check("smallint", int16(1))
	check("boolean", true)
	check("real", float32(1))
	check("double precision", 1.0)
	check("numeric(10,2)", 1.0, schema.Facets{Precision: 10, Scale: 2})
	check("bytea", []byte{})
	check("uuid", [16]byte{})

	_, ok := d.Types.ColumnType(d, reflect.TypeOf(struct{}{}), schema.Facets{})
	require.False(t, ok)
}

// Renames given together may swap names, through a spare one, and a column may
// be named under its table's old name or its new one, a name with a dot in it
// is found as it is or quoted, and a table may move to another schema.
func TestRenameBatches(t *testing.T) {
	swapped := users()
	swapped.Column("name").Name, swapped.Column("bio").Name = "bio", "name"
	swapped.Column("bio").Nullable, swapped.Column("name").Nullable = false, true

	require.Equal(
		t,
		[]string{
			`ALTER TABLE "users" RENAME COLUMN "name" TO "ant_rename_1"`,
			`ALTER TABLE "users" RENAME COLUMN "bio" TO "name"`,
			`ALTER TABLE "users" RENAME COLUMN "ant_rename_1" TO "bio"`,
		},
		run(t, of(users()), of(swapped), "users.name=bio", "users.bio=name"),
	)

	people := users()
	people.Name = "people"
	people.Column("email").Name = "mail"

	people.PrimaryKey.Name, people.Uniques[0] = "people_pkey", &schema.Key{
		Name:    "people_mail_key",
		Columns: []string{"mail"},
	}

	for _, order := range [][]string{
		{"users.email=mail", "users=people"},
		{"users=people", "people.email=mail"},
	} {
		require.Equal(
			t,
			[]string{
				`ALTER TABLE "users" RENAME TO "people"`,
				`ALTER TABLE "people" RENAME COLUMN "email" TO "mail"`,
				`ALTER TABLE "people" RENAME CONSTRAINT "users_pkey" TO "people_pkey"`,
				`ALTER TABLE "people" RENAME CONSTRAINT "users_email_key" TO "people_mail_key"`,
			},
			run(t, of(users()), of(people), order...),
			"%q",
			order,
		)
	}

	dotted := &schema.Table{Name: "a.b", Columns: []*schema.Column{{Name: "x.y", Type: "text"}}}
	plain := &schema.Table{Name: "c", Columns: []*schema.Column{{Name: "z", Type: "text"}}}

	for _, renames := range [][]string{
		{"a.b=c", "c.x.y=z"},
		{`"a.b"=c`, `"a.b"."x.y"=z`},
	} {
		require.Equal(
			t,
			[]string{
				`ALTER TABLE "a.b" RENAME TO "c"`,
				`ALTER TABLE "c" RENAME COLUMN "x.y" TO "z"`,
			},
			run(t, of(dotted), of(plain), renames...),
		)
	}

	from := &schema.Schema{
		Schemas: []string{"s1"},
		Tables: []*schema.Table{{
			Schema:  "s1",
			Name:    "t",
			Columns: []*schema.Column{{Name: "id", Type: "bigint"}},
		}},
	}

	to := &schema.Schema{
		Schemas: []string{"s2"},
		Tables: []*schema.Table{{
			Schema:  "s2",
			Name:    "t",
			Columns: []*schema.Column{{Name: "id", Type: "bigint"}},
		}},
	}

	plan, err := schema.Diff(from, to)
	require.NoError(t, err)
	require.Len(t, plan.Hints, 1)
	require.Equal(t, "s1.t=s2.t", plan.Hints[0].Flag())

	require.Equal(
		t,
		[]string{`CREATE SCHEMA IF NOT EXISTS "s2"`, `ALTER TABLE "s1"."t" SET SCHEMA "s2"`},
		run(t, from, to, plan.Hints[0].Flag()),
	)
}

// The plan keeps a column's dependents working while it changes: a rename
// rewrites the expressions that name it, a generated column is dropped before the
// columns it reads change and comes back after, a foreign key goes around a type
// change of either side, and index renames wait for the drops and go round a
// swap.
func TestPlanOrder(t *testing.T) {
	calc := func(base, typ, expr string) *schema.Table {
		return &schema.Table{
			Name: "calc",
			Columns: []*schema.Column{
				{Name: "id", Type: "bigint"},
				{Name: base, Type: typ},
				{Name: "total", Type: "bigint", Generated: expr},
			},
			Checks: []*schema.Check{{Name: "calc_check", Expr: base + " > 0"}},
			Indexes: []*schema.Index{
				{Name: "calc_idx", Parts: []schema.IndexPart{{Expr: "abs(" + base + ")"}}},
			},
		}
	}

	require.Equal(
		t,
		[]string{`ALTER TABLE "calc" RENAME COLUMN "a" TO "x"`},
		run(t, of(calc("a", "integer", "a * 2")), of(calc("x", "integer", "x * 2")), "calc.a=x"),
		"PostgreSQL rewrites the expressions itself",
	)

	require.Equal(
		t,
		[]string{
			`ALTER TABLE "calc" DROP COLUMN "total"`,
			`ALTER TABLE "calc" ALTER COLUMN "a" TYPE bigint USING "a"::bigint`,
			`ALTER TABLE "calc" ADD COLUMN "total" bigint NOT NULL GENERATED ALWAYS AS (a * 2) STORED`,
		},
		run(t, of(calc("a", "integer", "a * 2")), of(calc("a", "bigint", "a * 2"))),
	)

	retyped := posts()
	retyped.Column("user_id").Type = "text"
	keyed := users()
	keyed.Column("id").Type = "text"

	got := run(t, of(users(), posts()), of(keyed, retyped))
	require.Equal(t, `ALTER TABLE "posts" DROP CONSTRAINT "posts_user_id_fkey"`, got[0])
	require.Contains(t, got[len(got)-1], `ADD CONSTRAINT "posts_user_id_fkey" FOREIGN KEY`)

	index := func(table, name string) *schema.Table {
		return &schema.Table{
			Name:    table,
			Columns: []*schema.Column{{Name: "x", Type: "integer"}},
			Indexes: []*schema.Index{{Name: name, Parts: []schema.IndexPart{{Column: "x"}}}},
		}
	}

	require.Equal(
		t,
		[]string{
			`ALTER INDEX "ix1" RENAME TO "ant_rename_1"`,
			`ALTER INDEX "ix2" RENAME TO "ix1"`,
			`ALTER INDEX "ant_rename_1" RENAME TO "ix2"`,
		},
		run(t, of(index("a", "ix1"), index("b", "ix2")), of(index("a", "ix2"), index("b", "ix1"))),
	)

	moved := index("b", "shared_idx")
	require.Equal(
		t,
		[]string{`DROP INDEX "shared_idx"`, `ALTER INDEX "b_idx" RENAME TO "shared_idx"`},
		run(
			t,
			of(index("a", "shared_idx"), index("b", "b_idx")),
			of(
				&schema.Table{Name: "a", Columns: []*schema.Column{{Name: "x", Type: "integer"}}},
				moved,
			),
		),
	)
}

// A table or a column that goes is there until the new ones are, so that a
// statement which copies its data fits between, unless a name would clash.
func TestDropsWaitForWhatIsNew(t *testing.T) {
	table := func(name string, columns ...string) *schema.Table {
		out := &schema.Table{Name: name}

		for _, c := range columns {
			out.Columns = append(out.Columns, &schema.Column{Name: c, Type: "text", Nullable: true})
		}

		return out
	}

	for _, c := range []struct {
		name    string
		old, to *schema.Schema
		want    []string
	}{
		{
			name: "a column's values move to a new table and a new column",
			old:  of(table("people", "email", "name")),
			to:   of(table("people", "email", "title"), table("cards", "name")),
			want: []string{
				`CREATE TABLE "cards"`,
				`ALTER TABLE "people" ADD COLUMN "title"`,
				`ALTER TABLE "people" DROP COLUMN "name"`,
			},
		},
		{
			name: "a table's rows move to another",
			old:  of(table("cards", "name"), table("people", "email")),
			to:   of(table("people", "email", "name")),
			want: []string{
				`ALTER TABLE "people" ADD COLUMN "name"`,
				`DROP TABLE "cards"`,
			},
		},
		{
			name: "a column with the same name in another case",
			old:  of(table("people", "email", "Name")),
			to:   of(table("people", "email", "name")),
			want: []string{
				`ALTER TABLE "people" DROP COLUMN "Name"`,
				`ALTER TABLE "people" ADD COLUMN "name"`,
			},
		},
		{
			name: "a new index with the name of one that goes with its table",
			old: of(
				&schema.Table{
					Name:    "cards",
					Columns: []*schema.Column{{Name: "name", Type: "text"}},
					Indexes: []*schema.Index{
						{Name: "by_name", Parts: []schema.IndexPart{{Column: "name"}}},
					},
				},
				table("people", "email"),
			),
			to: of(
				&schema.Table{
					Name:    "people",
					Columns: []*schema.Column{{Name: "email", Type: "text", Nullable: true}},
					Indexes: []*schema.Index{
						{Name: "by_name", Parts: []schema.IndexPart{{Column: "email"}}},
					},
				},
				table("tags", "name"),
			),
			want: []string{
				`DROP TABLE "cards"`,
				`CREATE TABLE "tags"`,
				`CREATE INDEX "by_name"`,
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := run(t, c.old, c.to)
			require.Len(t, got, len(c.want), "%q", got)

			for i, want := range c.want {
				require.Contains(t, got[i], want, "%q", got)
			}
		})
	}
}

// Enum values go where the models put them, a new value used in the same plan
// takes the transaction away, and an order PostgreSQL cannot change is a
// warning. A sequence's settings change in place.
func TestTypeChanges(t *testing.T) {
	mood := func(values ...string) *schema.Schema {
		return &schema.Schema{
			Enums: []*schema.Enum{{Name: "mood", Values: values}},
			Tables: []*schema.Table{{
				Name:    "t",
				Columns: []*schema.Column{{Name: "m", Type: "mood", Default: "'sad'"}},
			}},
		}
	}

	require.Equal(
		t,
		[]string{
			`ALTER TYPE "mood" ADD VALUE IF NOT EXISTS 'ok' BEFORE 'happy'`,
			`ALTER TYPE "mood" ADD VALUE IF NOT EXISTS 'great'`,
		},
		run(t, mood("sad", "happy"), mood("sad", "ok", "happy", "great")),
	)

	plan, err := schema.Diff(mood("sad", "happy"), mood("sad", "happy"))
	require.NoError(t, err)
	require.False(t, plan.Online())

	used := mood("sad", "happy", "ok")
	used.Tables[0].Columns[0].Default = "'ok'"
	plan, err = schema.Diff(mood("sad", "happy"), used)
	require.NoError(t, err)
	require.True(t, plan.Online(), "a value is usable once committed")
	require.Contains(t, strings.Join(plan.Warnings(), " "), "uses the new value ok")

	rebuild := []string{
		`ALTER TYPE "mood" RENAME TO "ant_old_mood"`,
		`CREATE TYPE "mood" AS ENUM ('sad', 'ok', 'happy')`,
		`ALTER TABLE "t" ALTER COLUMN "m" DROP DEFAULT`,
		`ALTER TABLE "t" ALTER COLUMN "m" TYPE mood USING "m"::text::mood`,
		`ALTER TABLE "t" ALTER COLUMN "m" SET DEFAULT 'sad'`,
		`DROP TYPE "ant_old_mood"`,
	}

	require.Equal(
		t,
		rebuild,
		run(t, mood("sad", "happy", "ok"), mood("sad", "ok", "happy")),
		"another order",
	)

	require.Equal(
		t,
		rebuild,
		run(t, mood("sad", "happy", "bored"), mood("sad", "ok", "happy")),
		"a value gone and one added",
	)

	list := func(values ...string) *schema.Schema {
		s := mood(values...)
		s.Tables[0].Columns[0] = &schema.Column{Name: "m", Type: "mood[]"}

		return s
	}

	require.Contains(
		t,
		run(t, list("sad", "happy"), list("sad")),
		`ALTER TABLE "t" ALTER COLUMN "m" TYPE mood[] USING "m"::text[]::mood[]`,
		"an array of it",
	)

	seq := func(start, increment int64) *schema.Schema {
		return &schema.Schema{
			Sequences: []*schema.Sequence{{Name: "s", Start: start, Increment: increment}},
		}
	}

	require.Equal(
		t,
		[]string{`ALTER SEQUENCE "s" INCREMENT BY 5 START WITH 100`},
		run(t, seq(0, 0), seq(100, 5)),
	)

	require.Empty(t, run(t, seq(0, 0), seq(1, 1)), "zero is the default, 1")
}

// An enum value with a new name is a hint whose statement is RENAME VALUE, which
// keeps the rows, and a rename written enum.value=new_name takes it up (#189).
func TestEnumValueRenames(t *testing.T) {
	status := func(values ...string) *schema.Schema {
		return &schema.Schema{
			Enums: []*schema.Enum{{Name: "item_status", Values: values}},
			Tables: []*schema.Table{{
				Name:    "items",
				Columns: []*schema.Column{{Name: "status", Type: "item_status"}},
			}},
		}
	}

	t.Run("a value removed and one added are a hint", func(t *testing.T) {
		plan, err := schema.Diff(status("active", "banned"), status("active", "blocked"))
		require.NoError(t, err)
		require.Len(t, plan.Hints, 1)
		require.Equal(t, "item_status.banned=blocked", plan.Hints[0].Flag())

		require.Equal(
			t,
			"value banned of enum item_status was removed and blocked was added",
			plan.Hints[0].String(),
		)

		text, err := schema.Script(ddl(t), plan)
		require.NoError(t, err)

		require.Contains(
			t,
			text,
			`--   ALTER TYPE "item_status" RENAME VALUE 'banned' TO 'blocked';`,
		)
	})

	t.Run("the rename is one statement, with no warning", func(t *testing.T) {
		require.Equal(
			t,
			[]string{`ALTER TYPE "item_status" RENAME VALUE 'banned' TO 'blocked'`},
			run(
				t,
				status("active", "banned"),
				status("active", "blocked"),
				"item_status.banned=blocked",
			),
		)

		plan, err := schema.Diff(
			status("active", "banned"),
			status("active", "blocked"),
			"item_status.banned=blocked",
		)
		require.NoError(t, err)
		require.Empty(t, plan.Warnings())
		require.Empty(t, plan.Hints)
		require.False(t, plan.Online(), "a renamed value is usable at once")
	})

	t.Run("a default that names the value is written after the rename", func(t *testing.T) {
		from, to := status("active", "banned"), status("active", "blocked")
		from.Tables[0].Columns[0].Default = "'banned'"
		to.Tables[0].Columns[0].Default = "'blocked'"

		require.Equal(
			t,
			[]string{
				`ALTER TYPE "item_status" RENAME VALUE 'banned' TO 'blocked'`,
				`ALTER TABLE "items" ALTER COLUMN "status" SET DEFAULT 'blocked'`,
			},
			run(t, from, to, "item_status.banned=blocked"),
		)

		plan, err := schema.Diff(from, to, "item_status.banned=blocked")
		require.NoError(t, err)
		require.False(t, plan.Online(), "probe 67 runs it in one transaction")
	})

	t.Run("a value added before the renamed one comes after the rename", func(t *testing.T) {
		require.Equal(
			t,
			[]string{
				`ALTER TYPE "item_status" RENAME VALUE 'banned' TO 'blocked'`,
				`ALTER TYPE "item_status" ADD VALUE IF NOT EXISTS 'pending' BEFORE 'blocked'`,
			},
			run(
				t,
				status("active", "banned"),
				status("active", "pending", "blocked"),
				"item_status.banned=blocked",
			),
		)
	})

	t.Run("two values swap names through a spare one", func(t *testing.T) {
		require.Equal(
			t,
			[]string{
				`ALTER TYPE "item_status" RENAME VALUE 'a' TO 'ant_rename_1'`,
				`ALTER TYPE "item_status" RENAME VALUE 'b' TO 'a'`,
				`ALTER TYPE "item_status" RENAME VALUE 'ant_rename_1' TO 'b'`,
			},
			run(t, status("a", "b"), status("b", "a"), "item_status.a=b", "item_status.b=a"),
		)
	})

	t.Run("a value with a dot or a quote in it", func(t *testing.T) {
		from, to := status("v1.0", "it's"), status("v1.1", "it's")
		plan, err := schema.Diff(from, to)
		require.NoError(t, err)
		require.Len(t, plan.Hints, 1)
		require.Equal(t, `item_status."v1.0"="v1.1"`, plan.Hints[0].Flag())

		require.Equal(
			t,
			[]string{`ALTER TYPE "item_status" RENAME VALUE 'v1.0' TO 'v1.1'`},
			run(t, from, to, plan.Hints[0].Flag()),
		)

		require.Equal(
			t,
			[]string{`ALTER TYPE "item_status" RENAME VALUE 'it''s' TO 'its'`},
			run(t, status("it's"), status("its"), `item_status.it's=its`),
		)
	})

	t.Run("a rename that cannot keep the rows is refused", func(t *testing.T) {
		clash := status("active", "banned")
		clash.Tables = append(clash.Tables, &schema.Table{
			Name:    "item_status",
			Columns: []*schema.Column{{Name: "banned", Type: "text"}},
		})

		for _, c := range []struct {
			name   string
			from   *schema.Schema
			to     *schema.Schema
			rename string
			err    string
		}{
			{
				"a value the enum lacks",
				status("active", "banned"),
				status("active", "blocked"),
				"item_status.gone=blocked",
				"no value gone in enum item_status",
			},
			{
				"a new name the models lack",
				status("active", "banned"),
				status("active", "blocked"),
				"item_status.banned=blokced",
				"models have no value blokced in enum item_status; new values of item_status in the models: blocked",
			},
			{
				"onto a value the enum has",
				status("active", "banned"),
				status("active"),
				"item_status.banned=active",
				"enum item_status already has a value active",
			},
			{
				"an enum the models drop",
				status("active", "banned"),
				&schema.Schema{},
				"item_status.banned=blocked",
				"models have no enum item_status",
			},
			{
				"two onto one name",
				status("a", "b"),
				status("c"),
				"item_status.a=c,item_status.b=c",
				"enum item_status already has a value c",
			},
			{
				"a name that is a column and an enum value",
				clash,
				clash,
				"item_status.banned=blocked",
				"names more than one thing",
			},
		} {
			t.Run(c.name, func(t *testing.T) {
				_, err := schema.Diff(c.from, c.to, strings.Split(c.rename, ",")...)
				require.ErrorContains(t, err, c.err)
			})
		}
	})
}

// A script's comments hold no line break, which would end one early and make the
// rest of it SQL, and a name too long for the database is refused rather than
// cut.
func TestScriptSafety(t *testing.T) {
	odd := users()
	odd.Columns = append(
		odd.Columns,
		&schema.Column{Name: "a\nSELECT 1/0", Type: "text", Nullable: true},
	)

	plan, err := schema.Diff(of(odd), of(users()))
	require.NoError(t, err)

	script, err := schema.Script(ddl(t), plan)
	require.NoError(t, err)
	require.Contains(t, script, `-- WARNING: this drops column users.a\nSELECT 1/0 and its data.`)
	require.NotContains(t, script, "\nSELECT 1/0 and its data")

	long := users()
	long.Indexes = []*schema.Index{{
		Name:  strings.Repeat("i", 64),
		Parts: []schema.IndexPart{{Column: "name"}},
	}}

	plan, err = schema.Diff(of(users()), of(long))
	require.NoError(t, err)

	_, err = schema.Script(ddl(t), plan)
	require.ErrorContains(t, err, "is 64 bytes, and postgres keeps only 63")

	_, err = schema.Statements(ddl(t), plan)
	require.ErrorContains(t, err, "is 64 bytes")
}

// An identity column is filled by the database, through an identity or a
// serial's nextval, so a default given to it, or taken away, is no change, and a
// retype leaves the serial's default where it is (#225).
func TestIdentityDefaultIsNoChange(t *testing.T) {
	keyed := func(typ, def string) *schema.Schema {
		table := users()
		table.Columns[0] = &schema.Column{
			Name:     "id",
			Type:     typ,
			Identity: true,
			Default:  def,
		}

		return of(table)
	}

	serial := "nextval('users_id_seq'::regclass)"

	require.Empty(t, run(t, keyed("bigint", serial), keyed("bigint", "")), "removed")
	require.Empty(t, run(t, keyed("bigint", ""), keyed("bigint", serial)), "added")

	retyped := run(t, keyed("integer", serial), keyed("bigint", ""))
	require.Len(t, retyped, 1)
	require.Contains(t, retyped[0], `ALTER COLUMN "id" TYPE bigint`)
	require.NotContains(t, retyped[0], "DEFAULT", "the serial keeps its nextval")

	plain := of(users())
	plain.Tables[0].Columns[0] = &schema.Column{Name: "id", Type: "bigint", Default: serial}

	dropped := of(users())
	dropped.Tables[0].Columns[0] = &schema.Column{Name: "id", Type: "bigint"}

	require.Equal(
		t,
		[]string{`ALTER TABLE "users" ALTER COLUMN "id" DROP DEFAULT`},
		run(t, plain, dropped),
		"a column that is not an identity keeps its default as the model says",
	)
}

// A check or a partial index that compares a column holds values of the type it
// had, so on PostgreSQL both go before the type changes and come back after it,
// unless they compare the new type as they did the old one (#781).
func TestRetypeRebuildsWhatComparesTheColumn(t *testing.T) {
	plan := func(t *testing.T, database, from, to string) string {
		t.Helper()

		of := func(columnType string) *schema.Schema {
			return &schema.Schema{
				Dialect: database,
				Tables: []*schema.Table{
					{
						Name: "items",
						Columns: []*schema.Column{
							{Name: "ref", Type: columnType},
							{Name: "n", Type: "bigint"},
						},
						Checks: []*schema.Check{{Name: "items_ref", Expr: "ref <> 'x'"}},
						Indexes: []*schema.Index{{
							Name:  "items_n",
							Parts: []schema.IndexPart{{Column: "n"}},
							Where: "ref = 'y'",
						}},
					},
				},
			}
		}

		plan, err := schema.Diff(of(from), of(to))
		require.NoError(t, err)

		steps := make([]string, len(plan.Changes))

		for i, change := range plan.Changes {
			steps[i] = strings.TrimPrefix(reflect.TypeOf(change).String(), "schema.")
		}

		return strings.Join(steps, " ")
	}

	const (
		alone   = "AlterColumn"
		rebuilt = "DropConstraint DropIndex AlterColumn AddCheck CreateIndex"
	)

	for _, c := range []struct{ from, to, want string }{
		{"text", "uuid", rebuilt},
		{"uuid", "text", rebuilt},
		{"text", "citext", rebuilt},
		{"text", "char(3)", rebuilt},
		{"text", "integer", rebuilt},
		{"bigint", "integer", rebuilt},
		{"date", "timestamp", rebuilt},
		{"timestamp", "timestamptz", rebuilt},
		{"json", "jsonb", rebuilt},
		{"integer[]", "bigint[]", rebuilt},
		{"float(24)[]", "float(53)[]", rebuilt},
		{"float(25)[]", "FLOAT ( 24 )[]", rebuilt},
		{"float(24)[]", "real[]", alone},
		{"float(25)[]", "double precision[]", alone},
		{"varchar(3)[]", "text[]", rebuilt},
		{"varchar(10)", "varchar(20)", alone},
		{"varchar(10)", "text", alone},
		{"text", "character varying(10)", alone},
		{"varchar(3)[]", "varchar(9)[]", alone},
		{"integer", "bigint", alone},
		{"int4", "numeric(10,2)", alone},
		{"numeric(10,2)", "decimal(12,2)", alone},
		{"timestamp(3) with time zone", "timestamptz", alone},
	} {
		t.Run(c.from+" to "+c.to, func(t *testing.T) {
			require.Equal(t, c.want, plan(t, "postgres", c.from, c.to))
		})
	}

	for _, database := range []string{"mysql", "mariadb", "sqlite", "sqlserver"} {
		t.Run(database, func(t *testing.T) {
			require.Equal(t, alone, plan(t, database, "text", "uuid"))
		})
	}
}
