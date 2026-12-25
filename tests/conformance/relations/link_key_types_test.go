package relations

import (
	"database/sql/driver"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/ids"
	"github.com/skudra-go/ant/internal/testdb"
)

// Serial is stored as text, as most UUID types are: Value writes it as hex and
// Scan reads it back.
type Serial [4]byte

func (s Serial) Value() (driver.Value, error) { return hex.EncodeToString(s[:]), nil }

func (s *Serial) Scan(src any) error {
	var text string

	switch src := src.(type) {
	case string:
		text = src
	case []byte:
		text = string(src)
	default:
		return fmt.Errorf("cannot scan %T into a Serial", src)
	}

	_, err := hex.Decode(s[:], []byte(text))

	return err
}

// PartCode is a key of a named string type.
type PartCode string

// Robot and Part are linked through Fitting, whose columns are of other Go types
// than the keys they hold: a pointer, and a plain string. Its own key and its
// version are ant's to fill.
type Robot struct {
	ID    Serial
	Name  string
	Parts []Part
}

func (Robot) Configure(b *ant.ModelBuilder[Robot]) {
	b.Column(&Robots.ID).Type("varchar(8)")
	b.ManyToMany(&Robots.Parts).Through("fittings").PivotColumns("robot_id", "part_code")
}

type Part struct {
	Code PartCode
	Name string
}

func (Part) Configure(b *ant.ModelBuilder[Part]) {
	b.Key(&Parts.Code)
	b.Column(&Parts.Code).Type("varchar(20)")
}

type Fitting struct {
	ID       string
	RobotID  *Serial
	PartCode string
	Screws   int
	Version  int64 `ant:"version"`
}

func (Fitting) Configure(b *ant.ModelBuilder[Fitting]) {
	ant.GenerateKey(b, &Fittings.ID, ids.UUID)
	b.Column(&Fittings.ID).Type("varchar(36)")
	b.Column(&Fittings.RobotID).Type("varchar(8)")
	b.Column(&Fittings.PartCode).Type("varchar(20)")
}

// Account and Tier are linked through AccountTier, whose column is narrower
// than Account's key.
type Account struct {
	ID    int64
	Name  string
	Tiers []Tier
}

func (Account) Configure(b *ant.ModelBuilder[Account]) {
	b.Key(&Accounts.ID).NotGenerated()
	b.ManyToMany(&Accounts.Tiers).Through("account_tiers")
}

type Tier struct {
	ID   int64
	Name string
}

type AccountTier struct {
	ID        int64
	AccountID int32
	TierID    int64
}

var (
	Robots   = ant.Fields[Robot]()
	Parts    = ant.Fields[Part]()
	Fittings = ant.Fields[Fitting]()
	Accounts = ant.Fields[Account]()
)

// KeyTypesDB holds the models of the tests about the types of a join row's keys.
type KeyTypesDB struct {
	ant.Context
	Robots       ant.Table[Robot]
	Parts        ant.Table[Part]
	Fittings     ant.Table[Fitting]
	Accounts     ant.Table[Account]
	Tiers        ant.Table[Tier]
	AccountTiers ant.Table[AccountTier]
}

// The join row of a model holds the keys it links, whatever their Go types. A key
// with a Value method could not be linked at all, and one too large for its
// column was cut down to the key of another row (#746).
func TestConformanceJoinRowsHoldTheKeysTheyLink(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[KeyTypesDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		// save adds related rows through a session.
		save := func(add func(*KeyTypesDB)) error {
			session := ant.Session(db)
			add(session)

			return session.SaveChanges(ctx)
		}

		t.Run("a key with a Value method", func(t *testing.T) {
			arm, leg := &Part{Code: "arm"}, &Part{Code: "leg"}
			require.NoError(t, db.Parts.Insert(ctx, arm, leg))

			for i, link := range []func(*Robot) error{
				func(r *Robot) error { return ant.Link(ctx, db, r, &Robots.Parts, arm, leg) },
				func(r *Robot) error { return ant.SyncLinks(ctx, db, r, &Robots.Parts, arm, leg) },
				func(r *Robot) error { return ant.Toggle(ctx, db, r, &Robots.Parts, arm, leg) },
				func(r *Robot) error {
					return save(func(s *KeyTypesDB) {
						robot, err := s.Robots.Include(&Robots.Parts).Find(ctx, r.ID)
						require.NoError(t, err)

						robot.Parts = []Part{*arm, *leg}

						for i := range robot.Parts {
							require.NoError(t, ant.Attach(ctx, s, &robot.Parts[i]))
						}
					})
				},
			} {
				robot := &Robot{ID: Serial{1, 2, 3, byte(i)}}
				require.NoError(t, db.Robots.Insert(ctx, robot))
				require.NoError(t, link(robot))

				fittings, err := db.Fittings.Where(ant.Eq(&Fittings.RobotID, &robot.ID)).
					OrderBy(&Fittings.PartCode).All(ctx)
				require.NoError(t, err)
				require.Len(t, fittings, 2)
				require.Equal(t, robot.ID, *fittings[0].RobotID)
				require.Equal(t, "arm", fittings[0].PartCode)
				require.Equal(t, "leg", fittings[1].PartCode)
				require.Len(t, fittings[0].ID, 36)
				require.NotEqual(t, fittings[0].ID, fittings[1].ID)

				// A row starts at the version an Insert gives it, and a save
				// moves it on.
				require.EqualValues(t, 1, fittings[0].Version)

				require.NoError(t, save(func(s *KeyTypesDB) {
					fitting, err := s.Fittings.Find(ctx, fittings[0].ID)
					require.NoError(t, err)

					fitting.Screws = 4
				}))

				fitting, err := db.Fittings.Find(ctx, fittings[0].ID)
				require.NoError(t, err)
				require.EqualValues(t, 2, fitting.Version)
				require.Equal(t, 4, fitting.Screws)

				got, err := db.Robots.Include(&Robots.Parts).Find(ctx, robot.ID)
				require.NoError(t, err)
				require.Len(t, got.Parts, 2)
			}
		})

		t.Run("a key too large for its column", func(t *testing.T) {
			tier := &Tier{Name: "vip"}
			require.NoError(t, db.Tiers.Insert(ctx, tier))

			// The low 32 bits of the first key are the second one.
			large, small := &Account{ID: 1<<32 + 7}, &Account{ID: 7}
			require.NoError(t, db.Accounts.Insert(ctx, large, small))

			require.ErrorContains(
				t,
				ant.Link(ctx, db, large, &Accounts.Tiers, tier),
				"column account_id",
			)

			require.ErrorContains(
				t,
				save(func(s *KeyTypesDB) {
					account := &Account{ID: 1<<33 + 7, Tiers: []Tier{*tier}}
					require.NoError(t, ant.Add(ctx, s, account))
				}),
				"column account_id",
			)

			linked, err := db.AccountTiers.Count(ctx)
			require.NoError(t, err)
			require.Zero(t, linked, "no other account was linked")

			require.NoError(t, ant.Link(ctx, db, small, &Accounts.Tiers, tier))
		})
	})
}
