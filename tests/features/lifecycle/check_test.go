package lifecycle

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
	"github.com/skudra-go/ant/validate"
)

// SignupKey has fields whose JSON names differ from their columns.
type SignupKey struct {
	ID      int64
	Full    string `json:"full_name" ant:"column=full_name"`
	Mail    string `json:"email"`
	Years   int    `json:"years"`
	Ignored string `json:"-"`
}

func (SignupKey) Configure(b *ant.ModelBuilder[SignupKey]) {
	b.Table("signupkeys")
	b.Validate(&SignupKeys.Full, validate.Required[string]())
	b.Validate(&SignupKeys.Mail, validate.Email)
	b.Validate(&SignupKeys.Ignored, validate.Required[string]())
}

// SignupKeys is SignupKey's probe.
var SignupKeys = ant.Fields[SignupKey]()

// SignupKeyDB holds it.
type SignupKeyDB struct {
	ant.Context
	SignupKeys ant.Table[SignupKey]
}

const signupKeyDDL = `CREATE TABLE signupkeys (
	id BIGSERIAL PRIMARY KEY,
	full_name TEXT NOT NULL,
	mail TEXT NOT NULL,
	years INT NOT NULL,
	ignored TEXT NOT NULL
)`

// A ValidationError names a field the way the client does, by its JSON name,
// and by the Go name where there is no json tag or it is "-".
func TestValidationErrorNamesTheJSONField(t *testing.T) {
	fixture.RunWith(t, signupKeyDDL, func(t *testing.T, db *SignupKeyDB) {
		err := db.SignupKeys.Insert(t.Context(), &SignupKey{Mail: "a@example.com", Ignored: "x"})

		var invalid *ant.ValidationError
		require.ErrorAs(t, err, &invalid)
		require.Equal(t, "full_name", invalid.Field)
		require.ErrorIs(t, err, validate.ErrRequired)

		err = db.SignupKeys.Insert(t.Context(), &SignupKey{Full: "Ada", Mail: "a@example.com"})
		require.ErrorAs(t, err, &invalid)
		require.Equal(t, "Ignored", invalid.Field)
	})
}

// Check runs the rules before a write, over every matching row.
func TestCheckNamesEveryFailingRow(t *testing.T) {
	fixture.RunWith(t, signupKeyDDL, func(t *testing.T, db *SignupKeyDB) {
		ctx := t.Context()
		require.NoError(t, db.SignupKeys.Insert(ant.WithoutHooks(ctx),
			&SignupKey{Full: "", Mail: "a@example.com", Ignored: "x"},
			&SignupKey{Full: "Ada", Mail: "not-an-address", Ignored: "x"},
			&SignupKey{Full: "Grace", Mail: "g@example.com", Ignored: "x"},
		))

		err := db.SignupKeys.Query().Check(ctx)
		require.EqualError(t, err, `ant: SignupKey.full_name: is required
ant: SignupKey.email: must be an email address`)

		// Nothing was written, so fixing the rows makes the check pass.
		_, err = db.SignupKeys.Unfiltered().Update(
			ant.WithoutHooks(ctx),
			ant.Set(&SignupKeys.Full, "Someone"),
			ant.Set(&SignupKeys.Mail, "s@example.com"),
		)
		require.NoError(t, err)
		require.NoError(t, db.SignupKeys.Query().Check(ctx))
	})
}

// Wrapped holds a tagged anonymous struct, as an API with a nested object does.
type Wrapped struct {
	ant.Base
	Profile `json:"profile"`
}

// Profile is Wrapped's nested part.
type Profile struct {
	City string `json:"city" ant:"column=city"`
}

func (Wrapped) Configure(b *ant.ModelBuilder[Wrapped]) {
	b.Table("wrapped")
	b.Validate(&Wrappeds.City, validate.Required[string]())
}

// Wrappeds is Wrapped's probe.
var Wrappeds = ant.Fields[Wrapped]()

// WrappedDB holds it.
type WrappedDB struct {
	ant.Context
	Wrappeds ant.Table[Wrapped]
}

const wrappedDDL = `CREATE TABLE wrapped (id BIGSERIAL PRIMARY KEY, city TEXT NOT NULL)`

