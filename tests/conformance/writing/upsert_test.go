package writing

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceUpsert(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		conflict := ant.OnConflict(&fixture.Users.Email).DoUpdate(ant.F(&fixture.Users.Age))

		if !fixture.Has(target, dialect.OnConflict) {
			_, err := app.Users.Upsert(
				ctx,
				&fixture.User{Name: "a", Email: "a@x", Age: 1},
				conflict,
			)
			require.ErrorIs(t, err, ant.ErrUnsupported)

			return
		}

		first := &fixture.User{Name: "first", Email: "same@x", Age: 1}
		inserted, err := app.Users.Upsert(ctx, first, conflict)
		require.NoError(t, err)
		require.True(t, inserted)
		require.NotZero(t, first.ID)

		second := &fixture.User{Name: "second", Email: "same@x", Age: 2}
		_, err = app.Users.Upsert(ctx, second, conflict)
		require.NoError(t, err)
		require.Equal(t, first.ID, second.ID, "the stored row came back")
		require.Equal(t, "first", second.Name)

		stored, err := app.Users.NoTracking().Where(ant.Eq(&fixture.Users.ID, first.ID)).First(ctx)
		require.NoError(t, err)
		require.Equal(t, 2, stored.Age)

		third := &fixture.User{Name: "third", Email: "same@x", Age: 3}
		wrote, err := app.Users.Upsert(ctx, third, ant.OnConflict(&fixture.Users.Email).DoNothing())
		require.NoError(t, err)
		require.False(t, wrote)
		require.Zero(t, third.ID)

		n, err := app.Users.InsertMany(
			ctx,
			[]*fixture.User{{Name: "fourth", Email: "same@x"}, {Name: "fifth", Email: "new@x"}},
			ant.WithConflict(ant.OnConflict(&fixture.Users.Email).DoNothing()),
		)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}

// Defaulted has columns the database fills when the entity leaves them zero.
// An upsert whose conflict is on the generated key, of an entity that has none
// yet, inserts the row and reads it back. MySQL and MariaDB read it back by the
// conflict's columns, and so by a key of zero, and reported that nothing was
// written, with no hooks run, though the row was in.
func TestConformanceUpsertOnAZeroGeneratedKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.OnConflict) {
			t.Skipf("%s has no upsert", target.Name)
		}

		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		user := &fixture.User{Name: "new", Email: "new@x", Age: 1}
		wrote, err := app.Users.Upsert(ctx, user, ant.OnConflict(&fixture.Users.ID))
		require.NoError(t, err)
		require.True(t, wrote)
		require.NotZero(t, user.ID)

		stored, err := app.Users.NoTracking().Find(ctx, user.ID)
		require.NoError(t, err)
		require.Equal(t, "new@x", stored.Email)
	})
}

type nullableUpsertCode struct {
	sql.NullString
	calls *int
}

func (nullableUpsertCode) ColumnType(string) string { return "varchar(80)" }

func (v nullableUpsertCode) Value() (driver.Value, error) {
	if v.calls != nil {
		(*v.calls)++
	}

	return v.NullString.Value()
}

