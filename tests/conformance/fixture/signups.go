package fixture

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// ErrEmailTaken is what Signup.BeforeInsert returns for an email in use.
var ErrEmailTaken = errors.New("email is taken")

// Signup's hooks query and write through the root context, as code that holds a
// global db does: BeforeInsert refuses an email another signup has, and
// AfterUpdate counts the edits on the row it wrote.
type Signup struct {
	ID    int64
	Email string
	Edits int64
	// Root is the context the hooks reach the table through. ant:"-" keeps it
	// out of the columns.
	Root *SignupDB `ant:"-"`
}

func (s *Signup) BeforeInsert(ctx context.Context) error {
	taken, err := s.Root.Signups.Where(ant.Eq(&Signups.Email, s.Email)).Exists(ctx)
	if err != nil {
		return err
	}

	if taken {
		return ErrEmailTaken
	}

	return nil
}

func (s *Signup) AfterUpdate(ctx context.Context) error {
	_, err := s.Root.Signups.Where(ant.Eq(&Signups.ID, s.ID)).
		Update(ctx, ant.Inc(&Signups.Edits, 1))

	return err
}

// SignupDB is a context with the signups table.
type SignupDB struct {
	ant.Context
	Signups ant.Table[Signup]
}

// Signups are the field probes of Signup.
var Signups = ant.Fields[Signup]()

// OpenSignups makes the signups table and opens SignupDB on it.
func OpenSignups(t *testing.T, target testdb.Target) *SignupDB {
	t.Helper()
	ctx := t.Context()

	_, err := target.DB.ExecContext(
		ctx,
		`CREATE TABLE signups (id `+Serials[target.Name]+`, email VARCHAR(40) NOT NULL, edits BIGINT NOT NULL)`,
	)
	require.NoError(t, err)

	t.Cleanup(func() { _, _ = target.DB.ExecContext(context.Background(), "DROP TABLE signups") })

	db, err := ant.Open[SignupDB](ctx, target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	return db
}
