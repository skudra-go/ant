package migrate

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/schema"
)

// Baseline records versioned migrations as applied without running them, through
// version, as the baseline command does. It is how a database that had its schema
// before ant joins. Up returns ErrNotBaselined for such a database, so a program
// that starts on old and new ones alike can do:
//
//	err := migrate.Up(ctx, db, config)
//	if errors.Is(err, migrate.ErrNotBaselined) {
//		if err = migrate.Baseline(ctx, db, "0001", config); err == nil {
//			err = migrate.Up(ctx, db, config)
//		}
//	}
//
// version is the last migration whose changes the database has. Without one,
// Baseline records the only migration there is, refuses if there are more, and
// does nothing in a database that has a history already.
//
// It refuses, with ErrBadMigration, a database that lacks a table the first
// migration creates, which is one that up should run on. Where it can't tell, as
// with a Go migration, it records what it is told to. Calling it again does nothing.
func Baseline[DB any](ctx context.Context, db *DB, version string, config ...Config) error {
	e, err := newEngine(db, single(config))
	if err != nil {
		return err
	}

	return e.baseline(ctx, version, true)
}

// Drift compares the live database with what the migrations describe, as the drift
// command does, and returns nil if they match. Otherwise the error is ErrDrift, and
// its text lists every difference, so a test of the migrations is:
//
//	config := migrate.Config{FS: migrations.Files}
//	require.NoError(t, migrate.Up(ctx, db, config))
//	require.NoError(t, migrate.Check(ctx, db, config))
//	require.NoError(t, migrate.Drift(ctx, db, config))
//
// It compares with the snapshot, or with db's models if there is none. If
// migrations are pending, the error says so. Config.Ignore lists what to overlook.
func Drift[DB any](ctx context.Context, db *DB, config ...Config) error {
	e, err := newEngine(db, single(config))
	if err != nil {
		return err
	}

	target, source, err := toolFor[DB](e).expected(ctx)
	if err != nil {
		return err
	}

	found, err := e.compare(ctx, target, source)
	if err != nil {
		return err
	}

	if err := e.report(found, false); err != nil || found.count() == 0 {
		return err
	}

	text := found.String()

	if found.pending > 0 {
		text = pendingNote(found.pending) + "\n" + text
	}

	return fmt.Errorf("%w from %s: %s.\n%s", ErrDrift, source, driftNote(found.count()), text)
}

// Check fails if db's models have changes that no migration has, as the check
// command does. The error is ErrPendingChanges, and its text lists the changes. If
// the snapshot isn't the newest migration's, it is ErrStaleSnapshot. It reads the
// migration files and not the database.
func Check[DB any](ctx context.Context, db *DB, config ...Config) error {
	e, err := newEngine(db, single(config))
	if err != nil {
		return err
	}

	return toolFor[DB](e).check(ctx)
}

// toolFor returns the commands that need no database, for the context e was made
// from, with the migration support that context has.
func toolFor[DB any](e *engine) *tool {
	return &tool{
		d:          e.d,
		config:     e.config,
		source:     e.source,
		registered: e.registered,
		models: func() (*schema.Schema, error) {
			return ant.SchemaOf[DB](nil, ant.WithMigrations(e.d))
		},
	}
}

// hasBaseline returns an error if the database lacks a table that the first
// migration creates and none of those after it, as far as they are to be recorded,
// drops or renames. unrecorded are the migrations to record, and a database that
// has the first one recorded is not looked at.
//
// It is the check of unrecorded turned round, and like it says nothing where a file
// doesn't tell: a Go migration, or a database that lists no tables.
func (e *engine) hasBaseline(
	ctx context.Context,
	q schema.Querier,
	c *catalog,
	unrecorded []Migration,
) error {
	if len(unrecorded) == 0 || unrecorded[0].Version != c.versioned[0].Version ||
		unrecorded[0].run != nil {
		return nil
	}

	first := unrecorded[0]
	made := e.leaves(unrecorded)

	if len(made) == 0 {
		return nil
	}

	names, err := e.tableNames(ctx, q)
	if err != nil || names == nil {
		return err
	}

	for _, table := range made {
		table.unsure = true

		found, err := e.present(ctx, q, names, []createdTable{table})
		if err != nil {
			return err
		}

		if found == "" {
			return fmt.Errorf(
				"%w: baseline would record %s as applied, and %s, which it creates, is not in "+
					"this database. Run up instead, which creates it",
				ErrBadMigration,
				first.ID(),
				table.name,
			)
		}
	}

	return nil
}

// leaves returns the tables that the first of migrations creates and that are still
// there, under the same name, once the rest have run.
func (e *engine) leaves(migrations []Migration) []createdTable {
	made := e.creates(migrations[0].body(), true)

	for i, m := range migrations {
		if m.run != nil {
			continue
		}

		for at, statement := range e.d.Runner.Split(e.d, m.body()) {
			statement = strings.ToLower(unwrapped(statement))
			if !moves(statement) {
				continue
			}

			made = slices.DeleteFunc(made, func(t createdTable) bool {
				// A dump drops each table before it makes it.
				return (i > 0 || at > t.at) &&
					strings.Contains(statement, strings.ToLower(lastName(t.name)))
			})
		}
	}

	return made
}

// moves reports whether a statement, in lower case, may take a table away or give it
// another name or schema.
func moves(statement string) bool {
	return slices.ContainsFunc(
		[]string{"drop table", "rename", "set schema", " transfer "},
		func(words string) bool { return strings.Contains(statement, words) },
	)
}
