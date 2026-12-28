package loading

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func seedGraph(t *testing.T, app *fixture.AppDB) {
	t.Helper()

	alice := &fixture.User{Name: "Alice", Email: "alice@example.com", Age: 30}
	require.NoError(t, app.Users.Insert(t.Context(), alice))

	require.NoError(t, app.Posts.Insert(t.Context(),
		&fixture.Post{UserID: alice.ID, Title: "Hello", Published: true},
		&fixture.Post{UserID: alice.ID, Title: "Draft ideas"}))
}

func TestInclude(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		seedGraph(t, app)

		adults, err := app.Users.
			Where(ant.Gt(&fixture.Users.Age, 18)).
			OrderBy(&fixture.Users.Name).
			Include(&fixture.Users.Posts).
			All(t.Context())
		require.NoError(t, err)
		require.Len(t, adults, 1)
		require.ElementsMatch(t, []string{"Hello", "Draft ideas"}, fixture.Titles(adults[0].Posts))
	})
}

// An include with Limit or Offset and no order numbers the related rows in key
// order, as a plain Limit pages them. SQL Server refused it (#400).
func TestIncludeLimitWithoutOrder(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ann := fixture.SeedUsers(t, app, "ann", 30)[0]

		for _, title := range []string{"one", "two", "three"} {
			require.NoError(
				t,
				app.Posts.Insert(t.Context(), &fixture.Post{UserID: ann.ID, Title: title}),
			)
		}

		first, err := app.Users.NoTracking().
			Include(&fixture.Users.Posts, func(q *ant.Query[fixture.Post]) *ant.Query[fixture.Post] {
				return q.Limit(1)
			}).
			All(t.Context())
		require.NoError(t, err)
		require.Equal(t, []string{"one"}, fixture.Titles(first[0].Posts))

		rest, err := app.Users.NoTracking().
			Include(&fixture.Users.Posts, func(q *ant.Query[fixture.Post]) *ant.Query[fixture.Post] {
				return q.Offset(1)
			}).
			All(t.Context())
		require.NoError(t, err)
		require.Equal(t, []string{"two", "three"}, fixture.Titles(rest[0].Posts))
	})
}

func TestIncludeOne(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		seedGraph(t, app)
		posts, err := app.Posts.IncludeOne(&fixture.Posts.User).All(t.Context())
		require.NoError(t, err)
		require.Len(t, posts, 2)
		require.Equal(t, "Alice", posts[0].User.Name)
	})
}

// Nation has a text key, which its towns and the join table to its languages
// refer to, in columns whose collation each test picks.
type Nation struct {
	Code      string
	Name      string
	Towns     []Town
	Languages []Language
}

// AfterLoad refuses a nation read without its name. The extra read that asks
// which keys the database matched must not run it: that read has only the key
// (#733).
func (n *Nation) AfterLoad(context.Context) error {
	if n.Name == "" {
		return errNationKeyOnly
	}

	return nil
}

var errNationKeyOnly = errors.New("nation loaded with only its key")

func (Nation) Configure(b *ant.ModelBuilder[Nation]) {
	b.Table("conf_nations")
	b.Key(&Nations.Code).NotGenerated()
	b.HasMany(&Nations.Towns).ForeignKey(&Towns.NationCode)

	b.ManyToMany(&Nations.Languages).
		Through("conf_nation_languages").
		PivotColumns("nation_code", "language_code")
}

type Town struct {
	ID         int64
	NationCode string
	Name       string
	Nation     *Nation
}

func (Town) Configure(b *ant.ModelBuilder[Town]) {
	b.Table("conf_towns")
	b.Key(&Towns.ID).NotGenerated()
	b.BelongsTo(&Towns.Nation).ForeignKey(&Towns.NationCode)
}

type Language struct {
	Code string
	Name string
}

func (Language) Configure(b *ant.ModelBuilder[Language]) {
	b.Table("conf_languages")
	b.Key(&Languages.Code).NotGenerated()
}

var (
	Nations   = ant.Fields[Nation]()
	Towns     = ant.Fields[Town]()
	Languages = ant.Fields[Language]()
)

type NationDB struct {
	ant.Context
	Nations   ant.Table[Nation]
	Towns     ant.Table[Town]
	Languages ant.Table[Language]
}

