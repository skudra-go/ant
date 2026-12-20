---
id: 248
title: "An enum that loses a value, or changes its order, is made again"
area: migrations
status: active
tags: [enum, RebuildEnum, CREATE TYPE, ALTER TYPE, drift, diff]
issues: [466]
related: [51, 245]
changed_by: []
code: [schema/diff.go, schema/change.go, dialect/postgres/ddl.go]
tests: [tests/features/migrations/enum_rebuild_test.go, schema/diff_test.go]
---

# 248. An enum that loses a value, or changes its order, is made again

**In short:** On PostgreSQL, `diff` writes the rebuild of an enum's type when the models remove a value or sort the values another way.

## Decision

PostgreSQL can add and rename an enum's values, and neither remove nor move one. `diff` wrote a file with only a warning, which `up` refused as it had no statements, and deleting it left the snapshot out of step (#466). The plan now has a `RebuildEnum`: the type is renamed, made again under its own name, its columns are moved over through text, and the old type is dropped, all in the migration's transaction.

A check or a partial index on such a column compares it with values of the old type, so it is dropped before and made again after, as are foreign keys on the column and generated columns that read it. Plain indexes PostgreSQL rebuilds itself. New values need no `ADD VALUE` then, so nothing in the file waits for a commit.

Keeping the warning was the other choice, as a rebuild locks and rewrites each table. The file says both, and a person reads it before it runs.

## Consequences

- A row that still holds a removed value stops the migration, which rolls back. The warning says to give such rows another value first.
- A view, a function, or a table ant does not manage that uses the type stops it as well.
- `RemoveEnumValue` and `ReorderEnum` stay in `schema`, and `Diff` makes neither.
