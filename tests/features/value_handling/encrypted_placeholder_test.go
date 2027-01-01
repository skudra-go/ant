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
	ID    int64
	Name  string
	SSN   secure.Value[string]
	Code  secure.Exact[string]
	Count secure.Value[int]
	Opt   secure.Value[string]
}

func (SecurePatient) Configure(b *ant.ModelBuilder[SecurePatient]) {
	b.Column(&SecurePatients.Opt).Nullable()
}

type SecurePatientsDB struct {
	ant.Context
	Patients ant.Table[SecurePatient]
}

var SecurePatients = ant.Fields[SecurePatient]()

// SecureLogin keeps a writeonly secret that a PUT body may echo back.
type SecureLogin struct {
	ID     int64
	Name   string
	Secret secure.Value[string] `ant:"writeonly"`
}

type SecureLoginsDB struct {
	ant.Context
	Logins ant.Table[SecureLogin]
}

var SecureLogins = ant.Fields[SecureLogin]()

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
			Name:  "Ann",
			SSN:   secure.New("123-45-6789"),
			Code:  secure.NewExact("A-1"),
			Count: secure.New(7),
			Opt:   secure.New("opt"),
		}
		require.NoError(t, db.Patients.Insert(ctx, ann))

		// A request body echoes the placeholder back onto a new entity.
		body := fmt.Sprintf(
			`{"ID":%d,"Name":"Anna","SSN":"[encrypted]","Code":"[encrypted]","Count":"[encrypted]","Opt":"[encrypted]"}`,
			ann.ID,
		)

		var in SecurePatient
		require.NoError(t, json.Unmarshal([]byte(body), &in))
		err := db.Patients.Update(ctx, &in)
		require.Error(t, err)
		require.ErrorContains(t, err, "[encrypted]")

		got, err := db.Patients.NoTracking().Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "Ann", got.Name)
		require.Equal(t, "123-45-6789", got.SSN.V)
		require.Equal(t, "A-1", got.Code.V)
		require.Equal(t, 7, got.Count.V)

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

		got, err = db.Patients.NoTracking().Find(ctx, ann.ID)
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

		loadedBody := `{"SSN":"[encrypted]","Code":"[encrypted]","Count":"[encrypted]","Opt":"[encrypted]"}`
		require.NoError(t, json.Unmarshal([]byte(loadedBody), loaded))
		loaded.Name = "Annette"

		require.NoError(t, db.SaveChanges(ctx))

		got, err = db.Patients.NoTracking().Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "Annette", got.Name)
		require.Equal(t, "123-45-6789", got.SSN.V)
		require.Equal(t, "A-1", got.Code.V)
		require.Equal(t, 7, got.Count.V)
		require.Equal(t, "opt", got.Opt.V)

		// A plain value, including an empty string, still writes.
		loaded.SSN = secure.New("")

		require.NoError(t, db.SaveChanges(ctx))
		got, err = db.Patients.NoTracking().Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "", got.SSN.V)
	})
}

// Only a value whose V is still zero is refused: after decoding the placeholder
// into a new struct, setting V makes the value writable again, for Value and
// Exact alike (#854).
func TestEncryptedPlaceholderWriteAfterSettingValue(t *testing.T) {
	fixture.Serial(t)
	require.NoError(t, secure.SetKeys("k1", map[string][]byte{"k1": make([]byte, 32)}))

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[SecurePatientsDB](t, target, ant.WithTracking(true))
		require.NoError(t, db.EnsureCreated(ctx))

		ann := &SecurePatient{
			Name:  "Ann",
			SSN:   secure.New("123-45-6789"),
			Code:  secure.NewExact("A-1"),
			Count: secure.New(7),
		}
		require.NoError(t, db.Patients.Insert(ctx, ann))

		body := fmt.Sprintf(
			`{"ID":%d,"Name":"Set","SSN":"[encrypted]","Code":"[encrypted]","Count":"[encrypted]"}`,
			ann.ID,
		)

		var in SecurePatient
		require.NoError(t, json.Unmarshal([]byte(body), &in))
		in.SSN.V = "999"

		// Count and Code are still zero under their placeholders, so the write is
		// refused until every echoed field has a value.
		require.Error(t, db.Patients.Update(ctx, &in))

		in.Code.V = "C-9"
		in.Count.V = 11

		require.NoError(t, db.Patients.Update(ctx, &in))

		got, err := db.Patients.NoTracking().Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "Set", got.Name)
		require.Equal(t, "999", got.SSN.V)
		require.Equal(t, "C-9", got.Code.V)
		require.Equal(t, 11, got.Count.V)
	})
}

