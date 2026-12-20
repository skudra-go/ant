package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/migrate"
)

// Spelling uses expressions that MySQL, MariaDB or both store in other words,
// as lcase(a) for lower(a) and locate('a',a) for position('a' in a).
type Spelling struct {
	ID      int64
	Label   string
	Amount  int64
	Day     *string
	Slug    string
	Shout   string
	Part    string
	Size    int64
	Letters int64
	At      int64
	Square  float64
	Cast    string
	Code    string
	Note    string
}

func (Spelling) Configure(b *ant.ModelBuilder[Spelling]) {
	b.Column(&Spellings.Slug).Length(50).Generated("lower(label)")
	b.Column(&Spellings.Shout).Length(50).Generated("upper(label)")
	b.Column(&Spellings.Part).Length(50).Generated("substring(label, 1, 2)")
	b.Column(&Spellings.Size).Generated("length(label)")
	b.Column(&Spellings.Letters).Generated("character_length(label)")
	b.Column(&Spellings.At).Generated("position('a' in label)")
	b.Column(&Spellings.Square).Generated("power(amount, 2)")
	b.Column(&Spellings.Cast).Length(50).Generated("cast(amount as char)")
	b.Column(&Spellings.Code).Length(50).Default("(lower('NEW, (it''s)'))").Comment("a (b")
	b.Column(&Spellings.Note).Length(50).Default("'on (hold), comment'")
	b.Check("spelling_amount", "amount != 13 AND not (amount = 14) AND amount % 3 < 5")
	b.Check("spelling_label", "ceil(amount) >= 0 AND label <> 'it''s, (x)'")
	b.Index(&Spellings.Slug)
}

type SpellingDB struct {
	ant.Context
	Spellings ant.Table[Spelling]
}

var Spellings = ant.Fields[Spelling]()

// SpellingChanged has another check and another generated column.
type SpellingChanged struct {
	ID      int64
	Label   string
	Amount  int64
	Day     *string
	Slug    string
	Shout   string
	Part    string
	Size    int64
	Letters int64
	At      int64
	Square  float64
	Cast    string
	Code    string
	Note    string
}

func (SpellingChanged) Configure(b *ant.ModelBuilder[SpellingChanged]) {
	b.Table("spellings")
	b.Column(&SpellingChangeds.Slug).Length(50).Generated("lower(trim(label))")
	b.Column(&SpellingChangeds.Shout).Length(50).Generated("upper(label)")
	b.Column(&SpellingChangeds.Part).Length(50).Generated("substring(label, 1, 2)")
	b.Column(&SpellingChangeds.Size).Generated("length(label)")
	b.Column(&SpellingChangeds.Letters).Generated("character_length(label)")
	b.Column(&SpellingChangeds.At).Generated("position('a' in label)")
	b.Column(&SpellingChangeds.Square).Generated("power(amount, 2)")
	b.Column(&SpellingChangeds.Cast).Length(50).Generated("cast(amount as char)")
	b.Column(&SpellingChangeds.Code).Length(50).Default("(lower('OLD'))").Comment("a (b")
	b.Column(&SpellingChangeds.Note).Length(50).Default("'on (hold), comment'")
	b.Check("spelling_amount", "amount != 15 AND not (amount = 14) AND amount % 3 < 5")
	b.Check("spelling_label", "ceil(amount) >= 0 AND label <> 'it''s, (x)'")
	b.Index(&SpellingChangeds.Slug)
}

type SpellingChangedDB struct {
	ant.Context
	Spellings ant.Table[SpellingChanged]
}

var SpellingChangeds = ant.Fields[SpellingChanged]()

// The server stores an expression in its own words, so drift reads the model's
// back from it too. A model with lower(label) drifted right after up on MariaDB
// (#464).
func TestMySQLDriftReadsExpressionsAsTheServerSpellsThem(t *testing.T) {
	eachMySQL(t, func(t *testing.T, p *project) {
		must[SpellingDB](p, "diff", "start")
		must[SpellingDB](p, "up")
		require.Contains(t, must[SpellingDB](p, "drift"), "No drift")

		t.Run("a real difference is still one", func(t *testing.T) {
			must[SpellingChangedDB](p, "snapshot")

			out, err := run[SpellingChangedDB](p, "drift")
			require.ErrorIs(t, err, migrate.ErrDrift)
			require.Contains(t, out, "spellings.slug")
			require.Contains(t, out, "spelling_amount")
			require.Contains(t, out, "spellings.code")
			require.NotContains(t, out, "shout")
			require.NotContains(t, out, "spelling_label")
			require.NotContains(t, out, "note")
		})

		t.Run("it leaves no table behind", func(t *testing.T) {
			require.Empty(t, p.columns("ant_spelling"))
		})
	})
}

// SpellingIndex has an index on an expression, which MariaDB lacks.
type SpellingIndex struct {
	ID    int64
	Label string
	Kind  string
}

func (SpellingIndex) Configure(b *ant.ModelBuilder[SpellingIndex]) {
	b.Column(&SpellingIndexes.Label).Length(50)
	b.IndexExpr("substring(label, 1, 2)").Name("spelling_part").AndExpr("character_length(kind)")
}

type SpellingIndexDB struct {
	ant.Context
	Rows ant.Table[SpellingIndex]
}

var SpellingIndexes = ant.Fields[SpellingIndex]()

func TestMySQLDriftReadsIndexExpressions(t *testing.T) {
	eachOf(t, []string{"mysql"}, func(t *testing.T, p *project) {
		must[SpellingIndexDB](p, "diff", "start")
		must[SpellingIndexDB](p, "up")
		require.Contains(t, must[SpellingIndexDB](p, "drift"), "No drift")
	})
}
