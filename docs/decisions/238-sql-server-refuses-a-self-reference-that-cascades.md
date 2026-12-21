---
id: 238
title: "A self-reference that cascades is refused for SQL Server"
area: migrations
status: active
tags: [sqlserver, foreign-key, Cascade, SetNull, ErrBadSchema, many-to-many]
issues: [465]
related: [199]
changed_by: []
code: [model_schema.go]
tests: [tests/features/migrations/relations_test.go]
---

# 238. A self-reference that cascades is refused for SQL Server

**In short:** for SQL Server, a key from a table to itself with `Cascade` or `SetNull` is `ErrBadSchema` when the schema is built, and so is a many-to-many relation between a table and itself whose join table ant makes.

## Decision

SQL Server fails `CREATE TABLE` with error 1785 for such a key. It said so only when the migration ran. The models show it, so `diff` says it first, with the column's name.

ant does not write `NO ACTION` in its place. The model asks for children to go with their parent, and they would stay, or the delete would fail, only on that database and with nothing to say why.

The join table's keys are ant's own to choose, but one of the two would still have to stop a delete. A join table that is a model says which.

## Consequences

- Longer cycles and two cascading paths to one table still fail on the server.
