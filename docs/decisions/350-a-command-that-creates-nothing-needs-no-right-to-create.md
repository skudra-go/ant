---
id: 350
title: "A command that creates nothing needs no right to create"
area: migrations
status: active
tags: [HistorySchema, HistoryTable, privileges, SchemaFinder, baseline, repair]
issues: []
related: [261]
changed_by: []
code: [migrate/history.go, migrate/operate.go, schema/dialect.go, dialect/postgres/session.go, dialect/mysql/runner.go, dialect/sqlserver/runner.go]
tests: [tests/conformance/migrations/rights_test.go]
---

# 350. A command that creates nothing needs no right to create

**In short:** `up` looks for the history's schema and table before it creates them. `baseline` makes the table only when it has something to record, and `repair` never does.

## Decision

A database checks the right to create before it looks whether the thing is there. PostgreSQL answers `CREATE SCHEMA IF NOT EXISTS` with "permission denied for database" for a schema that exists and that the user owns, and MySQL and MariaDB do the same for a table. So with `Config.HistorySchema`, every `up` needed a right that only the first one used, and a first deploy into an empty schema that an administrator made was refused too.

- The schema is looked up first, through `schema.SchemaFinder`, an optional interface of a `Runner`, so that a dialect of someone else's still compiles. Without it `up` sends `IF NOT EXISTS` as before.
- The table is looked for with a query that returns no rows. The runner's `IsMissingTable` tells a missing one from any other failure.
- `status` reads a missing history schema as an empty history on MySQL too, which has another error for it (1049).

Generated migrations and `migrate script` keep `CREATE SCHEMA IF NOT EXISTS`. They are plain SQL files, which their developer owns.
