package fixture

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Emp has everything a write keeps up: a version, UpdatedAt and a soft delete.
type Emp struct {
	ID        int64
	Name      string
	Version   int64 `ant:"version"`
	UpdatedAt time.Time
	DeletedAt ant.DeletedAt
}

func (Emp) Configure(b *ant.ModelBuilder[Emp]) { b.Table("conf_emps") }

// Emps are the field probes of Emp.
var Emps = ant.Fields[Emp]()

// EmpDB is a context with the conf_emps table.
type EmpDB struct {
	ant.Context
	Emps ant.Table[Emp]
}

// OpenEmps makes conf_emps and opens EmpDB on it, with a clock that reads now and
// any further options.
func OpenEmps(
	t *testing.T,
	target testdb.Target,
	now *time.Time,
	options ...ant.Option,
) *EmpDB {
	t.Helper()

	ctx := t.Context()
	_, err := target.DB.ExecContext(ctx, fmt.Sprintf(
		`CREATE TABLE conf_emps (
		id BIGINT PRIMARY KEY,
		name VARCHAR(20) NOT NULL,
		version BIGINT NOT NULL,
		updated_at %[1]s NOT NULL,
		deleted_at %[1]s NULL)`,
		Timestamps[target.Name],
	))
	require.NoError(t, err)

	t.Cleanup(func() {
		_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE conf_emps")
	})

	db, err := ant.Open[EmpDB](
		ctx,
		target.Dialect,
		target.DSN,
		append(
			options,
			ant.WithTracking(true),
			ant.WithNow(func() time.Time { return *now }),
		)...,
	)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	return db
}