func TestConformanceUpsertReadsBackUnsetConflictColumns(t *testing.T) {
	type member struct {
		ID    int64
		Email *string `ant:"unique"`
		Alias string  `ant:"unique,default='starter'"`
		Slug  string  `ant:"unique"`
		Name  string
		Code  *nullableUpsertCode `ant:"unique"`
	}

	type serverKeyMember struct {
		ID    string  `ant:"default='starter'"`
		Email *string `ant:"unique"`
	}

	type memberDB struct {
		ant.Context
		Members    ant.Table[member]
		ServerKeys ant.Table[serverKeyMember]
	}

	members := ant.Fields[member]()
	serverKeys := ant.Fields[serverKeyMember]()

	testdb.ForOnly(
		t,
		[]string{"postgres", "sqlite", "mysql", "mariadb"},
		func(t *testing.T, target testdb.Target) {
			ctx := t.Context()
			db, err := ant.Wrap[memberDB](target.Dialect, target.DB)
			require.NoError(t, err)
			require.NoError(t, db.EnsureCreated(ctx))

			t.Run("NULL conflict column with generated key", func(t *testing.T) {
				first := &member{Alias: "custom", Slug: "first", Name: "original"}
				conflict := ant.OnConflict(&members.Email).DoUpdate(ant.F(&members.Name))
				wrote, err := db.Members.Upsert(ctx, first, conflict)
				require.NoError(t, err)
				require.True(t, wrote)
				require.NotZero(t, first.ID)
				stored, err := db.Members.Find(ctx, first.ID)
				require.NoError(t, err)
				require.Equal(t, first, stored)

				if dialect.SyntaxOf(target.Dialect).DuplicateKey {
					other := &member{Alias: "unused", Slug: first.Slug, Name: "must not replace"}
					wrote, err := db.Members.Upsert(ctx, other, conflict)
					require.NoError(t, err)
					require.False(t, wrote)

					stored, err := db.Members.Find(ctx, first.ID)
					require.NoError(t, err)
					require.Equal(t, "original", stored.Name)
				}
			})

			t.Run("defaulted conflict column with supplied key", func(t *testing.T) {
				conflict := ant.OnConflict(&members.Alias).DoNothing()
				abort := errors.New("abort")
				require.ErrorIs(
					t,
					db.Tx(ctx, func(tx *memberDB) error {
						row := &member{ID: 100, Slug: "default alias"}
						wrote, err := tx.Members.Upsert(ctx, row, conflict)
						require.NoError(t, err)
						require.True(t, wrote)
						require.Equal(t, "starter", row.Alias)
						require.EqualValues(t, 100, row.ID)

						second := &member{ID: 101, Slug: "same default alias"}
						wrote, err = tx.Members.Upsert(ctx, second, conflict)
						require.NoError(t, err)
						require.False(t, wrote)

						return abort
					}),
					abort,
				)

				_, err := db.Members.Find(ctx, int64(100))
				require.ErrorIs(t, err, ant.ErrNotFound)
			})

			t.Run("defaulted conflict column updates the row that has it", func(t *testing.T) {
				conflict := ant.OnConflict(&members.Alias).DoUpdate(ant.F(&members.Name))

				first := &member{Slug: "starter", Name: "first"}
				wrote, err := db.Members.Upsert(ctx, first, conflict)
				require.NoError(t, err)
				require.True(t, wrote)

				second := &member{Slug: "unused starter", Name: "second"}
				wrote, err = db.Members.Upsert(ctx, second, conflict)
				require.NoError(t, err)
				require.True(t, wrote)
				require.Equal(t, first.ID, second.ID)

				// Writing the values the row holds is still a write.
				wrote, err = db.Members.Upsert(
					ctx,
					&member{Slug: "again", Name: "second"},
					conflict,
				)
				require.NoError(t, err)
				require.True(t, wrote)

				stored, err := db.Members.Find(ctx, first.ID)
				require.NoError(t, err)
				require.Equal(t, "second", stored.Name)
				require.Equal(t, "starter", stored.Alias)
			})

			if dialect.SyntaxOf(target.Dialect).DuplicateKey {
				t.Run("non-nil valuer binding NULL", func(t *testing.T) {
					calls := 0
					row := &member{
						Alias: "valuer",
						Slug:  "valuer",
						Code:  &nullableUpsertCode{calls: &calls},
					}
					wrote, err := db.Members.Upsert(
						ctx,
						row,
						ant.OnConflict(&members.Code).DoNothing(),
					)
					require.NoError(t, err)
					require.True(t, wrote)
					require.Equal(t, 1, calls)
					require.NotZero(t, row.ID)
				})

				t.Run("no usable primary key for read-back", func(t *testing.T) {
					withoutAutoTx, err := ant.Wrap[memberDB](
						target.Dialect,
						target.DB,
						ant.WithoutAutoTx(),
					)
					require.NoError(t, err)

					wrote, err := withoutAutoTx.ServerKeys.Upsert(
						ctx,
						&serverKeyMember{},
						ant.OnConflict(&serverKeys.Email),
					)
					require.ErrorIs(t, err, ant.ErrUnsupported)
					require.False(t, wrote)

					n, err := db.ServerKeys.Count(ctx)
					require.NoError(t, err)
					require.Zero(t, n)
				})

				t.Run("conflict column from another model", func(t *testing.T) {
					existing := &member{Alias: "wrong column", Slug: "wrong column"}
					require.NoError(t, db.Members.Insert(ctx, existing))

					wrote, err := db.Members.Upsert(
						ctx,
						existing,
						ant.OnConflict(&fixture.Users.Age).DoNothing(),
					)
					require.ErrorIs(t, err, ant.ErrWrongModel)
					require.False(t, wrote)
				})
			}
		},
	)
}