// openNations creates the tables of NationDB with text keys in collation, and
// opens it.
func openNations(t *testing.T, target testdb.Target, collation string) *NationDB {
	t.Helper()

	ctx := t.Context()
	text := "VARCHAR(10) COLLATE " + collation + " NOT NULL"

	for _, ddl := range []string{
		`CREATE TABLE conf_nations (code ` + text + ` PRIMARY KEY, name VARCHAR(20) NOT NULL)`,
		`CREATE TABLE conf_towns (id BIGINT PRIMARY KEY, nation_code ` + text + `
			REFERENCES conf_nations (code), name VARCHAR(20) NOT NULL)`,
		`CREATE TABLE conf_languages (code ` + text + ` PRIMARY KEY, name VARCHAR(20) NOT NULL)`,
		`CREATE TABLE conf_nation_languages (
			nation_code ` + text + ` REFERENCES conf_nations (code),
			language_code ` + text + ` REFERENCES conf_languages (code),
			PRIMARY KEY (nation_code, language_code))`,
	} {
		_, err := target.DB.ExecContext(ctx, ddl)
		require.NoError(t, err)
	}

	t.Cleanup(func() {
		for _, table := range []string{
			"conf_nation_languages",
			"conf_languages",
			"conf_towns",
			"conf_nations",
		} {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE "+table)
		}
	})

	db, err := ant.Open[NationDB](ctx, target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	return db
}

// linkLanguages adds rows to the join table of nations and languages, two
// codes a row.
func linkLanguages(t *testing.T, target testdb.Target, codes ...string) {
	t.Helper()

	// One statement for many rows: SQLite flushes the file for each statement.
	for chunk := range slices.Chunk(codes, 1000) {
		rows := make([]string, 0, len(chunk)/2)

		for pair := range slices.Chunk(chunk, 2) {
			rows = append(rows, "('"+pair[0]+"', '"+pair[1]+"')")
		}

		_, err := target.DB.ExecContext(
			t.Context(),
			"INSERT INTO conf_nation_languages (nation_code, language_code) VALUES "+
				strings.Join(rows, ", "),
		)
		require.NoError(t, err)
	}
}

// caseInsensitive is a collation that ignores case, spelled as each database
// spells it. MariaDB's and SQL Server's also ignore trailing spaces. PostgreSQL
// has none built in, so the test creates one, which it calls conf_nocase.
func caseInsensitive(name string) string {
	switch name {
	case "postgres":
		return "conf_nocase"
	case "mysql":
		return "utf8mb4_0900_ai_ci"
	case "mariadb":
		return "utf8mb4_general_ci"
	case "sqlserver":
		return "Latin1_General_CI_AS"
	default:
		return "NOCASE"
	}
}

// createCaseInsensitive creates the collation that caseInsensitive names, where the
// database has none built in.
func createCaseInsensitive(t *testing.T, target testdb.Target) {
	t.Helper()

	if target.Name != "postgres" {
		return
	}

	_, err := target.DB.ExecContext(t.Context(), `CREATE COLLATION conf_nocase
		(provider = icu, locale = 'und-u-ks-level2', deterministic = false)`)
	require.NoError(t, err)
}

// binary is a collation that compares text by its bytes, spelled as each
// database spells it.
func binary(name string) string {
	switch name {
	case "mysql", "mariadb":
		return "utf8mb4_bin"
	case "sqlserver":
		return "Latin1_General_BIN"
	case "postgres":
		return `"C"`
	default:
		return "BINARY"
	}
}

// An include attaches the rows the database matched by the key column's
// collation, as Has counts them, also when a string key differs from its
// parent's in case, or in trailing spaces where the collation ignores them
// (#733).
func TestIncludeMatchesStringKeysByCollation(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		createCaseInsensitive(t, target)

		db := openNations(t, target, caseInsensitive(target.Name))

		require.NoError(t, db.Nations.Insert(ctx,
			&Nation{Code: "LV", Name: "Latvia"},
			&Nation{Code: "EE", Name: "Estonia"}))

		towns := []*Town{
			{ID: 1, NationCode: "LV", Name: "Riga"},
			{ID: 2, NationCode: "lv", Name: "Cesis"},
			{ID: 3, NationCode: "Ee", Name: "Tartu"},
		}

		pads := target.Name == "mariadb" || target.Name == "sqlserver"
		if pads {
			towns = append(towns, &Town{ID: 4, NationCode: "lv ", Name: "Sigulda"})
		}

		require.NoError(t, db.Towns.Insert(ctx, towns...))

		has, err := db.Nations.Where(ant.Has(&Nations.Towns)).Count(ctx)
		require.NoError(t, err)
		require.Equal(t, int64(2), has)

		latvia := []string{"Riga", "Cesis"}

		if pads {
			latvia = append(latvia, "Sigulda")
		}

		nations, err := db.Nations.Include(&Nations.Towns).OrderBy(&Nations.Code).All(ctx)
		require.NoError(t, err)
		require.Len(t, nations, 2)
		require.Equal(t, []string{"Tartu"}, townNames(nations[0].Towns))
		require.ElementsMatch(t, latvia, townNames(nations[1].Towns))

		// What was loaded is what the database holds, so nothing is to be saved.
		changed, err := db.HasChanges(ctx)
		require.NoError(t, err)
		require.False(t, changed)

		loaded, err := db.Towns.IncludeOne(&Towns.Nation).OrderBy(&Towns.ID).All(ctx)
		require.NoError(t, err)
		require.Len(t, loaded, len(towns))

		for _, town := range loaded {
			require.NotNil(t, town.Nation, town.Name)
			require.Equal(t, town.Name == "Tartu", town.Nation.Code == "EE", town.Name)
		}

		// The extra key read keeps the include working when the shape orders
		// and distincts by a column that read does not select, and AfterLoad
		// sees each nation with its name (#733).
		ordered, err := db.Towns.NoTracking().
			IncludeOne(&Towns.Nation, func(q *ant.Query[Nation]) *ant.Query[Nation] {
				return q.Distinct().OrderBy(&Nations.Name)
			}).
			OrderBy(&Towns.ID).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, ordered, len(towns))

		for _, town := range ordered {
			require.NotNil(t, town.Nation, town.Name)
			require.NotEmpty(t, town.Nation.Name, town.Name)
		}

		lv, err := db.Nations.Find(ctx, "LV")
		require.NoError(t, err)
		require.NoError(t, db.Nations.Load(ctx, &Nations.Towns, lv))
		require.ElementsMatch(t, latvia, townNames(lv.Towns))

		// Through a join table, whose rows can spell a key either way.
		require.NoError(t, db.Languages.Insert(ctx,
			&Language{Code: "LAT", Name: "Latvian"},
			&Language{Code: "RUS", Name: "Russian"}))

		linkLanguages(t, target, "lv", "lat", "LV", "rus", "ee", "RUS")

		spoken, err := db.Nations.NoTracking().
			Include(&Nations.Languages).
			OrderBy(&Nations.Code).
			All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"Russian"}, languageNames(spoken[0].Languages))
		require.ElementsMatch(t, []string{"Latvian", "Russian"}, languageNames(spoken[1].Languages))
	})
}

