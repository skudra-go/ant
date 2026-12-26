package concurrency

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Dock and Ferry each have a relation whose condition reads the other's.
type Dock struct {
	ID      int64
	FerryID *int64
	Ferries []Ferry
	Busy    []Ferry
}

type Ferry struct {
	ID     int64
	DockID *int64
	Docks  []Dock
	Used   []Dock
}

var (
	Docks   = ant.Fields[Dock]()
	Ferries = ant.Fields[Ferry]()
)

func (Dock) Configure(b *ant.ModelBuilder[Dock]) {
	time.Sleep(20 * time.Millisecond)
	b.HasMany(&Docks.Ferries).ForeignKey(&Ferries.DockID)
	b.HasMany(&Docks.Busy).ForeignKey(&Ferries.DockID).Where(ant.Has(&Ferries.Docks))
}

func (Ferry) Configure(b *ant.ModelBuilder[Ferry]) {
	time.Sleep(20 * time.Millisecond)
	b.HasMany(&Ferries.Docks).ForeignKey(&Docks.FerryID)
	b.HasMany(&Ferries.Used).ForeignKey(&Docks.FerryID).Where(ant.Has(&Docks.Ferries))
}

type DockDB struct {
	ant.Context
	Docks ant.Table[Dock]
}

type FerryDB struct {
	ant.Context
	Ferries ant.Table[Ferry]
}

// Contexts that open together configure models that read each other, from either
// end, and none waits for another without end (#778).
func TestModelsThatReadEachOtherAreConfiguredTogether(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)

		errs := make([]error, 16)

		var wg sync.WaitGroup

		for i := range errs {
			wg.Go(func() {
				if i%2 == 0 {
					_, errs[i] = ant.Wrap[DockDB](target.Dialect, target.DB)
				} else {
					_, errs[i] = ant.Wrap[FerryDB](target.Dialect, target.DB)
				}
			})
		}

		done := make(chan struct{})

		go func() {
			defer close(done)

			wg.Wait()
		}()

		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the contexts wait for each other")
		}

		for _, err := range errs {
			require.NoError(t, err)
		}
	})
}