type Defaulted struct {
	ID    int64
	Email string
	Score int  `ant:"default=10"`
	Tier  *int `ant:"default=3"`
}

func (Defaulted) Configure(b *ant.ModelBuilder[Defaulted]) {
	b.Table("conf_defaulteds")
	b.Index(&Defaulteds.Email).Unique()
}

var Defaulteds = ant.Fields[Defaulted]()

type DefaultedDB struct {
	ant.Context
	Rows ant.Table[Defaulted]
}

// A zero field with a default is left to the database on insert, but the
// update an upsert makes writes the value the entity holds, as Update does: the
// row an insert offers holds the database's default in that column, and copying
// it set a user that was synced as inactive back to active (#142). Each
// InsertMany statement holds rows that leave the same columns to their
// defaults, so each can write the value its rows hold.
func TestConformanceUpsertZeroDefault(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.OnConflict) {
			t.Skip("no upsert on " + target.Name)
		}

		ctx := t.Context()
		_, err := target.DB.ExecContext(ctx, `CREATE TABLE conf_defaulteds (
			id BIGINT PRIMARY KEY,
			email VARCHAR(50) NOT NULL UNIQUE,
			score INT NOT NULL DEFAULT 10,
			tier INT DEFAULT 3)`)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE conf_defaulteds")
		})

		db, err := ant.Open[DefaultedDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		five := 5

		stored := func(email string) (int, *int) {
			t.Helper()

			row, err := db.Rows.NoTracking().Where(ant.Eq(&Defaulteds.Email, email)).Single(ctx)
			require.NoError(t, err)

			return row.Score, row.Tier
		}

		for i, email := range []string{"a@x", "b@x", "c@x", "d@x", "e@x"} {
			require.NoError(t, db.Rows.Insert(ctx, &Defaulted{
				ID:    int64(i + 1),
				Email: email,
				Score: 5,
				Tier:  &five,
			}))
		}

		t.Run("the update writes the zero it was given", func(t *testing.T) {
			e := &Defaulted{ID: 100, Email: "a@x"}
			_, err := db.Rows.Upsert(ctx, e, ant.OnConflict(&Defaulteds.Email))
			require.NoError(t, err)

			score, tier := stored("a@x")
			require.Equal(t, 0, score)
			require.Nil(t, tier)
			require.Equal(t, 0, e.Score, "the entity gets the stored row")
			require.Nil(t, e.Tier)
			require.EqualValues(t, 1, e.ID)
		})

		t.Run("a column named in DoUpdate too", func(t *testing.T) {
			e := &Defaulted{ID: 100, Email: "b@x"}
			_, err := db.Rows.Upsert(
				ctx,
				e,
				ant.OnConflict(&Defaulteds.Email).DoUpdate(ant.F(&Defaulteds.Score)),
			)
			require.NoError(t, err)

			score, tier := stored("b@x")
			require.Equal(t, 0, score)
			require.Equal(t, 5, *tier, "a column DoUpdate leaves out keeps its value")
		})

		t.Run("an insert still gets the defaults", func(t *testing.T) {
			e := &Defaulted{ID: 50, Email: "new@x"}
			inserted, err := db.Rows.Upsert(ctx, e, ant.OnConflict(&Defaulteds.Email))
			require.NoError(t, err)
			require.True(t, inserted)
			require.Equal(t, 10, e.Score)
			require.Equal(t, 3, *e.Tier)
		})

		t.Run("InsertMany, rows that differ in what they leave zero", func(t *testing.T) {
			seven := 7
			rows := []*Defaulted{
				{ID: 200, Email: "c@x"},
				{
					ID:    201,
					Email: "d@x",
					Score: 7,
					Tier:  &seven,
				},
				{ID: 202, Email: "e@x", Score: 7},
				{ID: 203, Email: "many@x"},
			}

			_, err := db.Rows.InsertMany(
				ctx,
				rows,
				ant.WithConflict(ant.OnConflict(&Defaulteds.Email)),
			)
			require.NoError(t, err)

			score, tier := stored("c@x")
			require.Equal(t, 0, score)
			require.Nil(t, tier)

			score, tier = stored("d@x")
			require.Equal(t, 7, score)
			require.Equal(t, 7, *tier)

			score, tier = stored("e@x")
			require.Equal(t, 7, score)
			require.Nil(t, tier)

			score, tier = stored("many@x")
			require.Equal(t, 10, score, "a new row gets the defaults")
			require.Equal(t, 3, *tier)
		})
	})
}

