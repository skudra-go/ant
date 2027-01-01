package model_definition

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Guest has hooks ant would never call: each has a hook's name and not its
// signature.
type Guest struct{ ID int64 }

func (*Guest) BeforeInsert() error                           { return nil }
func (*Guest) AfterInsert(context.Context)                   {}
func (*Guest) BeforeUpdate(context.Context) (bool, error)    { return false, nil }
func (Guest) AfterUpdate()                                   {}
func (*Guest) BeforeDelete(context.Context, int) error       { return nil }
func (Guest) AfterDelete(int) error                          { return nil }
func (*Guest) AfterLoad() error                              { return nil }
func (*Guest) AfterInclude(context.Context, ...string) error { return nil }

// GuestStay reaches Guest through a relation only.
type GuestStay struct {
	ID      int64
	GuestID int64
	Guest   *Guest
}

// GuestDB holds the stays.
type GuestDB struct {
	ant.Context
	Stays ant.Table[GuestStay]
}

// otherORM stands for the handle another library passes to its hooks, as *gorm.DB.
type otherORM struct{}

// Regular has every hook as ant calls it.
type Regular struct{ ID int64 }

func (Regular) Validate(context.Context) error      { return nil }
func (*Regular) BeforeInsert(context.Context) error { return nil }
func (*Regular) AfterInsert(context.Context) error  { return nil }
func (*Regular) BeforeUpdate(context.Context) error { return nil }
func (*Regular) AfterUpdate(context.Context) error  { return nil }
func (*Regular) BeforeDelete(context.Context) error { return nil }
func (Regular) AfterDelete(context.Context) error   { return nil }
func (*Regular) AfterLoad(context.Context) error    { return nil }
func (*Regular) AfterInclude(context.Context) error { return nil }

// Audited gives the hook to the models that embed it.
type Audited struct{}

func (*Audited) BeforeInsert(context.Context) error { return nil }

// Mixed gets one hook from Audited, has one for another library, and a Validate
// that its own code calls.
type Mixed struct {
	Audited

	ID int64
}

func (*Mixed) BeforeUpdate(*otherORM) error              { return nil }
func (*Mixed) AfterLoad(context.Context, otherORM) error { return nil }
func (*Mixed) Validate() error                           { return errors.New("not ant's to call") }

// A method with a hook's name and another signature would never run, so opening the
// database says how to declare it.
func TestHookWithAnotherSignature(t *testing.T) {
	_, _, err := ant.TableOf[Guest]()

	for _, hook := range []string{
		"BeforeInsert",
		"AfterInsert",
		"BeforeUpdate",
		"AfterUpdate",
		"BeforeDelete",
		"AfterDelete",
		"AfterLoad",
		"AfterInclude",
	} {
		require.ErrorContains(
			t,
			err,
			"ant: Guest."+hook+" is never called: declare it as func (*Guest) "+
				hook+"(ctx context.Context) error",
		)
	}

	t.Run("a model that only a relation reaches", func(t *testing.T) {
		fixture.Each(t, func(t *testing.T, target fixture.Target) {
			_, err := ant.Open[GuestDB](t.Context(), target.Dialect, target.DSN)
			require.ErrorContains(t, err, "Guest.BeforeInsert is never called")
		})
	})
}

// Hooks as ant calls them are fine, embedded or not, and so are methods that are
// not ant's: another library's hooks, and a Validate of the application's own.
func TestMethodsThatAreNotHooks(t *testing.T) {
	_, _, err := ant.TableOf[Regular]()
	require.NoError(t, err)

	_, _, err = ant.TableOf[Mixed]()
	require.NoError(t, err)
}

// Misnamed has a hook ant would never call, as Guest does.
type Misnamed struct{}

func (Misnamed) BeforeInsert() error { return nil }

// Twofold embeds two structs with a BeforeInsert. Go promotes neither, and ant runs each.
type Twofold struct {
	ID int64
	Audited
	Misnamed
}

// Where the hooks of several embedded structs run, each is checked.
func TestEmbeddedHookWithAnotherSignature(t *testing.T) {
	_, _, err := ant.TableOf[Twofold]()
	require.ErrorContains(
		t,
		err,
		"Misnamed.BeforeInsert is never called: declare it as func (*Misnamed) BeforeInsert(ctx context.Context) error",
	)
}