// A field of a tagged anonymous struct is named the way encoding/json names it,
// with the wrapper in front.
func TestValidationErrorNamesANestedField(t *testing.T) {
	fixture.RunWith(t, wrappedDDL, func(t *testing.T, db *WrappedDB) {
		err := db.Wrappeds.Insert(t.Context(), &Wrapped{})

		var invalid *ant.ValidationError
		require.ErrorAs(t, err, &invalid)
		require.Equal(t, "profile.city", invalid.Field)
	})
}

// NestedGeo is the untagged innermost embedding of NestedAddr; encoding/json
// promotes Zip so it sits directly under the "addr" object.
type NestedGeo struct {
	Zip string `json:"zip" ant:"column=zip"`
}

// NestedAddr embeds NestedGeo without a json tag and declares its own City.
type NestedAddr struct {
	NestedGeo
	City string `json:"city" ant:"column=city"`
}

// NestedDeep is the three-level shape from the #362 review: the tagged
// anonymous NestedAddr is the JSON object "addr".
type NestedDeep struct {
	ID         int64 `json:"id"`
	NestedAddr `json:"addr"`
}

func (NestedDeep) Configure(b *ant.ModelBuilder[NestedDeep]) {
	b.Table("nested_deep")
	b.Validate(&NestedDeeps.Zip, validate.Required[string]())
}

// NestedDeeps is NestedDeep's probe.
var NestedDeeps = ant.Fields[NestedDeep]()

// NestedDeepDB holds it.
type NestedDeepDB struct {
	ant.Context
	NestedDeeps ant.Table[NestedDeep]
}

const nestedDeepDDL = `CREATE TABLE nested_deep (
	id BIGSERIAL PRIMARY KEY,
	zip TEXT NOT NULL,
	city TEXT NOT NULL
)`

// A rule on a field three struct levels down is named with the full JSON path
// encoding/json writes, including through an untagged middle embedding. The
// old prefix replacement reported "zip" instead of "addr.zip".
func TestValidationErrorNamesADeepNestedField(t *testing.T) {
	fixture.RunWith(t, nestedDeepDDL, func(t *testing.T, db *NestedDeepDB) {
		err := db.NestedDeeps.Insert(t.Context(), &NestedDeep{})

		var invalid *ant.ValidationError
		require.ErrorAs(t, err, &invalid)
		require.Equal(t, "addr.zip", invalid.Field)
		require.ErrorIs(t, err, validate.ErrRequired)
	})
}

// NestedHomeStreet is the value behind NestedHome.Home, an explicit
// ant:"embedded" named field that also carries a json tag.
type NestedHomeStreet struct {
	Street string `json:"street" ant:"column=street"`
}

// NestedHome promotes Home's columns into its own table (ant embedded) while
// encoding/json nests the object under "home".
type NestedHome struct {
	ID   int64            `json:"id"`
	Home NestedHomeStreet `json:"home" ant:"embedded"`
}

func (NestedHome) Configure(b *ant.ModelBuilder[NestedHome]) {
	b.Table("nested_home")
	b.Validate(&NestedHomes.Home.Street, validate.Required[string]())
}

// NestedHomes is NestedHome's probe.
var NestedHomes = ant.Fields[NestedHome]()

// NestedHomeDB holds it.
type NestedHomeDB struct {
	ant.Context
	NestedHomes ant.Table[NestedHome]
}

const nestedHomeDDL = `CREATE TABLE nested_home (
	id BIGSERIAL PRIMARY KEY,
	street TEXT NOT NULL
)`

// An ant:"embedded" named struct field still nests under its json name in the
// ValidationError path: the old code reported "street" instead of "home.street".
func TestValidationErrorNamesAnEmbeddedJSONField(t *testing.T) {
	fixture.RunWith(t, nestedHomeDDL, func(t *testing.T, db *NestedHomeDB) {
		err := db.NestedHomes.Insert(t.Context(), &NestedHome{})

		var invalid *ant.ValidationError
		require.ErrorAs(t, err, &invalid)
		require.Equal(t, "home.street", invalid.Field)
	})
}

// CheckBook is the many side of CheckAuthor's relation.
type CheckBook struct {
	ID            int64
	CheckAuthorID int64
	Title         string `json:"title"`
}

