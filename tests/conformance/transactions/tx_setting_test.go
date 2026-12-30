package transactions

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// SetNote has a column that a statement reads the setting into, and a rule that is
// checked at COMMIT.
type SetNote struct {
	ID     int64
	Who    string
	Code   string
	Labels []string
}

func (SetNote) Configure(b *ant.ModelBuilder[SetNote]) { b.Table("set_notes") }

type SetNoteDB struct {
	ant.Context
	Notes ant.Table[SetNote]
}

var SetNotes = ant.Fields[SetNote]()

type whoKey struct{}

var errNobody = errors.New("nobody")

func as(ctx context.Context, who string) context.Context {
	return context.WithValue(ctx, whoKey{}, who)
}

func whoIs(ctx context.Context) (string, error) {
	who, ok := ctx.Value(whoKey{}).(string)
	if !ok {
		return "", errNobody
	}

	return who, nil
}

// Every way to run a statement has the setting, from the context it was run with, and
// gives its connection back without it.
func TestConformanceTxSetting(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		_, err := target.DB.ExecContext(t.Context(), `CREATE TABLE set_notes (
			id BIGSERIAL PRIMARY KEY,
			who TEXT NOT NULL,
			code TEXT NOT NULL,
			labels TEXT[] NOT NULL,
			UNIQUE (code) DEFERRABLE INITIALLY DEFERRED
		)`)
		require.NoError(t, err)

		db, err := ant.Open[SetNoteDB](
			t.Context(),
			target.Dialect,
			target.DSN,
			ant.WithTxSetting("app.who", whoIs),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		// A statement that kept its connection would stop the next one for good.
		db.DB().SetMaxOpenConns(1)

		ann, bob := as(t.Context(), "ann"), as(t.Context(), "bob")

		who := func(t *testing.T, ctx context.Context, db *SetNoteDB, name string) string {
			t.Helper()

			got, err := ant.Raw[string](
				db,
				"SELECT COALESCE(current_setting('"+name+"', true), '')",
			).First(ctx)
			require.NoError(t, err)

			return *got
		}

		clean := func(t *testing.T) {
			t.Helper()

			var left string

			require.NoError(t, db.DB().QueryRowContext(
				t.Context(),
				"SELECT COALESCE(current_setting('app.who', true), '')",
			).Scan(&left))

			require.Empty(t, left)
		}

		t.Run("the value is the statement's context's", func(t *testing.T) {
			require.Equal(t, "ann", who(t, ann, db, "app.who"))
			require.Equal(t, "bob", who(t, bob, db, "app.who"))
			clean(t)
		})

		t.Run("a value may hold any text", func(t *testing.T) {
			for _, value := range []string{"", "it's", `"; DROP TABLE set_notes; --`, "ünï 🐜"} {
				require.Equal(t, value, who(t, as(t.Context(), value), db, "app.who"))
			}
		})

		t.Run("writes and reads of every kind", func(t *testing.T) {
			note := &SetNote{Who: "ann", Code: "one", Labels: []string{"a", "b"}}
			require.NoError(t, db.Notes.Insert(ann, note))
			require.NotZero(t, note.ID)

			n, err := db.Notes.Where(ant.Eq(&SetNotes.ID, note.ID)).
				Update(bob, ant.SetExpr(&SetNotes.Who, ant.SQL[string]("current_setting('app.who')")))
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			got, err := db.Notes.Find(ann, note.ID)
			require.NoError(t, err)

			require.Equal(
				t,
				&SetNote{
					ID:     note.ID,
					Who:    "bob",
					Code:   "one",
					Labels: []string{"a", "b"},
				},
				got,
			)

			for note, err := range db.Notes.Query().Each(ann) {
				require.NoError(t, err)
				require.Equal(t, []string{"a", "b"}, note.Labels)

				break
			}

			clean(t)
		})

		t.Run("a failed statement gives its connection back", func(t *testing.T) {
			for range 3 {
				_, err := ant.Raw[int](db, "SELECT 1 / 0").First(ann)
				require.ErrorContains(t, err, "division by zero")

				_, err = db.Notes.Count(t.Context())
				require.ErrorIs(t, err, errNobody)
			}

			clean(t)
		})

		t.Run("a commit that fails fails the write", func(t *testing.T) {
			err := db.Notes.Insert(ann, &SetNote{Who: "ann", Code: "one", Labels: []string{}})
			require.True(t, ant.IsUniqueViolation(err), "%v", err)

			n, err := db.Notes.Count(ann)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})

		t.Run("a session adds and replaces settings", func(t *testing.T) {
			session := ant.Session(
				db,
				ant.WithTxSetting("app.who", func(context.Context) (string, error) {
					return "cat", nil
				}),
				ant.WithTxSetting("app.why", func(context.Context) (string, error) {
					return "fun", nil
				}),
			)
			require.Equal(t, "cat", who(t, ann, session, "app.who"))
			require.Equal(t, "fun", who(t, ann, session, "app.why"))

			require.NoError(t, session.Tx(ann, func(tx *SetNoteDB) error {
				require.Equal(t, "cat", who(t, ann, tx, "app.who"))

				return nil
			}))

			require.Equal(t, "ann", who(t, ann, db, "app.who"))
			require.Empty(t, who(t, ann, db, "app.why"))
			require.Equal(t, "ann", who(t, ann, ant.Session(db), "app.who"))
		})

		t.Run("a transaction keeps the value it began with", func(t *testing.T) {
			require.NoError(t, db.Tx(ann, func(tx *SetNoteDB) error {
				require.Equal(t, "ann", who(t, bob, tx, "app.who"))

				return tx.Tx(bob, func(tx *SetNoteDB) error {
					require.Equal(t, "ann", who(t, bob, tx, "app.who"))

					return nil
				})
			}))

			clean(t)
		})

		t.Run("a transaction of another library", func(t *testing.T) {
			sqlTx, err := db.DB().BeginTx(t.Context(), nil)
			require.NoError(t, err)

			tx, err := ant.UseTx(db, sqlTx)
			require.NoError(t, err)

			_, err = tx.Notes.Count(t.Context())
			require.ErrorIs(t, err, errNobody)
			require.Equal(t, "ann", who(t, ann, tx, "app.who"))

			require.NoError(t, tx.Tx(bob, func(tx *SetNoteDB) error {
				require.Equal(t, "ann", who(t, bob, tx, "app.who"))

				return nil
			}))

			require.NoError(t, sqlTx.Commit())
			clean(t)
		})

		t.Run("one connection", func(t *testing.T) {
			conn, err := db.DB().Conn(t.Context())
			require.NoError(t, err)

			on, err := ant.UseConn(db, conn)
			require.NoError(t, err)
			require.Equal(t, "ann", who(t, ann, on, "app.who"))
			require.Equal(t, "bob", who(t, bob, on, "app.who"))

			require.NoError(t, on.Tx(bob, func(tx *SetNoteDB) error {
				require.Equal(t, "bob", who(t, ann, tx, "app.who"))

				return nil
			}))

			require.NoError(t, conn.Close())
			clean(t)
		})

		t.Run("a replica", func(t *testing.T) {
			replica, err := ant.Open[SetNoteDB](t.Context(), target.Dialect, target.DSN)
			require.NoError(t, err)

			reads := ant.Session(db, ant.WithReplicas(replica.DB()))

			t.Cleanup(func() { replica.Close() })

			got, err := reads.Notes.Where(ant.Col(&SetNotes.Who).EqExpr(ant.SQL[string]("current_setting('app.who')"))).
				Count(bob)
			require.NoError(t, err)
			require.EqualValues(t, 1, got)
		})

		t.Run("a canceled context", func(t *testing.T) {
			ctx, cancel := context.WithCancel(ann)
			cancel()

			_, err := db.Notes.Count(ctx)
			require.ErrorIs(t, err, context.Canceled)
			clean(t)
		})

		t.Run("a statement prepared before a migration", func(t *testing.T) {
			_, err := db.Notes.Query().All(ann)
			require.NoError(t, err)

			_, err = target.DB.ExecContext(
				t.Context(),
				"ALTER TABLE set_notes ALTER COLUMN code TYPE VARCHAR(20)",
			)
			require.NoError(t, err)

			notes, err := db.Notes.Query().All(ann)
			require.NoError(t, err)
			require.Len(t, notes, 1)
		})
	})
}