// Keys that differ in case are different keys under a collation that compares
// bytes, and an include keeps them apart, also when the row of one is left out.
func TestIncludeKeepsStringKeysApartByCollation(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openNations(t, target, binary(target.Name))

		require.NoError(t, db.Nations.Insert(ctx,
			&Nation{Code: "LV", Name: "Latvia"},
			&Nation{Code: "lv", Name: "Lower"}))

		require.NoError(t, db.Towns.Insert(ctx,
			&Town{ID: 1, NationCode: "LV", Name: "Riga"},
			&Town{ID: 2, NationCode: "lv", Name: "Cesis"}))

		nations, err := db.Nations.NoTracking().
			Include(&Nations.Towns).
			OrderBy(&Nations.Name).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, nations, 2)
		require.Equal(t, []string{"Riga"}, townNames(nations[0].Towns))
		require.Equal(t, []string{"Cesis"}, townNames(nations[1].Towns))

		towns, err := db.Towns.NoTracking().
			IncludeOne(&Towns.Nation, func(q *ant.Query[Nation]) *ant.Query[Nation] {
				return q.Where(ant.Ne(&Nations.Code, "lv"))
			}).
			OrderBy(&Towns.ID).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, towns, 2)
		require.Equal(t, "LV", towns[0].Nation.Code)
		require.Nil(t, towns[1].Nation)

		require.NoError(t, db.Languages.Insert(ctx,
			&Language{Code: "LAT", Name: "Latvian"},
			&Language{Code: "lat", Name: "Latin"}))

		linkLanguages(t, target, "LV", "LAT", "lv", "lat")

		spoken, err := db.Nations.NoTracking().
			Include(&Nations.Languages).
			OrderBy(&Nations.Name).
			All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"Latvian"}, languageNames(spoken[0].Languages))
		require.Equal(t, []string{"Latin"}, languageNames(spoken[1].Languages))
	})
}

func townNames(towns []Town) []string {
	names := make([]string, len(towns))

	for i, town := range towns {
		names[i] = town.Name
	}

	return names
}