// CheckAuthor carries a relation only to put Include on a Check query; its
// rule names its own Name field, which includes cannot affect.
type CheckAuthor struct {
	ID    int64
	Name  string `json:"name"`
	Books []CheckBook
}

func (CheckAuthor) Configure(b *ant.ModelBuilder[CheckAuthor]) {
	b.Table("check_authors")
	b.Validate(&CheckAuthors.Name, validate.Required[string]())
}

// CheckAuthors is CheckAuthor's probe.
var CheckAuthors = ant.Fields[CheckAuthor]()

// CheckIncludeDB holds the author and book tables.
type CheckIncludeDB struct {
	ant.Context
	CheckAuthors ant.Table[CheckAuthor]
	CheckBooks   ant.Table[CheckBook]
}

const checkIncludeDDL = `
CREATE TABLE check_authors (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE check_books (
	id BIGSERIAL PRIMARY KEY,
	check_author_id BIGINT NOT NULL REFERENCES check_authors,
	title TEXT NOT NULL
)`

// Check reads the model's own rows even when the query carries Include: rules
// cannot name relation fields, so the includes are dropped for the read instead
// of failing with ErrIncludeInEach and checking nothing.
func TestCheckWithIncludeDropsIncludesAndValidates(t *testing.T) {
	fixture.RunWith(t, checkIncludeDDL, func(t *testing.T, db *CheckIncludeDB) {
		ctx := t.Context()

		// A row that fails the Name rule, written without hooks so it exists.
		require.NoError(t, db.CheckAuthors.Insert(ant.WithoutHooks(ctx),
			&CheckAuthor{Name: ""},
		))

		require.NoError(t, db.CheckBooks.Insert(ctx,
			&CheckBook{CheckAuthorID: 1, Title: "first"},
		))

		err := db.CheckAuthors.Query().
			Include(&CheckAuthors.Books).
			Check(ctx)

		var invalid *ant.ValidationError
		require.ErrorAs(t, err, &invalid)
		require.Equal(t, "name", invalid.Field)
		require.NotErrorIs(t, err, ant.ErrIncludeInEach)
	})
}

// CheckReadErrRow has a plain string Name; a NULL in that column cannot scan
// into the non-pointer field, which gives a deterministic mid-stream read
// error after the first row has already accumulated a validation failure.
type CheckReadErrRow struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (CheckReadErrRow) Configure(b *ant.ModelBuilder[CheckReadErrRow]) {
	b.Table("check_read_err_rows")
	b.Column(&CheckReadErrRows.Name).Nullable()
	b.Validate(&CheckReadErrRows.Name, validate.Required[string]())
}

// CheckReadErrRows is CheckReadErrRow's probe.
var CheckReadErrRows = ant.Fields[CheckReadErrRow]()

// CheckReadErrDB holds it.
type CheckReadErrDB struct {
	ant.Context
	CheckReadErrRows ant.Table[CheckReadErrRow]
}

const checkReadErrDDL = `CREATE TABLE check_read_err_rows (
	id BIGSERIAL PRIMARY KEY,
	name TEXT
)`

// A read error must be returned alone: joining it with accumulated
// ValidationErrors makes errors.As find a ValidationError and a handler would
// answer 422 for a dropped connection. Here row 1 fails the rule and row 2 has
// a NULL that cannot scan into the string field.
func TestCheckReturnsReadErrorAlone(t *testing.T) {
	fixture.RunWith(t, checkReadErrDDL, func(t *testing.T, db *CheckReadErrDB) {
		ctx := t.Context()

		_, err := db.DB().ExecContext(ctx,
			`INSERT INTO check_read_err_rows (name) VALUES ('')`)
		require.NoError(t, err)

		_, err = db.DB().ExecContext(ctx,
			`INSERT INTO check_read_err_rows (name) VALUES (NULL)`)
		require.NoError(t, err)

		err = db.CheckReadErrRows.Query().
			OrderBy(&CheckReadErrRows.ID).
			Check(ctx)

		require.Error(t, err)

		var invalid *ant.ValidationError
		require.False(
			t,
			errors.As(err, &invalid),
			"read error must not be joined with validation failures, got %v",
			err,
		)

		require.ErrorContains(t, err, "converting NULL")
	})
}
