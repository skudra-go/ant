---
id: 312
title: "A type change on PostgreSQL rebuilds the checks and predicates that compare the column"
area: migrations
status: active
tags: [postgres, AlterColumn, check, partial index, uuid, enum, "42883", diff]
issues: [781]
related: [78, 94, 248]
changed_by: []
code: [schema/diff.go]
tests: [schema/diff_test.go, tests/features/migrations/uuid_recast_test.go, tests/features/migrations/enum_recast_test.go]
---

# 312. A type change on PostgreSQL rebuilds the checks and predicates that compare the column

**In short:** when a column gets another type on PostgreSQL, `diff` drops the checks, partial indexes and expression indexes that name it before the change and makes them again after, unless the new type is only a wider or a shorter form of the old one.

## Decision

PostgreSQL stores a check or a predicate with the types it had when it was made: `ref <> '...'` on a text column is kept as `ref <> '...'::text`. When the column became a `uuid`, `up` failed with `operator does not exist: uuid <> text` (#781). The plan already took such expressions out of the way for a column that becomes an enum or stops being one, and now does so for every type change but these, which leave the stored expression as a new table would have it:

- another length, precision or scale of the same type;
- between `text` and `varchar`;
- a number to a wider number, in the order `smallint`, `integer`, `bigint`, `numeric`, `real`, `double precision`.

The list is short because it was measured, on PostgreSQL 17, by changing a column under a check and a partial index and comparing what the server then stores with a table made with the new type. Some changes fail (`timestamp` to `timestamptz`, `json` to `jsonb`, `integer[]` to `bigint[]`). Others run and leave another expression than the models': `text` to `citext` kept comparing as `text`, with case.

Rebuilding for every type change was rejected. It would check every row again for nothing, and a partial index with `Concurrently()` takes the file out of its transaction, which `integer` to `bigint` does not need.

The rule reads `Schema.Dialect`, so the other databases' plans stay as they were: they compare values without fixed types, and SQL Server and SQLite already make again what is in the way. A new method on a part of `schema.Dialect` was rejected, as `Diff` takes no dialect and a project's own parts would stop compiling.