// Past one batch, a many-to-many Include gives a parent each related row once,
// also when two parents spell one key differently and those parents fall in
// different batches (#733).
func TestIncludePastOneBatchKeepsOneRow(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		createCaseInsensitive(t, target)

		db := openNations(t, target, caseInsensitive(target.Name))
		past := 10001

		if target.Name == "sqlserver" {
			past = 1801
		}

		nations := make([]*Nation, past)
		languages := make([]*Language, 0, past+2)

		for i := range nations {
			nations[i] = &Nation{Code: fmt.Sprintf("N%05d", i), Name: "Nation"}
			languages = append(languages, &Language{Code: fmt.Sprintf("L%05d", i), Name: "Lang"})
		}

		languages = append(languages,
			&Language{Code: "OTH", Name: "Aaa"},
			&Language{Code: "LAT", Name: "Latvian"})

		for chunk := range slices.Chunk(nations, 400) {
			require.NoError(t, db.Nations.Insert(ctx, chunk...))
		}

		for chunk := range slices.Chunk(languages, 400) {
			require.NoError(t, db.Languages.Insert(ctx, chunk...))
		}

		first, last := nations[0].Code, nations[len(nations)-1].Code
		links := make([]string, 0, 2*past+6)
		links = append(links, first, "LAT", last, "lat", last, "OTH")

		for i := 1; i < len(nations)-1; i++ {
			links = append(links, nations[i].Code, languages[i].Code)
		}

		linkLanguages(t, target, links...)

		for _, ordered := range []bool{false, true} {
			spoken, err := db.Nations.NoTracking().
				Include(&Nations.Languages, func(q *ant.Query[Language]) *ant.Query[Language] {
					if ordered {
						return q.OrderBy(&Languages.Name)
					}

					return q
				}).
				OrderBy(&Nations.Code).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, spoken, past)
			require.Equal(t, first, spoken[0].Code)
			require.Equal(t, last, spoken[len(spoken)-1].Code)

			if ordered {
				require.Equal(
					t,
					[]string{"Latvian"},
					languageNames(spoken[0].Languages),
					"ordered %v",
					ordered,
				)

				require.Equal(
					t,
					[]string{"Aaa", "Latvian"},
					languageNames(spoken[len(spoken)-1].Languages),
					"ordered %v",
					ordered,
				)
			} else {
				require.Equal(
					t,
					[]string{"Latvian"},
					languageNames(spoken[0].Languages),
					"ordered %v",
					ordered,
				)

				require.ElementsMatch(
					t,
					[]string{"Aaa", "Latvian"},
					languageNames(spoken[len(spoken)-1].Languages),
					"ordered %v",
					ordered,
				)
			}
		}
	})
}

func languageNames(languages []Language) []string {
	names := make([]string, len(languages))

	for i, language := range languages {
		names[i] = language.Name
	}

	return names
}

func TestNotIncludedRelationStaysEmpty(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		seedGraph(t, app)
		users, err := app.Users.All(t.Context())
		require.NoError(t, err)
		require.Len(t, users, 1)
		require.Empty(t, users[0].Posts)
	})
}

func TestJoinSelect(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		seedGraph(t, app)

		type Summary struct{ Author, Title string }

		summaries, err := app.Posts.
			Join(&fixture.Posts.User).
			Where(ant.Eq(&fixture.Posts.Published, true)).
			Select(func(p *fixture.Post, u *fixture.User) Summary {
				return Summary{u.Name, p.Title}
			}).
			All(t.Context())
		require.NoError(t, err)
		require.Equal(t, []Summary{{"Alice", "Hello"}}, summaries)
	})
}

// Include splits parent keys by the rendered parameter count when the related
// query's own condition binds many values (#811).
func TestIncludeWithWideCondition(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		app := fixture.OpenApp(t, target)

		var condCount, parentCount int

		switch target.Name {
		case "sqlite":
			condCount = 32500
			parentCount = 400
		default:
			condCount = 401
			parentCount = 2000
		}

		users := make([]*fixture.User, parentCount)
		for i := range users {
			users[i] = &fixture.User{
				Name:  fmt.Sprintf("u%d", i),
				Email: fmt.Sprintf("u%d@example.com", i),
				Age:   20,
			}
		}

		_, err := app.Users.InsertMany(ctx, users)
		require.NoError(t, err)

		seeded, err := app.Users.OrderBy(&fixture.Users.ID).All(ctx)
		require.NoError(t, err)
		require.Len(t, seeded, parentCount)

		firstPost := &fixture.Post{UserID: seeded[0].ID, Title: "first"}
		lastPost := &fixture.Post{UserID: seeded[parentCount-1].ID, Title: "last"}
		require.NoError(t, app.Posts.Insert(ctx, firstPost, lastPost))

		ids := make([]int64, condCount)
		for i := range ids {
			ids[i] = int64(i + 1)
		}

		got, err := app.Users.
			OrderBy(&fixture.Users.ID).
			Include(&fixture.Users.Posts, func(q *ant.Query[fixture.Post]) *ant.Query[fixture.Post] {
				return q.Where(ant.In(&fixture.Posts.ID, ids...))
			}).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, got, parentCount)
		require.Equal(t, []string{"first"}, fixture.Titles(got[0].Posts))
		require.Equal(t, []string{"last"}, fixture.Titles(got[parentCount-1].Posts))
	})
}
