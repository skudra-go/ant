package model_definition

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// A nullable column is a pointer or sql.Null[T]. A plain field cannot hold
// NULL, so ant never has to guess what a zero value means.
type Profile struct {
	ID      int64
	Bio     *string
	Age     sql.Null[int64]
	Website string
}

type ProfileDB struct {
	ant.Context
	Profiles ant.Table[Profile]
}

var Profiles = ant.Fields[Profile]()

func TestNullable(t *testing.T) {
	ddl := `CREATE TABLE profiles (id BIGSERIAL PRIMARY KEY, bio TEXT, age BIGINT, website TEXT)`
	fixture.RunWith(t, ddl, func(t *testing.T, db *ProfileDB) {
		ctx := t.Context()

		t.Run("values round trip", func(t *testing.T) {
			p := &Profile{Bio: new("Gopher"), Age: sql.Null[int64]{V: 30, Valid: true}}
			require.NoError(t, db.Profiles.Insert(ctx, p))

			found, err := db.Profiles.Find(ctx, p.ID)
			require.NoError(t, err)
			require.Equal(t, "Gopher", *found.Bio)
			require.EqualValues(t, 30, found.Age.V)
			require.True(t, found.Age.Valid)
		})

		t.Run("NULL round trips", func(t *testing.T) {
			p := &Profile{}
			require.NoError(t, db.Profiles.Insert(ctx, p))

			found, err := db.Profiles.Find(ctx, p.ID)
			require.NoError(t, err)
			require.Nil(t, found.Bio)
			require.False(t, found.Age.Valid)
		})

		t.Run("empty is not NULL", func(t *testing.T) {
			p := &Profile{Bio: new("")}
			require.NoError(t, db.Profiles.Insert(ctx, p))

			found, err := db.Profiles.Find(ctx, p.ID)
			require.NoError(t, err)
			require.NotNil(t, found.Bio)
			require.Empty(t, *found.Bio)
		})

		t.Run("conditions treat nil and invalid as NULL", func(t *testing.T) {
			p := &Profile{Website: "nil-check"}
			require.NoError(t, db.Profiles.Insert(ctx, p))

			_, err := db.Profiles.Where(ant.Eq(&Profiles.Website, "nil-check"), ant.Eq(&Profiles.Bio, nil)).
				Single(ctx)
			require.NoError(t, err)

			_, err = db.Profiles.Where(
				ant.Eq(&Profiles.Website, "nil-check"),
				ant.Eq(&Profiles.Age, sql.Null[int64]{}),
			).
				Single(ctx)
			require.NoError(t, err)
		})

		t.Run("NULL in a plain field is an error", func(t *testing.T) {
			_, err := ant.Raw[Profile](db, `SELECT CAST(NULL AS CHAR(9)) AS website`).First(ctx)
			require.Error(t, err)

			require.Contains(
				t,
				err.Error(),
				"Profile.Website",
				"the wrapped error must name the model and field",
			)

			require.Contains(
				t,
				err.Error(),
				"string",
				"the wrapped error must name the field's type",
			)

			require.Contains(
				t,
				err.Error(),
				"*string or sql.Null[string]",
				"the wrapped error must name the fix",
			)

			require.Contains(
				t,
				err.Error(),
				"converting NULL to string is unsupported",
				"the wrapped error must keep the original scan error",
			)
		})

		t.Run("NULL in a plain field read with All is an error", func(t *testing.T) {
			_, err := ant.Raw[Profile](db, `SELECT CAST(NULL AS CHAR(9)) AS website`).All(ctx)
			require.Error(t, err)

			require.Contains(
				t,
				err.Error(),
				"Profile.Website",
				"the wrapped error must name the model and field",
			)

			require.Contains(
				t,
				err.Error(),
				"string",
				"the wrapped error must name the field's type",
			)

			require.Contains(
				t,
				err.Error(),
				"*string or sql.Null[string]",
				"the wrapped error must name the fix",
			)
		})

		t.Run("non-NULL conversion failure is reported as-is", func(t *testing.T) {
			_, err := ant.Raw[Profile](db, `SELECT 'abc' AS id`).First(ctx)
			require.Error(t, err)

			require.NotContains(
				t,
				err.Error(),
				"is NULL in the database",
				"a non-NULL conversion failure must not get the NULL message",
			)

			require.NotContains(
				t,
				err.Error(),
				"make it *",
				"a non-NULL conversion failure must not suggest a pointer",
			)

			require.Contains(
				t,
				err.Error(),
				"converting",
				"the original conversion error must be preserved",
			)
		})
	})
}
