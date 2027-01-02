package value_handling

import (
	"database/sql/driver"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/secure"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Money has an IsZero of its own whose meaning is "amount is zero". ant must not
// call it: a zero amount in a named currency is a real value (#854).
type Money struct {
	Amount   int64
	Currency string
}

func (m Money) IsZero() bool { return m.Amount == 0 }

func (m Money) Value() (driver.Value, error) {
	return fmt.Sprintf("%d %s", m.Amount, m.Currency), nil
}

func (Money) ColumnType(string) string { return "text" }

func (m *Money) Scan(src any) error {
	switch v := src.(type) {
	case string:
		_, err := fmt.Sscanf(v, "%d %s", &m.Amount, &m.Currency)

		return err
	case []byte:
		_, err := fmt.Sscanf(string(v), "%d %s", &m.Amount, &m.Currency)

		return err
	case nil:
		*m = Money{}

		return nil
	default:
		return fmt.Errorf("cannot scan %T into Money", src)
	}
}

type ZeroStructRow struct {
	ID     int64
	Price  Money
	Secret Money `ant:"writeonly"`
}

type ZeroStructRowsDB struct {
	ant.Context
	Rows ant.Table[ZeroStructRow]
}

var ZeroStructRows = ant.Fields[ZeroStructRow]()

func (ZeroStructRow) Configure(b *ant.ModelBuilder[ZeroStructRow]) {
	b.Column(&ZeroStructRows.Price).Default("'100 EUR'")
}

// A type with its own IsZero is still a normal struct value: a zero amount does
// not take the column's default on InsertMany, and a zero amount in a writeonly
// column is still written by Update (#854).
func TestIsZeroIgnoresOtherTypesIsZero(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[ZeroStructRowsDB](t, target, ant.WithTracking(true))
		require.NoError(t, db.EnsureCreated(ctx))

		rows := []*ZeroStructRow{
			{Price: Money{0, "EUR"}, Secret: Money{5, "USD"}},
			{Price: Money{5, "USD"}, Secret: Money{1, "USD"}},
		}
		_, err := db.Rows.InsertMany(ctx, rows)
		require.NoError(t, err)

		rawText := func(id int64, column string) string {
			t.Helper()

			var raw string

			require.NoError(t, target.DB.QueryRowContext(
				ctx,
				"SELECT "+column+" FROM zero_struct_rows WHERE id = "+target.Dialect.Placeholder(1),
				id,
			).Scan(&raw))

			return raw
		}

		require.Equal(t, "0 EUR", rawText(rows[0].ID, "price"))
		require.Equal(t, "5 USD", rawText(rows[1].ID, "price"))

		loaded, err := db.Rows.Find(ctx, rows[0].ID)
		require.NoError(t, err)

		loaded.Secret = Money{0, "EUR"}

		require.NoError(t, db.SaveChanges(ctx))
		require.Equal(t, "0 EUR", rawText(rows[0].ID, "secret"))

		loaded.Secret = Money{0, "USD"}
		require.NoError(t, db.Rows.Update(ctx, loaded))
		require.Equal(t, "0 USD", rawText(rows[0].ID, "secret"))
	})
}

// SecureDefault keeps an encrypted column with a database default.
type SecureDefault struct {
	ID   int64
	Name string `ant:"unique"`
	Code secure.Value[string]
}

type SecureDefaultsDB struct {
	ant.Context
	Defaults ant.Table[SecureDefault]
}

var SecureDefaults = ant.Fields[SecureDefault]()

func (SecureDefault) Configure(b *ant.ModelBuilder[SecureDefault]) {
	b.Column(&SecureDefaults.Code).Nullable().Default("NULL")
}

// secure.New("") is zero for a default column on every write path, as
// InsertMany already treated it: Insert, InsertMany and Upsert leave the default
// to the database (#854).
func TestSecureEmptyUsesDefaultOnEveryPath(t *testing.T) {
	fixture.Serial(t)
	require.NoError(t, secure.SetKeys("k1", map[string][]byte{"k1": make([]byte, 32)}))

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[SecureDefaultsDB](t, target, ant.WithTracking(true))
		require.NoError(t, db.EnsureCreated(ctx))

		one := &SecureDefault{Name: "one", Code: secure.New("")}
		require.NoError(t, db.Defaults.Insert(ctx, one))

		two := &SecureDefault{Name: "two", Code: secure.New("")}
		_, err := db.Defaults.InsertMany(ctx, []*SecureDefault{two})
		require.NoError(t, err)

		tookDefault := func(row *SecureDefault) {
			t.Helper()

			var nulls int

			require.NoError(t, target.DB.QueryRowContext(
				ctx,
				"SELECT COUNT(*) FROM secure_defaults WHERE id = "+target.Dialect.Placeholder(
					1,
				)+" AND code IS NULL",
				row.ID,
			).Scan(&nulls))

			require.Equal(t, 1, nulls, "row %s took the default", row.Name)
		}

		tookDefault(one)
		tookDefault(two)

		fixture.Lacks(t, target, dialect.OnConflict)

		three := &SecureDefault{Name: "three", Code: secure.New("")}
		_, err = db.Defaults.Upsert(ctx, three, ant.OnConflict(&SecureDefaults.Name))
		require.NoError(t, err)
		tookDefault(three)
	})
}

// Assigning the same secret back does not write the row, and NewExact equals
// the first value EachKey returns (#854).
func TestSameSecretDoesNotWrite(t *testing.T) {
	fixture.Serial(t)
	require.NoError(t, secure.SetKeys("k1", map[string][]byte{"k1": make([]byte, 32)}))
	require.Equal(t, secure.NewExact("k"), secure.EachKey("k")[0])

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

		session := ant.Session(db)
		loaded, err := session.Patients.Find(ctx, ann.ID)
		require.NoError(t, err)

		loaded.SSN = secure.New("123-45-6789")
		loaded.Code = secure.NewExact("A-1")
		loaded.Count = secure.New(7)
		loaded.Opt = secure.New("opt")

		changed, err := session.HasChanges(ctx)
		require.NoError(t, err)
		require.False(t, changed, "the same secrets are no change")
	})
}
