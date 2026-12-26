---
id: 295
title: "A rebuild on SQLite stops at a value its column's new type cannot hold"
area: migrations
status: active
tags: [sqlite, RebuildTable, AlterColumn, type-affinity, ant_values_guard, CAST]
issues: [719]
related: [197, 235]
changed_by: []
code: [dialect/sqlite/ddl.go]
tests: [tests/features/migrations/sqlite_retype_test.go]
---

# 295. A rebuild on SQLite stops at a value its column's new type cannot hold

**In short:** when a migration changes a column's type on SQLite, `up` fails and rolls back if a row holds a value that can't be read as the new type, and the error names the column.

## Decision

SQLite keeps a value that doesn't convert as it is: `'abc'` stays text in an integer column. The rebuild copied such rows, `up` and `drift` reported success, and every later read of the row failed (#719). Other databases refuse the value or round it.

After the copy and before the old table is dropped, the file puts the first such value into a temporary table whose check refuses any row, as the guard for triggers does. The check's name is the message. It covers integer, real, boolean and date columns, and only the columns whose type changes.

It refuses only what no Go type for that column reads. A date in a form of its own passes if it starts as a date does, since some drivers wrote them so.

To go on, convert the values before the rebuild, or in the `INSERT ... SELECT` of the file, as `round("price")`.

## Alternatives

- **Converting with `CAST`.** `CAST('abc' AS integer)` is 0. A migration that turns bad data into zeros loses it with no trace.
- **A warning only.** The file had one, and it can't know the data.
