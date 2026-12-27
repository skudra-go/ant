package developer_tooling

import (
	"bytes"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
)

// tenParameters is a dialect that takes 10 bound values in a statement, so that
// an Include splits early, where databases take thousands.
type tenParameters struct {
	dialect.Dialect
}

func (d tenParameters) Syntax() *dialect.Syntax {
	syntax := *dialect.SyntaxOf(d.Dialect)
	syntax.MaxParameters = 10

	return &syntax
}

// An ordered Include past one batch reads the related rows by their parents'
// keys (#725), which stay out of logs like the keys of any other Include (#638).
func TestSensitiveKeyInAnOrderedIncludePastOneBatch(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		const rooms = 20

		ctx := t.Context()

		seed, err := ant.Open[LockerDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = seed.Close() })
		require.NoError(t, seed.EnsureCreated(ctx))
		require.NoError(t, seed.Lockers.Insert(ctx, &Locker{Token: "secret-1"}))

		for i := range rooms {
			room := &Room{Name: fmt.Sprintf("r%02d", i)}
			require.NoError(t, seed.Rooms.Insert(ctx, room))

			require.NoError(
				t,
				seed.LockerRooms.Insert(ctx, &LockerRoom{LockerToken: "secret-1", RoomID: room.ID}),
			)
		}

		var logs bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

		db, err := ant.Open[LockerDB](
			ctx,
			tenParameters{target.Dialect},
			target.DSN,
			ant.WithLogger(logger, ant.LogValues()),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		locker, err := db.Lockers.Query().
			Include(&Lockers.Rooms, func(q *ant.Query[Room]) *ant.Query[Room] {
				return q.OrderByDesc(&Rooms.Name)
			}).
			Single(ctx)
		require.NoError(t, err)
		require.Len(t, locker.Rooms, rooms)
		require.Equal(t, "r19", locker.Rooms[0].Name)
		require.Contains(t, logs.String(), "[redacted]")
		require.NotContains(t, logs.String(), "secret-")
	})
}
