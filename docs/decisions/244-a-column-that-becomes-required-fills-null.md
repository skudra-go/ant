---
id: 244
title: "A column that becomes NOT NULL fills NULL with its default"
area: migrations
status: active
tags: [not-null, alter-column, default, Fill, COALESCE, warning]
issues: [462]
related: [52, 183]
changed_by: []
code: [schema/script.go, schema/change.go, schema/rebuild.go, schema/dialect.go, dialect/postgres/ddl.go, dialect/mysql/ddl.go, dialect/sqlserver/ddl.go]
tests: [tests/features/migrations/null_to_required_test.go]
---

# 244. A column that becomes NOT NULL fills NULL with its default

**In short:** When a nullable column becomes required and the model gives it a default, the migration writes that default to the rows that hold NULL before it changes the column.

## Decision

Such a migration failed on any table with a NULL in the column, on all five databases, and on MySQL it stopped partway (#462). The model already says what a row with no value holds, as it does for a new column (decision 52), so `schema.Backfill` puts the default in `AlterColumn.Fill`. The file then has an `UPDATE ... WHERE column IS NULL`, and SQLite's table rebuild copies `COALESCE(column, default)`. When the type changes too, the default is of the new type, so the column changes its type first, is filled, and refuses NULL last.

With no default nothing says what to write, and the warning stays. It stays as well for a column that is unique on its own, since one value for every row breaks the constraint (decision 183).

## Consequences

- The rows that held NULL can't be told apart from those that held the default any more. `diff` lists the change as `fill NULL with ...`, and the statement is in the file to edit.
