package change_tracking

import (
	"database/sql/driver"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/secure"
)

// Tags keeps its words in a map no other package can reach, which copying the
// struct shares.
type Tags struct{ words map[string]bool }

func (t *Tags) Add(word string) {
	if t.words == nil {
		t.words = map[string]bool{}
	}

	t.words[word] = true
}

func (Tags) ColumnType(string) string { return "varchar(200)" }

func (t Tags) Value() (driver.Value, error) {
	words := make([]string, 0, len(t.words))
	for word := range t.words {
		words = append(words, word)
	}

	slices.Sort(words)

	return strings.Join(words, " "), nil
}

func (t *Tags) Scan(src any) error {
	*t = Tags{}

	switch src := src.(type) {
	case string:
		for word := range strings.FieldsSeq(src) {
			t.Add(word)
		}
	case []byte:
		return t.Scan(string(src))
	default:
		return fmt.Errorf("cannot scan %T into Tags", src)
	}

	return nil
}

type Bundle struct {
	ID      int64
	Version int64 `ant:"version"`
	Tags    Tags
	Sizes   ant.Gob[map[string]int]
	Secret  secure.Value[map[string]int]
}

func (Bundle) Configure(b *ant.ModelBuilder[Bundle]) {
	b.Table("hidden_bundles")
}

type BundleDB struct {
	ant.Context
	Bundles ant.Table[Bundle]
}

func openBundles(t *testing.T, target testdb.Target) *BundleDB {
	t.Helper()
	testdb.Serial(t) // secure.SetKeys is process-wide
	require.NoError(t, secure.SetKeys("k", map[string][]byte{"k": make([]byte, 32)}))

	db, err := ant.Open[BundleDB](t.Context(), target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	bundle := &Bundle{}
	bundle.Tags.Add("red")

	bundle.Sizes.V = map[string]int{
		"a": 1,
		"b": 2,
		"c": 3,
		"d": 4,
		"e": 5,
	}

	bundle.Secret.V = map[string]int{"pin": 1}
	require.NoError(t, db.Bundles.Insert(t.Context(), bundle))

	return db
}

// A type that keeps its data in unexported memory, as a set with an Add method
// does, is changed in place, and the change is saved (#730).
func TestConformanceHiddenStateChangedInPlace(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openBundles(t, target)

		for i, change := range []func(p *Bundle){
			func(p *Bundle) { p.Tags.Add("blue") },
			func(p *Bundle) { p.Sizes.V["a"] = 9 },
			func(p *Bundle) { p.Secret.V["pin"] = 2 },
		} {
			s := ant.Session(db)
			bundle, err := s.Bundles.First(ctx)
			require.NoError(t, err)

			change(bundle)

			changed, err := s.HasChanges(ctx)
			require.NoError(t, err)
			require.True(t, changed, "change %d", i)
			require.NoError(t, s.SaveChanges(ctx))
		}

		got, err := db.Bundles.First(ctx)
		require.NoError(t, err)
		require.Equal(t, map[string]bool{"red": true, "blue": true}, got.Tags.words)
		require.Equal(t, 9, got.Sizes.V["a"])
		require.Equal(t, 2, got.Secret.V["pin"])
	})
}

// A value that is written differently each time, sealed with a new nonce or from
// a map in any order, isn't a change when nothing touched it.
func TestConformanceUntouchedHiddenStateIsNotWritten(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openBundles(t, target)

		s := ant.Session(db)
		bundle, err := s.Bundles.First(ctx)
		require.NoError(t, err)

		version := bundle.Version

		for range 10 {
			changed, err := s.HasChanges(ctx)
			require.NoError(t, err)
			require.False(t, changed)
			require.NoError(t, s.SaveChanges(ctx))
		}

		got, err := db.Bundles.First(ctx)
		require.NoError(t, err)
		require.Equal(t, version, got.Version)
	})
}