// An empty string, zero and NULL are real stored values. Decoding the
// placeholder onto a row that was loaded with them keeps them, and SaveChanges
// still saves the rest of the entity (#854).
func TestEncryptedPlaceholderOnLoadedNullOrEmpty(t *testing.T) {
	fixture.Serial(t)
	require.NoError(t, secure.SetKeys("k1", map[string][]byte{"k1": make([]byte, 32)}))

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[SecurePatientsDB](t, target, ant.WithTracking(true))
		require.NoError(t, db.EnsureCreated(ctx))

		row := &SecurePatient{
			Name:  "Empty",
			SSN:   secure.New(""),
			Code:  secure.NewExact("A-1"),
			Count: secure.New(0),
			Opt:   secure.New("to-be-null"),
		}
		require.NoError(t, db.Patients.Insert(ctx, row))

		affected, err := ant.Raw[any](
			db, "UPDATE secure_patients SET opt = NULL WHERE id = ?", row.ID,
		).Exec(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, affected)

		// Open a fresh context so the loaded row comes from the database, not from
		// this context's identity map.
		loadedDB := fixture.Open[SecurePatientsDB](t, target, ant.WithTracking(true))
		loaded, err := loadedDB.Patients.Find(ctx, row.ID)
		require.NoError(t, err)
		require.Equal(t, "", loaded.SSN.V)
		require.Equal(t, 0, loaded.Count.V)
		require.Equal(t, "", loaded.Opt.V)

		body := `{"SSN":"[encrypted]","Code":"[encrypted]","Count":"[encrypted]","Opt":"[encrypted]"}`
		require.NoError(t, json.Unmarshal([]byte(body), loaded))
		loaded.Name = "Empty saved"

		require.NoError(t, loadedDB.SaveChanges(ctx))

		got, err := db.Patients.NoTracking().Find(ctx, row.ID)
		require.NoError(t, err)
		require.Equal(t, "Empty saved", got.Name)
		require.Equal(t, "", got.SSN.V)
		require.Equal(t, "A-1", got.Code.V)
		require.Equal(t, 0, got.Count.V)
		require.Equal(t, "", got.Opt.V)

		var nulls int
		require.NoError(t, target.DB.QueryRowContext(
			ctx, "SELECT COUNT(*) FROM secure_patients WHERE id = ? AND opt IS NULL", row.ID,
		).Scan(&nulls))

		require.Equal(t, 1, nulls)
	})
}

// A writeonly secret that a PUT body echoes as the placeholder is left alone,
// and the rest of the entity is saved, as decision 322 says (#854).
func TestEncryptedPlaceholderWriteOnlyKeepsSecret(t *testing.T) {
	fixture.Serial(t)
	require.NoError(t, secure.SetKeys("k1", map[string][]byte{"k1": make([]byte, 32)}))

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[SecureLoginsDB](t, target, ant.WithTracking(true))
		require.NoError(t, db.EnsureCreated(ctx))

		login := &SecureLogin{Name: "Ann", Secret: secure.New("hunter2")}
		require.NoError(t, db.Logins.Insert(ctx, login))

		stored := func() string {
			t.Helper()

			raw, err := ant.Raw[string](
				db, "SELECT secret FROM secure_logins WHERE id = ?", login.ID,
			).First(ctx)
			require.NoError(t, err)

			return *raw
		}
		before := stored()

		body := fmt.Sprintf(`{"ID":%d,"Name":"Annette","Secret":"[encrypted]"}`, login.ID)

		var in SecureLogin
		require.NoError(t, json.Unmarshal([]byte(body), &in))
		require.NoError(t, db.Logins.Update(ctx, &in))

		got, err := db.Logins.NoTracking().Find(ctx, login.ID)
		require.NoError(t, err)
		require.Equal(t, "Annette", got.Name)
		require.Equal(t, before, stored(), "the echoed placeholder left the secret alone")

		// A plain writeonly value still writes.
		next := fmt.Sprintf(`{"ID":%d,"Name":"Annette","Secret":"newpass"}`, login.ID)
		var changed SecureLogin
		require.NoError(t, json.Unmarshal([]byte(next), &changed))
		require.NoError(t, db.Logins.Update(ctx, &changed))

		after := stored()
		require.NotEqual(t, before, after)

		var saved secure.Value[string]
		require.NoError(t, saved.Scan(after))
		require.Equal(t, "newpass", saved.V)
	})
}