// A rolled back Upsert takes back what it filled in, as a rolled back Insert
// does: the generated key and the timestamps, and the entity is no longer
// tracked, so the next save inserts it.
func TestConformanceUpsertRollback(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.OnConflict) {
			t.Skip("no upsert on " + target.Name)
		}

		app := fixture.OpenApp(t, target)
		ctx := t.Context()
		stop := errors.New("stop")
		u := &fixture.User{Name: "a", Email: "a@x", Age: 1}

		err := app.Tx(ctx, func(tx *fixture.AppDB) error {
			if _, err := tx.Users.Upsert(ctx, u, ant.OnConflict(&fixture.Users.Email)); err != nil {
				return err
			}

			return stop
		})
		require.ErrorIs(t, err, stop)
		require.Zero(t, u.ID, "the rolled back key was taken back")
		require.True(t, u.CreatedAt.IsZero(), "the rolled back stamp was taken back")

		entry, err := ant.Entry(ctx, app, u)
		require.NoError(t, err)
		require.Equal(t, ant.Detached, entry.State())

		require.NoError(t, ant.Add(ctx, app, u))
		require.NoError(t, app.SaveChanges(ctx))
		require.Equal(t, 1, fixture.CountRows(t, target.DB, "users"))
	})
}

// An upsert's update branch stamps UpdatedAt, as Update and Merge do, unless
// the clause assigns it. Without that, DoUpdate left it as it was and the
// default clause wrote back the struct's old value.
func TestConformanceUpsertUpdatedAt(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.OnConflict) {
			t.Skip("no upsert")
		}

		ctx := t.Context()
		now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
		app, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithNow(func() time.Time {
				return now
			}),
		)
		require.NoError(t, err)
		t.Cleanup(func() { app.Close() })

		stored := func() time.Time {
			t.Helper()

			u, err := app.Users.NoTracking().
				Where(ant.Eq(&fixture.Users.Email, "same@x")).
				First(ctx)
			require.NoError(t, err)

			return u.UpdatedAt.UTC()
		}

		byEmail := ant.OnConflict(&fixture.Users.Email)
		inserted := now

		_, err = app.Users.Upsert(
			ctx,
			&fixture.User{Name: "a", Email: "same@x"},
			byEmail.DoUpdate(ant.F(&fixture.Users.Age)),
		)
		require.NoError(t, err)
		require.Equal(t, inserted, stored())

		now = now.Add(time.Hour)
		second := &fixture.User{Name: "b", Email: "same@x", Age: 2}
		_, err = app.Users.Upsert(ctx, second, byEmail.DoUpdate(ant.F(&fixture.Users.Age)))
		require.NoError(t, err)
		require.Equal(t, now, stored(), "DoUpdate")

		now = now.Add(time.Hour)

		loaded, err := app.Users.NoTracking().
			Where(ant.Eq(&fixture.Users.Email, "same@x")).
			First(ctx)
		require.NoError(t, err)

		loaded.Name = "c"
		_, err = app.Users.Upsert(ctx, loaded, byEmail)
		require.NoError(t, err)
		require.Equal(t, now, stored(), "the default clause, from a loaded copy")
		require.Equal(t, now, loaded.UpdatedAt.UTC(), "the entity gets the stored value")

		now = now.Add(time.Hour)

		_, err = app.Users.InsertMany(
			ctx,
			[]*fixture.User{{Name: "d", Email: "same@x", Age: 4}},
			ant.WithConflict(byEmail.DoUpdate(ant.F(&fixture.Users.Age))),
		)
		require.NoError(t, err)
		require.Equal(t, now, stored(), "InsertMany with a conflict")

		now = now.Add(time.Hour)
		mine := time.Date(2020, 5, 5, 5, 5, 5, 0, time.UTC)
		own := &fixture.User{Name: "e", Email: "same@x"}
		own.UpdatedAt = mine
		_, err = app.Users.Upsert(ctx, own, byEmail.DoUpdate(ant.F(&fixture.Users.UpdatedAt)))
		require.NoError(t, err)
		require.Equal(t, mine, stored(), "a clause that assigns UpdatedAt keeps its value")
	})
}

