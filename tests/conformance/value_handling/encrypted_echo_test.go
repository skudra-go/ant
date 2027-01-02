package value_handling

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/secure"
	"github.com/skudra-go/ant/validate"
)

type EchoPatient struct {
	ID    int64
	Code  string `ant:"unique"`
	SSN   secure.Value[string]
	Count secure.Value[int]
}

type EchoStaged struct {
	ID   int64
	Code string
}

type EchoWard struct {
	ID   int64
	Name string
	Beds []EchoBed
}

type EchoBed struct {
	ID         int64
	EchoWardID int64
	Label      string
	Pin        secure.Value[string]
}

type EchoLogin struct {
	ID     int64
	Name   string
	Secret secure.Value[string] `ant:"writeonly"`
}

type EchoPointerLogin struct {
	ID     int64
	Name   string
	Secret *secure.Value[string] `ant:"writeonly"`
}

type EchoBadge struct {
	ID     int64
	Name   string
	Serial secure.Value[string] `ant:"immutable"`
}

type EchoRequired struct {
	ID  int64
	SSN secure.Value[string]
}

var (
	EchoPatients  = ant.Fields[EchoPatient]()
	EchoLogins    = ant.Fields[EchoLogin]()
	EchoStageds   = ant.Fields[EchoStaged]()
	EchoRequireds = ant.Fields[EchoRequired]()
)

func (EchoRequired) Configure(b *ant.ModelBuilder[EchoRequired]) {
	b.Validate(&EchoRequireds.SSN, validate.Required[secure.Value[string]]())
}

type EchoDB struct {
	ant.Context
	Patients ant.Table[EchoPatient]
	Staged   ant.Table[EchoStaged]
	Wards    ant.Table[EchoWard]
	Beds     ant.Table[EchoBed]
	Logins   ant.Table[EchoLogin]
	Pointers ant.Table[EchoPointerLogin]
	Badges   ant.Table[EchoBadge]
	Required ant.Table[EchoRequired]
}

func decodeEcho(t *testing.T, into any, body string, args ...any) {
	t.Helper()
	require.NoError(t, json.Unmarshal(fmt.Appendf(nil, body, args...), into))
}

