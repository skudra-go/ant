---
id: 265
title: "Changed rows of one model share an UPDATE"
area: tracking
status: amended
tags: [SaveChanges, UpdateMany, batch, UPDATE FROM, VALUES, UpdateFrom, unique, ConcurrencyError, postgres, sqlite]
issues: [529, 630]
related: [107, 252]
changed_by: [279, 289]
code: [track_unit.go, write_upsert.go, dialect/render.go, dialect/syntax.go]
tests: [tests/features/change_tracking/batched_updates_test.go, tests/features/change_tracking/batched_updates_trigger_test.go, tests/features/writing/update_many_shared_test.go, write_upsert_internal_test.go, dialect/rows_test.go]
---

# 265. Changed rows of one model share an UPDATE

**In short:** on PostgreSQL and SQLite, `SaveChanges` writes up to 200 rows whose same columns changed as `UPDATE ... FROM (VALUES ...)`, and `UpdateMany` the rows it is given; a row that needs a check, a hook or a read of its own is still written alone.

> **Amended.** For a table without a schema that shares its name with a built-in type, the first row of the list selects each column from the table instead of casting to its row type: decision 279. A save whose shared `UPDATE` missed a row is run again with each row alone, rather than looking for the first one missing: decision 289.

## Decision

A save of 500 changed rows made 500 round trips (#529). Rows next to each other in the save, of one model and with the same changed columns, now share a statement that joins the table to their new values by key. If it wrote fewer rows than it was given, the save looks for the first one missing and fails with the same `ConcurrencyError` as before.

**Written alone:** a row of a model with a version or a token, with update hooks or `Validate`, or with columns the database fills on every write; one whose foreign key a relation sets; and any row in a save without a transaction, where the rows before a failure stay.

**A unique column among the changed ones** also keeps rows apart. PostgreSQL checks a unique index row by row, in an order it picks, so a save that moves rows one by one into the place the last one left would fail at random. Only uniqueness the models declare is known. A database with a unique index they do not mention can refuse such a save: declare the index.

**A trigger that writes to another row.** PostgreSQL refuses the statement (SQLSTATE 27000) when a `BEFORE UPDATE` trigger, run for one row, writes to another that the statement has yet to reach, as one that lets a single row be the default does (#630). The save is then undone, as any failed one is, and run once more with each row in a statement of its own. Hooks run again, as they do on a retry; interceptors' `SavingChanges` and the events are told once. A savepoint around every shared statement would have undone less, but costs each save two round trips. Asking the catalog for triggers first costs one, and most that it finds, as those that set `updated_at`, are harmless.

**`UpdateMany`** wrote one statement a row until it got the same one: 1,000 rows took 746 ms on a local PostgreSQL and take 12 ms. It needs no check of a version, which it only moves on, and runs no update hooks, so fewer rows go alone: those of a call that names a unique column, and those of one without a transaction. Its entities are the caller's, though, and two of them can be one row, where the last has to win. A shared `UPDATE` would keep either, so it ends before a key it has already. Keys are compared without case, spaces and punctuation, since a `citext`, a `uuid` or a padded column takes such texts for one, and a key of another kind than an integer, a text or an array of bytes, or one with characters beyond ASCII, goes alone. A trigger's refusal is met as in a save.

**Types.** PostgreSQL reads a bound value in a `VALUES` list as text. Casting each to the type ant would give the column was rejected, since the database may have another. The first row of the list is instead `(NULL::"table")."column"` for each column, so the values after it take the column's real type, and the key of that row is NULL and matches nothing.

**MySQL, MariaDB and SQL Server** still write one statement a row. MySQL's form joins a derived table whose text has the connection's collation, which it refuses to compare with a key of another, and none of the three has a type for the values to take from the table.