// SoftProduct is soft-deleted, and unique by SKU.
type SoftProduct struct {
	ID        int64
	SKU       string `ant:"unique"`
	Status    string
	DeletedAt ant.DeletedAt
}

var SoftProducts = ant.Fields[SoftProduct]()

type SoftProductDB struct {
	ant.Context
	Products ant.Table[SoftProduct]
}

// An upsert's default update leaves DeletedAt as it is, so a product deleted in
// the shop stays deleted when the next feed upserts it; naming DeletedAt in
// DoUpdate restores it on purpose (#380).
func TestConformanceUpsertKeepsASoftDelete(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.OnConflict) &&
			!dialect.SyntaxOf(target.Dialect).DuplicateKey {
			t.Skip("no conflict target on " + target.Name)
		}

		ctx := t.Context()

		db, err := ant.Open[SoftProductDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))

		mug := &SoftProduct{SKU: "MUG-1", Status: "old"}
		require.NoError(t, db.Products.Insert(ctx, mug))

		_, err = db.Products.Where(ant.Eq(&SoftProducts.SKU, "MUG-1")).Delete(ctx)
		require.NoError(t, err)

		_, err = db.Products.Upsert(
			ctx,
			&SoftProduct{SKU: "MUG-1", Status: "in stock"},
			ant.OnConflict(&SoftProducts.SKU),
		)
		require.NoError(t, err)

		count, err := db.Products.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, count, "still deleted")

		_, err = db.Products.InsertMany(
			ctx,
			[]*SoftProduct{{SKU: "MUG-1", Status: "again"}},
			ant.WithConflict(ant.OnConflict(&SoftProducts.SKU)),
		)
		require.NoError(t, err)

		count, err = db.Products.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, count, "InsertMany keeps it deleted too")

		_, err = db.Products.Upsert(
			ctx,
			&SoftProduct{SKU: "MUG-1", Status: "back"},
			ant.OnConflict(&SoftProducts.SKU).
				DoUpdate(ant.F(&SoftProducts.Status), ant.F(&SoftProducts.DeletedAt)),
		)
		require.NoError(t, err)

		back, err := db.Products.Where(ant.Eq(&SoftProducts.SKU, "MUG-1")).First(ctx)
		require.NoError(t, err)
		require.Equal(t, "back", back.Status)
	})
}
