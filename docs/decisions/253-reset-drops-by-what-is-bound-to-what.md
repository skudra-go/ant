---
id: 253
title: "Reset drops by what is bound to what, across every schema at once"
area: migrations
status: active
tags: [reset, Wipe, Runner, schemabinding, foreign-key, FOREIGN_KEY_CHECKS, synonym, temporal]
issues: []
related: [194, 202]
changed_by: []
code: [dialect/sqlserver/runner.go, dialect/mysql/runner.go]
tests: [tests/conformance/migrations/wipe_test.go]
---

# 253. Reset drops by what is bound to what, across every schema at once

**In short:** `migrate reset` removes a database that holds functions used by tables, views bound to views, and keys between schemas, on every database that has them.

## Decision

PostgreSQL drops a schema with CASCADE, so what uses what does not matter there. SQL Server has no such thing, and its `Wipe` dropped all views, then all routines, then all tables, a schema at a time. It stopped halfway, with the objects before it gone, on a table whose default, check or computed column calls a function, on a view that another is bound to, and on a foreign key between two of the schemas, which it found from both and dropped twice. So did a model that names the default schema, as `Schema("dbo")`, as everything in it was listed twice.

- **SQL Server** reads all the schemas first and drops each object once: foreign keys, and checks and defaults that call a function or use a sequence, before anything else, then views, routines and tables with those bound to an object before it. Constraints go by themselves since their function can read the very table they are on. System versioning is turned off first, as a table that has it cannot be dropped, and synonyms go too.
- **MySQL and MariaDB** keep foreign key checks off for the whole of it, not only for the connection's own database, as a key can point from one schema into another. The connection's own database is emptied, never dropped, when a model names it: a connection whose database is dropped has none after that, and `reset` then failed with "No database selected".

## Consequences

- A computed column of a schema that is not being reset still stops one whose function it calls, and the error names both. Dropping a column of a table outside the reset is not `reset`'s to do.
