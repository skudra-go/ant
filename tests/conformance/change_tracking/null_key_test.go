package change_tracking

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Stray may have no key.
type Stray struct {
	ID   *int64
	Name string
}

// Strays is Stray's probe.
var Strays = ant.Fields[Stray]()

type strayDB struct {
	ant.Context
	Strays ant.Table[Stray]
}

// A row with a NULL key is not found by key 0, however many rows are loaded with
// it (#702).
func TestRowWithNullKeyIsNotFoundByZero(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		_, err := target.DB.ExecContext(
			t.Context(),
			"CREATE TABLE strays (id BIGINT NULL, name VARCHAR(20) NOT NULL)",
		)
		require.NoError(t, err)

		_, err = target.DB.ExecContext(
			t.Context(),
			"INSERT INTO strays (id, name) VALUES (NULL, 'none'), (1, 'a'), (2, 'b'), (3, 'c'),"+
				" (4, 'd'), (5, 'e'), (6, 'f'), (7, 'g')",
		)
		require.NoError(t, err)

		db, err := ant.Open[strayDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		s := ant.Session(db)
		strays, err := s.Strays.Query().
			Order(ant.Col(&Strays.ID).Asc().NullsFirst()).
			All(t.Context())
		require.NoError(t, err)
		require.Len(t, strays, 8)
		require.Nil(t, strays[0].ID)

		_, err = s.Strays.Find(t.Context(), new(int64(0)))
		require.ErrorIs(t, err, ant.ErrNotFound)

		first, err := s.Strays.Find(t.Context(), new(int64(1)))
		require.NoError(t, err)
		require.Same(t, strays[1], first)
	})
}
