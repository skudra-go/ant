package value_handling

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/secure"
)

type EchoStock struct {
	ID     int64
	Name   string `ant:"unique"`
	Secret secure.Value[string]
}

type EchoCode struct {
	ID   int64
	Name string
	Code secure.Exact[string]
}

var EchoStocks = ant.Fields[EchoStock]()

func (EchoStock) Configure(b *ant.ModelBuilder[EchoStock]) {
	b.Column(&EchoStocks.Secret).Nullable().Default("NULL")
}

type EchoStockDB struct {
	ant.Context
	Stocks   ant.Table[EchoStock]
	Codes    ant.Table[EchoCode]
	Pointers ant.Table[EchoPointerLogin]
}

// A column with a default takes the default for a zero, so no value of the row
// reaches the driver. The placeholder is refused there too (#854).
func TestEncryptedEchoWithDefault(t *testing.T) {
	testdb.Serial(t)
	require.NoError(t, secure.SetKeys("k", map[string][]byte{"k": make([]byte, 32)}))

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[EchoStockDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		echo := func(t *testing.T, name string) *EchoStock {
			t.Helper()

			var in EchoStock
			decodeEcho(t, &in, `{"Name":%q,"Secret":"[encrypted]"}`, name)

			return &in
		}

		read := func(t *testing.T, name string) *EchoStock {
			t.Helper()

			row, err := db.Stocks.Where(ant.Eq(&EchoStocks.Name, name)).First(ctx)
			require.NoError(t, err)

			return row
		}

		refused := func(t *testing.T, err error) {
			t.Helper()
			require.ErrorContains(t, err, "[encrypted]")
		}

		upsert := ant.WithConflict(
			ant.OnConflict(&EchoStocks.Name).DoUpdate(ant.F(&EchoStocks.Secret)),
		)

		onConflict := func(t *testing.T) {
			t.Helper()

			if !dialect.Supports(target.Dialect, dialect.OnConflict) {
				t.Skip("no ON CONFLICT")
			}
		}

		for name, first := range map[string]bool{"first": true, "last": false} {
			t.Run("mixed upsert, placeholder "+name, func(t *testing.T) {
				onConflict(t)

				old := "stock-" + name
				require.NoError(
					t,
					db.Stocks.Insert(ctx, &EchoStock{Name: old, Secret: secure.New("kept")}),
				)

				rows := []*EchoStock{{Name: "new-" + name, Secret: secure.New("")}, echo(t, old)}

				if first {
					rows[0], rows[1] = rows[1], rows[0]
				}

				_, err := db.Stocks.InsertMany(ctx, rows, upsert)

				require.Equal(t, "kept", read(t, old).Secret.V, "the stored secret was lost")
				refused(t, err)

				_, err = db.Stocks.Where(ant.Eq(&EchoStocks.Name, "new-"+name)).First(ctx)
				require.ErrorIs(t, err, ant.ErrNotFound)
			})
		}

		t.Run("mixed upsert in several statements", func(t *testing.T) {
			onConflict(t)

			require.NoError(
				t,
				db.Stocks.Insert(ctx, &EchoStock{Name: "split", Secret: secure.New("kept")}),
			)

			_, err := db.Stocks.InsertMany(
				ctx,
				[]*EchoStock{
					{Name: "split-a", Secret: secure.New("")},
					{Name: "split-b", Secret: secure.New("b")},
					echo(t, "split"),
				},
				upsert,
				ant.BatchSize(1),
			)

			require.Equal(t, "kept", read(t, "split").Secret.V, "the stored secret was lost")
			refused(t, err)

			count, err := db.Stocks.Where(ant.In(&EchoStocks.Name, "split-a", "split-b")).Count(ctx)
			require.NoError(t, err)
			require.Zero(t, count, "a refused write left rows")
		})

		t.Run("an empty secret still upserts", func(t *testing.T) {
			onConflict(t)

			require.NoError(
				t,
				db.Stocks.Insert(ctx, &EchoStock{Name: "clear", Secret: secure.New("old")}),
			)

			_, err := db.Stocks.InsertMany(
				ctx,
				[]*EchoStock{
					{Name: "clear-new", Secret: secure.New("")},
					{Name: "clear", Secret: secure.New("")},
				},
				upsert,
			)
			require.NoError(t, err)
			require.Empty(t, read(t, "clear").Secret.V)
		})

		for name, write := range map[string]func(*EchoStock) error{
			"Insert": func(e *EchoStock) error { return db.Stocks.Insert(ctx, e) },
			"InsertMany": func(e *EchoStock) error {
				_, err := db.Stocks.InsertMany(ctx, []*EchoStock{e})

				return err
			},
			"SaveChanges": func(e *EchoStock) error {
				s := ant.Session(db)
				if err := ant.Add(ctx, s, e); err != nil {
					return err
				}

				return s.SaveChanges(ctx)
			},
			"Upsert": func(e *EchoStock) error {
				_, err := db.Stocks.Upsert(ctx, e, ant.OnConflict(&EchoStocks.Name))

				return err
			},
			"DoNothing": func(e *EchoStock) error {
				_, err := db.Stocks.Upsert(ctx, e, ant.OnConflict(&EchoStocks.Name).DoNothing())

				return err
			},
			"PrepareBulk": func(e *EchoStock) error {
				_, err := ant.PrepareBulk(db, []*EchoStock{e})

				return err
			},
		} {
			t.Run("defaulted/"+name, func(t *testing.T) {
				if name == "Upsert" || name == "DoNothing" {
					onConflict(t)
				}

				refused(t, write(echo(t, "defaulted-"+name)))
			})
		}

		for name, insert := range map[string]func(*EchoStockDB, *EchoStock) error{
			"Insert": func(tx *EchoStockDB, e *EchoStock) error { return tx.Stocks.Insert(ctx, e) },
			"InsertMany": func(tx *EchoStockDB, e *EchoStock) error {
				_, err := tx.Stocks.InsertMany(ctx, []*EchoStock{e})

				return err
			},
			"SaveChanges": func(tx *EchoStockDB, e *EchoStock) error {
				if err := ant.Add(ctx, tx, e); err != nil {
					return err
				}

				return tx.SaveChanges(ctx)
			},
			"Upsert": func(tx *EchoStockDB, e *EchoStock) error {
				_, err := tx.Stocks.Upsert(ctx, e, ant.OnConflict(&EchoStocks.Name))

				return err
			},
			"SaveChanges of two": func(tx *EchoStockDB, e *EchoStock) error {
				other := &EchoStock{Name: e.Name + "-2", Secret: secure.New("")}
				if err := errors.Join(ant.Add(ctx, tx, e), ant.Add(ctx, tx, other)); err != nil {
					return err
				}

				return tx.SaveChanges(ctx)
			},
		} {
			t.Run("rollback keeps an empty secret known/"+name, func(t *testing.T) {
				if name == "Upsert" {
					onConflict(t)
				}

				stop := errors.New("stop")
				e := &EchoStock{Name: "rolled-" + name, Secret: secure.New("")}

				require.ErrorIs(
					t,
					ant.Session(db).Tx(ctx, func(tx *EchoStockDB) error {
						require.NoError(t, insert(tx, e))

						return stop
					}),
					stop,
				)

				require.Equal(t, secure.New(""), e.Secret)
				decodeEcho(t, e, `{"Secret":"[encrypted]"}`)
				require.NoError(t, db.Stocks.Insert(ctx, e))
			})
		}

		t.Run("a failed InsertMany keeps an empty secret known", func(t *testing.T) {
			require.NoError(t, db.Stocks.Insert(ctx, &EchoStock{Name: "taken"}))

			rows := []*EchoStock{
				{Name: "failed", Secret: secure.New("")},
				{Name: "taken", Secret: secure.New("")},
			}
			_, err := db.Stocks.InsertMany(ctx, rows, ant.BatchSize(1))
			require.True(t, ant.IsUniqueViolation(err), "%v", err)
			require.Equal(t, secure.New(""), rows[0].Secret)
			require.Equal(t, secure.New(""), rows[1].Secret)
		})

		t.Run("escaped placeholder", func(t *testing.T) {
			c := &EchoCode{Name: "a", Code: secure.NewExact("kept")}
			require.NoError(t, db.Codes.Insert(ctx, c))

			var in EchoCode
			decodeEcho(t, &in, `{"ID":%d,"Name":"b","Code":"\u005bencrypted]"}`, c.ID)
			refused(t, db.Codes.Update(ctx, &in))

			loaded, err := db.Codes.Find(ctx, c.ID)
			require.NoError(t, err)
			decodeEcho(t, loaded, `{"Code":"\u005bencrypted\u005d"}`)
			require.Equal(t, "kept", loaded.Code.V)

			var v secure.Value[string]
			require.NoError(t, json.Unmarshal([]byte(`"\u005bencrypted]"`), &v))
			require.Empty(t, v.V)
		})

		t.Run("a key names no value", func(t *testing.T) {
			c := &EchoCode{Name: "a", Code: secure.NewExact("kept")}
			require.NoError(t, db.Codes.Insert(ctx, c))

			var in EchoCode
			decodeEcho(t, &in, `{"ID":%d,"Name":"b","Code":"[encrypted]"}`, c.ID)
			in.Code.Key = "k"
			err := db.Codes.Update(ctx, &in)

			got, ferr := db.Codes.Find(ctx, c.ID)
			require.NoError(t, ferr)
			require.Equal(t, "kept", got.Code.V, "the stored code was lost")
			refused(t, err)
		})

		t.Run("an equal Exact is no change", func(t *testing.T) {
			c := &EchoCode{Name: "a", Code: secure.NewExact("")}
			require.NoError(t, db.Codes.Insert(ctx, c))

			s := ant.Session(db)
			loaded, err := s.Codes.Find(ctx, c.ID)
			require.NoError(t, err)

			loaded.Code = secure.Exact[string]{V: ""}
			changed, err := s.HasChanges(ctx)
			require.NoError(t, err)
			require.False(t, changed)
			require.Equal(t, secure.NewExact(""), secure.EachKey("")[0])
			require.Equal(t, secure.NewExact(0), secure.EachKey(0)[0])
		})

		for name, save := range map[string]func(*EchoStockDB, *EchoPointerLogin) error{
			"SaveChanges": func(s *EchoStockDB, _ *EchoPointerLogin) error {
				return s.SaveChanges(ctx)
			},
			"Update": func(s *EchoStockDB, l *EchoPointerLogin) error {
				return s.Pointers.Update(ctx, l)
			},
		} {
			t.Run("writeonly pointer/"+name, func(t *testing.T) {
				pw := secure.New("pw")
				l := &EchoPointerLogin{Name: "ann", Secret: &pw}
				require.NoError(t, db.Pointers.Insert(ctx, l))

				s := ant.Session(db)
				loaded, err := s.Pointers.Find(ctx, l.ID)
				require.NoError(t, err)
				decodeEcho(t, loaded, `{"Name":"bea","Secret":"[encrypted]"}`)
				werr := save(s, loaded)

				raw, err := ant.Raw[string](
					db, "SELECT secret FROM echo_pointer_logins WHERE id = ?", l.ID,
				).First(ctx)
				require.NoError(t, err)

				var kept secure.Value[string]
				require.NoError(t, kept.Scan(*raw))
				require.Equal(t, "pw", kept.V, "the stored secret was lost")
				require.NoError(t, werr)

				got, err := db.Pointers.Find(ctx, l.ID)
				require.NoError(t, err)
				require.Equal(t, "bea", got.Name)
			})
		}
	})
}
