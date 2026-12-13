---
id: 197
title: "SQLite rebuilds a table for what ALTER TABLE cannot change"
area: migrations
status: active
tags: [sqlite, RebuildTable, defer-foreign-keys, DeferForeignKeys, foreign_key_check, legacy_alter_table, Lock, lease, constraint-names, drift]
issues: [305]
related: [194, 195, 94]
changed_by: []
code: [dialect/sqlite/ddl.go, dialect/sqlite/runner.go, dialect/sqlite/inspect.go, dialect/sqlite/parse.go, migrate/engine.go, schema/change.go]
tests: [tests/features/migrations/sqlite_test.go, dialect/sqlite/migrations_test.go, tests/conformance/migrations/dialect_support_test.go]
---

# 197. SQLite rebuilds a table for what ALTER TABLE cannot change

**In short:** a change SQLite's ALTER TABLE cannot make (a type, a nullability, a default, a key, a check) rebuilds the table the way SQLite's documentation gives, in a file that turns foreign keys off around its transaction and checks every row before it commits; the migration lock is a lease row; constraints are compared by what they say, not by name.

## Decision

**What runs in place.** ALTER TABLE adds a column that is nullable or has a literal default, drops a column nothing else names, and renames tables and columns. Indexes are made and dropped on their own. Everything else rebuilds.

**The rebuild** follows <https://www.sqlite.org/lang_altertable.html#otheralter>. It creates `ant_new_<table>` from the new definition, copies the rows with `INSERT ... SELECT` (`RebuildTable.Copied` names which columns come from where), carries the AUTOINCREMENT counter over in `sqlite_sequence`, drops the old table, renames the new one with `legacy_alter_table` on, so that views and triggers that name it are not rewritten against the temporary name, and makes its indexes again. The generated file says why in a comment with that link: a type change that writes forty lines surprises anyone who has not seen it.

**Foreign keys.** Dropping a table that others point at would cascade, or fail, while foreign keys are on, and `PRAGMA foreign_keys` does nothing inside a transaction. A file that rebuilds gets `-- ant:defer-foreign-keys`. up turns the keys off on its connection before BEGIN, runs `PRAGMA foreign_key_check` before COMMIT and fails the file if any row breaks a key, and turns them back on after, whatever happened. `PRAGMA defer_foreign_keys` was rejected: ON DELETE CASCADE still fires under it.

**The lock.** SQLite has no advisory lock that outlives a statement, so the lock is a row in `ant_migration_lock` with a lease of 60 seconds, renewed every 10 on the migrator's own connection. A renewal made while a file's transaction is open commits with it. A heartbeat on another connection was rejected: the writer's transaction blocks it, and the lease could lapse at the commit. The inspector and Wipe leave the table out.

**Constraint names.** SQLite cannot rename a constraint, and a rebuild only to rename one was rejected. Drift compares SQLite's checks, uniques and foreign keys by what they say, and a check ant names is `<table>_check1`, `<table>_check2`, and so on.

**Identity** is SQLite's INTEGER PRIMARY KEY AUTOINCREMENT, so it needs the whole key to be one integer column, written inline.

**Comments** are not kept ([decision 195](195-migrations-run-on-every-database.md)).
