---
id: 198
title: "On MySQL and MariaDB a file that changes a table runs without a transaction"
area: migrations
status: active
tags: [mysql, mariadb, ImplicitCommit, no-transaction, repair, GET_LOCK, FOREIGN_KEY_CHECKS, script, Guarded, DeferForeignKeys]
issues: [305]
related: [194, 195, 162]
changed_by: []
code: [dialect/mysql/split.go, dialect/mysql/runner.go, dialect/mysql/ddl.go, dialect/mysql/inspect.go, migrate/engine.go, migrate/generate.go]
tests: [tests/features/migrations/mysql_test.go, dialect/mysql/migrations_test.go, tests/conformance/migrations/dialect_support_test.go]
---

# 198. On MySQL and MariaDB a file that changes a table runs without a transaction

**In short:** MySQL commits around each statement that changes a table, so diff writes such a file with `-- ant:no-transaction` and a comment that says so; up runs it statement by statement, and a failure partway is recorded and names the statement, for someone to finish by hand and `repair`.

## Decision

MySQL and MariaDB commit the open transaction before and after CREATE, ALTER, DROP, RENAME and TRUNCATE. A transaction around a migration would look atomic and not be: a failure on the third statement would leave the first two, and the history would say nothing ran.

So the Runner's `ImplicitCommit` reports such a statement, and up runs a file that has one without a transaction. diff writes it with `-- ant:no-transaction` and a comment that explains it, so that the file says what it does. A file that only changes rows keeps its transaction. A failure partway is recorded as failed, names the statement and its line ([decision 162](162-a-failed-migration-names-its-statement.md)), and up refuses to go on until someone has finished the file by hand and run `repair`.

Splitting DDL into one file per statement was rejected: a migration is what the developer asked for in one diff, and splitting it would make the history unreadable for every database to help one.

**The lock** is `GET_LOCK`, which lasts as long as the connection that took it. A name longer than its 64 characters is shortened with a hash.

**No deferred foreign keys.** `FOREIGN_KEY_CHECKS = 0` does not check the rows when it is turned back on, so `DeferForeignKeys` returns `ErrUnsupported`. Wipe does turn the checks off, on the one connection it runs on, and puts back the value it found.

**No guarded script.** MySQL has no IF outside a routine, so `script` says to run `migrate up`, or to use `script --plain`.

**What the inspector settles.** MySQL names every primary key PRIMARY, so it is reported as the name ant gives it. A unique index on plain ascending columns is reported as a unique constraint, which is what MySQL made from one. The index MySQL makes for a foreign key, with its name and columns, is hidden. MariaDB's json is longtext with a check named after the column, so it is reported as json without the check. MySQL escapes quotes in stored expressions and MariaDB does not, so both are read back alike. RESTRICT and NO ACTION are the same on both.

**MariaDB's generated columns** take no NULL or NOT NULL, so none is written, and Canonical makes them nullable.
