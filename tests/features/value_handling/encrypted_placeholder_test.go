package value_handling

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/secure"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// SecurePatient keeps encrypted values that a PUT handler can echo back.
type SecurePatient struct {
	ID   int64
	Name string
	SSN  secure.Value[string]
	Code secure.Exact[string]
}

type SecurePatientsDB struct {
	ant.Context
	Patients ant.Table[SecurePatient]
}

var SecurePatients = ant.Fields[SecurePatient]()

// A whole write of an entity that holds only the "[encrypted]" placeholder names
// no value to store, so it fails instead of replacing the encrypted value with an
// encrypted empty one (#854).
func TestEncryptedPlaceholderWriteRefused(t *testing.T) {
	fixture.Serial(t) // secure.SetKeys is process-wide
	require.NoError(t, secure.SetKeys("k1", map[string][]byte{"k1": make([]byte, 32)}))

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[SecurePatientsDB](t, target, ant.WithTracking(true))
		require.NoError(t, db.EnsureCreated(ctx))

		ann := &SecurePatient{
			Name: "Ann",
			SSN:  secure.New("123-45-6789"),
			Code: secure.NewExact("A-1"),
		}
		require.NoError(t, db.Patients.Insert(ctx, ann))

		// A request body echoes the placeholder back onto a new entity.
		body := fmt.Sprintf(
			`{"ID":%d,"Name":"Anna","SSN":"[encrypted]","Code":"[encrypted]"}`, ann.ID,
		)

		var in SecurePatient
		require.NoError(t, json.Unmarshal([]byte(body), &in))
		err := db.Patients.Update(ctx, &in)
		require.Error(t, err)
		require.ErrorContains(t, err, "[encrypted]")

		got, err := db.Patients.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "Ann", got.Name)
		require.Equal(t, "123-45-6789", got.SSN.V)
		require.Equal(t, "A-1", got.Code.V)

		// An Exact placeholder alone is refused the same way.
		var exactOnly SecurePatient

		exactBody := fmt.Sprintf(
			`{"ID":%d,"Name":"Anna","SSN":"123-45-6789","Code":"[encrypted]"}`, ann.ID,
		)
		require.NoError(t, json.Unmarshal([]byte(exactBody), &exactOnly))
		err = db.Patients.Update(ctx, &exactOnly)
		require.Error(t, err)
		require.ErrorContains(t, err, "[encrypted]")

		// UpdateMany that names the column refuses the same value and keeps the row.
		var echoed SecurePatient
		require.NoError(t, json.Unmarshal([]byte(`{"SSN":"[encrypted]"}`), &echoed))
		echoed.ID = ann.ID
		_, err = db.Patients.UpdateMany(ctx, []*SecurePatient{&echoed}, ant.F(&SecurePatients.SSN))
		require.Error(t, err)
		require.ErrorContains(t, err, "[encrypted]")

		got, err = db.Patients.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "123-45-6789", got.SSN.V)

		// An insert of the placeholder fails too.
		var fresh SecurePatient
		require.NoError(t, json.Unmarshal([]byte(`{"Name":"New","SSN":"[encrypted]"}`), &fresh))
		require.Error(t, db.Patients.Insert(ctx, &fresh))

		// Decoding the placeholder onto the loaded row keeps the stored values and
		// SaveChanges writes nothing for them.
		loaded, err := db.Patients.Find(ctx, ann.ID)
		require.NoError(t, err)

		loadedBody := `{"SSN":"[encrypted]","Code":"[encrypted]"}`
		require.NoError(t, json.Unmarshal([]byte(loadedBody), loaded))
		loaded.Name = "Annette"

		require.NoError(t, db.SaveChanges(ctx))

		got, err = db.Patients.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "Annette", got.Name)
		require.Equal(t, "123-45-6789", got.SSN.V)
		require.Equal(t, "A-1", got.Code.V)

		// A plain value, including an empty string, still writes.
		loaded.SSN = secure.New("")

		require.NoError(t, db.SaveChanges(ctx))
		got, err = db.Patients.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "", got.SSN.V)
	})
}
