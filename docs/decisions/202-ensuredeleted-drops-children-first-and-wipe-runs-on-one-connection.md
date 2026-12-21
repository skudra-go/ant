---
id: 202
title: "EnsureDeleted drops children first, and Wipe runs on one connection"
area: migrations
status: active
tags: [EnsureDeleted, Wipe, Runner, reset, foreign-key, FOREIGN_KEY_CHECKS, Querier]
issues: [305, 475]
related: [194, 198]
changed_by: []
code: [model_schema.go, schema/dialect.go, migrate/operate.go, dialect/mysql/runner.go, dialect/sqlite/runner.go]
tests: [tests/features/migrations/relations_test.go, tests/features/migrations/reset_test.go, tests/conformance/migrations/dialect_support_test.go]
---

# 202. EnsureDeleted drops children first, and Wipe runs on one connection

**In short:** EnsureDeleted drops each table before the tables its foreign keys point at, and the Runner's Wipe gets a querier on one connection, on which its statements then run in order.

## Decision

PostgreSQL drops a table with CASCADE, so the order EnsureDeleted dropped tables in did not matter. MySQL, SQLite and SQL Server check foreign keys while they drop, and refuse to drop a table that another still points at. EnsureDeleted now orders the tables children first. Tables whose foreign keys form a cycle have no such order, so the keys that point at a table dropped earlier are dropped first, as the database has them (#475). SQLite drops no key on its own, so there the tables are emptied first, with the check of their keys deferred until all are.

Wipe, which `migrate reset` uses, reads what is in a schema and returns the statements that remove it. MySQL's turn foreign key checks off and back on, a setting of the session: on a pool, the statements after it could run on another connection, where the checks are still on. So Wipe gets a querier that runs on one connection, and the statements it returns run in order on that connection.
