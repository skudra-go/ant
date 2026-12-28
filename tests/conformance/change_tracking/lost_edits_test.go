package change_tracking

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Label has a key the database makes, and Topic one the application chooses.
type Label struct {
	ID    int64
	Name  string `ant:"unique"`
	Color string
}

type Topic struct {
	Slug  string
	Title string
}

func (Topic) Configure(b *ant.ModelBuilder[Topic]) { b.Key(&Topics.Slug) }

type Essay struct {
	ID     int64
	Title  string
	Labels []Label
	Topics []Topic
}

func (Essay) Configure(b *ant.ModelBuilder[Essay]) {
	b.ManyToMany(&Essays.Labels).Through("essay_labels")
	b.ManyToMany(&Essays.Topics).Through("essay_topics")
}

type EssayDB struct {
	ant.Context
	Essays ant.Table[Essay]
	Labels ant.Table[Label]
	Topics ant.Table[Topic]
}

var (
	Essays = ant.Fields[Essay]()
	Labels = ant.Fields[Label]()
	Topics = ant.Fields[Topic]()
)

// A form sends the ids of an essay's labels, and the handler puts them in place of
// the loaded ones. A label linked before was written with the zero values of the
// element that names it, for every essay that has it.
func TestConformanceAKeyLinksItsRowAsItIs(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[EssayDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		labels := []*Label{{Name: "go", Color: "blue"}, {Name: "sql", Color: "red"}, {Name: "orm"}}
		require.NoError(t, db.Labels.Insert(ctx, labels...))

		topics := []*Topic{{Slug: "db", Title: "Databases"}, {Slug: "web", Title: "Web"}}
		require.NoError(t, db.Topics.Insert(ctx, topics...))

		essay := &Essay{
			Title:  "Mapping",
			Labels: []Label{*labels[0], *labels[1]},
			Topics: []Topic{{Slug: "own", Title: "Own"}},
		}

		s := ant.Session(db)
		require.NoError(t, ant.Add(ctx, s, essay))
		require.NoError(t, s.SaveChanges(ctx))

		check := func(t *testing.T, labelIDs []int64, slugs []string) {
			t.Helper()

			got, err := db.Essays.
				Include(&Essays.Labels).
				Include(&Essays.Topics).
				Find(ctx, essay.ID)
			require.NoError(t, err)

			var (
				ids   []int64
				names []string
			)

			for _, l := range got.Labels {
				ids = append(ids, l.ID)
				require.NotEmpty(t, l.Name)
			}

			for _, topic := range got.Topics {
				names = append(names, topic.Slug)
				require.NotEmpty(t, topic.Title)
			}

			require.ElementsMatch(t, labelIDs, ids)
			require.ElementsMatch(t, slugs, names)

			first, err := db.Labels.Find(ctx, labels[0].ID)
			require.NoError(t, err)
			require.Equal(t, labels[0], first)
		}

		s = ant.Session(db)
		loaded, err := s.Essays.Include(&Essays.Labels).Include(&Essays.Topics).Find(ctx, essay.ID)
		require.NoError(t, err)

		loaded.Labels = []Label{{ID: labels[0].ID}, {ID: labels[2].ID}}
		loaded.Topics = []Topic{{Slug: "own"}}

		require.NoError(t, s.SaveChanges(ctx))
		check(t, []int64{labels[0].ID, labels[2].ID}, []string{"own"})

		changed, err := s.HasChanges(ctx)
		require.NoError(t, err)
		require.False(t, changed)

		// The next save finds the elements where the last one left them.
		loaded.Title = "Mapping rows"
		loaded.Labels = append([]Label{{ID: labels[1].ID}}, loaded.Labels...)
		loaded.Topics = []Topic{{Slug: "own"}}

		require.NoError(t, s.SaveChanges(ctx))
		check(t, []int64{labels[0].ID, labels[1].ID, labels[2].ID}, []string{"own"})

		// An edit is still one, in an element of a new slice as well.
		s = ant.Session(db)
		loaded, err = s.Essays.Include(&Essays.Labels).Find(ctx, essay.ID)
		require.NoError(t, err)

		loaded.Labels = []Label{{ID: labels[1].ID, Name: "queries"}}

		require.NoError(t, s.SaveChanges(ctx))

		second, err := db.Labels.Find(ctx, labels[1].ID)
		require.NoError(t, err)
		require.Equal(t, &Label{ID: labels[1].ID, Name: "queries"}, second)
	})
}

// Rate has no key, so a save has nothing to find a row by.
type Rate struct {
	Code  string
	Value int
}

func (Rate) Configure(b *ant.ModelBuilder[Rate]) { b.NoKey() }

type RateDB struct {
	ant.Context
	Rates  ant.Table[Rate]
	Labels ant.Table[Label]
}

var Rates = ant.Fields[Rate]()

// SaveChanges returned nil and wrote nothing for a loaded row without a key.
func TestConformanceAChangedRowWithoutAKeyIsAnError(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[RateDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		rates := make([]*Rate, 40)
		for i := range rates {
			rates[i] = &Rate{Code: string(rune('a'+i%26)) + "x", Value: i}
		}

		require.NoError(t, db.Rates.Insert(ctx, rates...))

		s := ant.Session(db)

		all, err := s.Rates.OrderBy(&Rates.Value).All(ctx)
		require.NoError(t, err)
		require.Len(t, all, len(rates))

		one, err := s.Rates.Where(ant.Eq(&Rates.Value, 3)).First(ctx)
		require.NoError(t, err)

		// Rows that were only read are in nobody's way.
		label := &Label{Name: "read"}
		require.NoError(t, ant.Add(ctx, s, label))
		require.NoError(t, s.SaveChanges(ctx))

		for _, rate := range []*Rate{all[7], one} {
			was := rate.Value
			rate.Value = 100
			label.Color = "green"

			err = s.SaveChanges(ctx)
			require.ErrorIs(t, err, ant.ErrNoKey)
			require.ErrorContains(t, err, "Rate was changed (Value)")

			rate.Value = was
		}

		// With the row put back, the rest is saved.
		require.NoError(t, s.SaveChanges(ctx))

		n, err := db.Rates.Where(ant.Eq(&Rates.Value, 100)).Count(ctx)
		require.NoError(t, err)
		require.Zero(t, n)

		got, err := db.Labels.Find(ctx, label.ID)
		require.NoError(t, err)
		require.Equal(t, "green", got.Color)
	})
}