func TestEncryptedEcho(t *testing.T) {
	testdb.Serial(t)
	require.NoError(t, secure.SetKeys("k", map[string][]byte{"k": make([]byte, 32)}))

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[EchoDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		seq := 0
		stored := func(t *testing.T, ssn string) *EchoPatient {
			t.Helper()

			seq++
			p := &EchoPatient{
				Code:  fmt.Sprint("p", seq),
				SSN:   secure.New(ssn),
				Count: secure.New(seq),
			}
			require.NoError(t, db.Patients.Insert(ctx, p))

			return p
		}

		row := func(t *testing.T, id int64) *EchoPatient {
			t.Helper()

			p, err := db.Patients.NoTracking().Find(ctx, id)
			require.NoError(t, err)

			return p
		}

		echo := func(t *testing.T, id int64, code string) *EchoPatient {
			t.Helper()

			var in EchoPatient
			decodeEcho(t, &in, `{"ID":%d,"Code":%q,"SSN":"[encrypted]","Count":5}`, id, code)

			return &in
		}

		refused := func(t *testing.T, err error) {
			t.Helper()
			require.ErrorContains(t, err, "[encrypted]")
		}

		for name, write := range map[string]func(*EchoPatient) error{
			"Update": func(p *EchoPatient) error { return db.Patients.Update(ctx, p) },
			"UpdateMany": func(p *EchoPatient) error {
				_, err := db.Patients.UpdateMany(ctx, []*EchoPatient{p}, ant.F(&EchoPatients.SSN))

				return err
			},
			"Set": func(p *EchoPatient) error {
				_, err := db.Patients.Where(ant.Eq(&EchoPatients.ID, p.ID)).Update(ctx, ant.Set(&EchoPatients.SSN, p.SSN))

				return err
			},
			"Upsert": func(p *EchoPatient) error {
				p.ID = 0
				_, err := db.Patients.Upsert(ctx, p, ant.OnConflict(&EchoPatients.Code).DoUpdate(ant.F(&EchoPatients.SSN)))

				return err
			},
			"Merge": func(p *EchoPatient) error {
				if err := db.Staged.Insert(ctx, &EchoStaged{Code: p.Code}); err != nil {
					return err
				}

				_, err := ant.Merge(&db.Patients, db.Staged.Query(), ant.EqCol(&EchoPatients.Code, &EchoStageds.Code)).
					WhenMatched(ant.Set(&EchoPatients.SSN, p.SSN)).
					Exec(ctx)

				return err
			},
		} {
			t.Run("refused/"+name, func(t *testing.T) {
				p := stored(t, "secret")

				err := write(echo(t, p.ID, p.Code))
				if errors.Is(err, ant.ErrUnsupported) {
					t.Skip(err)
				}

				require.Equal(t, "secret", row(t, p.ID).SSN.V, "the stored secret was lost")
				refused(t, err)
			})
		}

		for name, write := range map[string]func(*EchoPatient) error{
			"Insert": func(p *EchoPatient) error { return db.Patients.Insert(ctx, p) },
			"InsertMany": func(p *EchoPatient) error {
				_, err := db.Patients.InsertMany(ctx, []*EchoPatient{p})

				return err
			},
			"FirstOrCreate": func(p *EchoPatient) error {
				_, _, err := db.Patients.FirstOrCreate(ctx, p, ant.Eq(&EchoPatients.Code, p.Code))

				return err
			},
			"PrepareBulk": func(p *EchoPatient) error {
				_, err := ant.PrepareBulk(db, []*EchoPatient{p})

				return err
			},
		} {
			t.Run("refused/"+name, func(t *testing.T) {
				refused(t, write(echo(t, 0, "new-"+name)))
			})
		}

		t.Run("error kind is Invalid", func(t *testing.T) {
			p := stored(t, "secret")
			require.Equal(
				t,
				ant.KindInvalid,
				ant.KindOf(db.Patients.Update(ctx, echo(t, p.ID, p.Code))),
			)
		})

		t.Run("savepoint", func(t *testing.T) {
			p, q := stored(t, "one"), stored(t, "two")
			require.NoError(t, db.Tx(ctx, func(tx *EchoDB) error {
				refused(t, tx.Tx(ctx, func(inner *EchoDB) error {
					return inner.Patients.Update(ctx, echo(t, p.ID, p.Code))
				}))

				return tx.Patients.Update(
					ctx,
					&EchoPatient{ID: q.ID, Code: q.Code, SSN: secure.New("changed")},
				)
			}))

			require.Equal(t, "one", row(t, p.ID).SSN.V)
			require.Equal(t, "changed", row(t, q.ID).SSN.V)
		})

		t.Run("Attempts does not retry", func(t *testing.T) {
			p, runs := stored(t, "one"), 0
			refused(t, db.Tx(
				ctx,
				func(tx *EchoDB) error {
					runs++

					return tx.Patients.Update(ctx, echo(t, p.ID, p.Code))
				},
				ant.Attempts(3),
			))

			require.Equal(t, 1, runs)
		})

		for name, save := range map[string]func(*EchoDB, *EchoPatient) error{
			"SaveChanges": func(s *EchoDB, _ *EchoPatient) error { return s.SaveChanges(ctx) },
			"Update": func(s *EchoDB, p *EchoPatient) error {
				return s.Patients.Update(ctx, p)
			},
			"UpdateMany": func(s *EchoDB, p *EchoPatient) error {
				_, err := s.Patients.UpdateMany(ctx, []*EchoPatient{p}, ant.F(&EchoPatients.SSN), ant.F(&EchoPatients.Code))

				return err
			},
		} {
			t.Run("loaded empty secret/"+name, func(t *testing.T) {
				p := stored(t, "")
				s := ant.Session(db)
				loaded, err := s.Patients.Find(ctx, p.ID)
				require.NoError(t, err)

				decodeEcho(
					t,
					loaded,
					`{"Code":"renamed-%s","SSN":"[encrypted]","Count":"[encrypted]"}`,
					name,
				)

				require.NoError(t, save(s, loaded))
				require.Equal(t, "renamed-"+name, row(t, p.ID).Code)
				require.Empty(t, row(t, p.ID).SSN.V)
			})
		}

		t.Run("writeonly loaded, decoded, saved", func(t *testing.T) {
			l := &EchoLogin{Name: "ann", Secret: secure.New("pw")}
			require.NoError(t, db.Logins.Insert(ctx, l))
			s := ant.Session(db)
			loaded, err := s.Logins.Find(ctx, l.ID)
			require.NoError(t, err)
			decodeEcho(t, loaded, `{"Name":"bea","Secret":"[encrypted]"}`)
			require.NoError(t, s.SaveChanges(ctx))
			got, err := db.Logins.Find(ctx, l.ID)
			require.NoError(t, err)
			require.Equal(t, "bea", got.Name)
		})

		t.Run("UpdateMany naming a writeonly placeholder", func(t *testing.T) {
			l := &EchoLogin{Name: "ann", Secret: secure.New("pw")}
			require.NoError(t, db.Logins.Insert(ctx, l))

			var in EchoLogin
			decodeEcho(t, &in, `{"ID":%d,"Secret":"[encrypted]"}`, l.ID)
			_, err := db.Logins.UpdateMany(ctx, []*EchoLogin{&in}, ant.F(&EchoLogins.Secret))
			refused(t, err)
		})

		t.Run("writeonly pointer keeps the secret", func(t *testing.T) {
			pw := secure.New("pw")
			l := &EchoPointerLogin{Name: "ann", Secret: &pw}
			require.NoError(t, db.Pointers.Insert(ctx, l))

			var in EchoPointerLogin
			decodeEcho(t, &in, `{"ID":%d,"Name":"bea","Secret":"[encrypted]"}`, l.ID)
			require.NoError(t, db.Pointers.Update(ctx, &in))
			raw, err := ant.Raw[string](db, "SELECT secret FROM echo_pointer_logins").First(ctx)
			require.NoError(t, err)

			var kept secure.Value[string]
			require.NoError(t, kept.Scan(*raw))
			require.Equal(t, "pw", kept.V, "the stored secret was lost")
		})

		t.Run("inserted unset, decoded, saved", func(t *testing.T) {
			s := ant.Session(db)
			p := &EchoPatient{Code: "unset"}
			require.NoError(t, s.Patients.Insert(ctx, p))
			decodeEcho(t, p, `{"Code":"unset-2","SSN":"[encrypted]"}`)
			require.NoError(t, s.SaveChanges(ctx))
			require.Equal(t, "unset-2", row(t, p.ID).Code)
		})

		t.Run("untracked child", func(t *testing.T) {
			ward := &EchoWard{Name: "w"}
			require.NoError(t, db.Wards.Insert(ctx, ward))
			bed := &EchoBed{EchoWardID: ward.ID, Label: "a", Pin: secure.New("1234")}
			require.NoError(t, db.Beds.Insert(ctx, bed))

			s := ant.Session(db)
			loaded, err := s.Wards.Find(ctx, ward.ID)
			require.NoError(t, err)

			var in EchoBed
			decodeEcho(t, &in, `{"ID":%d,"Label":"a","Pin":"[encrypted]"}`, bed.ID)
			loaded.Beds = append(loaded.Beds, in)

			require.NoError(t, s.SaveChanges(ctx))

			got, err := db.Beds.Find(ctx, bed.ID)
			require.NoError(t, err)
			require.Equal(t, "1234", got.Pin.V)
		})

		t.Run("immutable is read back", func(t *testing.T) {
			b := &EchoBadge{Name: "a", Serial: secure.New("S-1")}
			require.NoError(t, db.Badges.Insert(ctx, b))

			var in EchoBadge
			decodeEcho(t, &in, `{"ID":%d,"Name":"b","Serial":"[encrypted]"}`, b.ID)
			require.NoError(t, db.Badges.Update(ctx, &in))
			require.Equal(t, "S-1", in.Serial.V)
		})

		for _, v := range []string{"", "1"} {
			t.Run(fmt.Sprintf("the same value is no change/%q", v), func(t *testing.T) {
				p := stored(t, v)
				s := ant.Session(db)
				loaded, err := s.Patients.Find(ctx, p.ID)
				require.NoError(t, err)

				loaded.SSN = secure.Value[string]{V: v}
				changed, err := s.HasChanges(ctx)
				require.NoError(t, err)
				require.False(t, changed)
			})
		}

		t.Run("required", func(t *testing.T) {
			for name, body := range map[string]string{"empty": `{"SSN":""}`, "placeholder": `{"SSN":"[encrypted]"}`} {
				var in EchoRequired
				decodeEcho(t, &in, "%s", body)
				require.ErrorIs(t, db.Required.Insert(ctx, &in), validate.ErrRequired, name)
			}

			require.ErrorIs(
				t,
				db.Required.Insert(ctx, &EchoRequired{SSN: secure.New("")}),
				validate.ErrRequired,
			)

			require.NoError(t, db.Required.Insert(ctx, &EchoRequired{SSN: secure.New("x")}))
		})
	})
}
