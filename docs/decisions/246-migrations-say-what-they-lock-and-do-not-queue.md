---
id: 246
title: "Migrations say what they lock, and give up on a lock after 5 seconds"
area: migrations
status: active
tags: [lock_timeout, lock-timeout, ANT_LOCK_TIMEOUT, LockTimeout, LockWarner, NOT VALID, Concurrently, warning]
issues: [184]
related: [56, 245]
changed_by: []
code: [migrate/locks.go, migrate/engine.go, migrate/config.go, schema/dialect.go, dialect/postgres/locks.go, dialect/mysql/runner.go, dialect/sqlserver/runner.go]
tests: [tests/features/migrations/lock_timeout_test.go, dialect/postgres/locks_test.go]
---

# 246. Migrations say what they lock, and give up on a lock after 5 seconds

**In short:** On PostgreSQL, `diff` warns about changes that keep a table locked while they read or write all of it. `up` waits at most 5 seconds for a lock in a transaction, and `--lock-timeout` changes that.

## Decision

**The timeout.** A change that waits behind one long transaction makes every later query of the table wait behind it, plain reads too (#184). `up` now limits the wait to 5 seconds. The error says how long it waited, and that `--lock-timeout`, `ANT_LOCK_TIMEOUT` or `Config.LockTimeout` changes it, with 0 for no limit.

The default applies to a migration in a transaction, which on PostgreSQL and SQL Server is most of them. It rolls back whole, so running `up` again is all it takes. A migration outside one would be left partway for a person to finish, so it has only a limit that was asked for. That covers every file that changes a table on MySQL and MariaDB, and `CREATE INDEX CONCURRENTLY`, which waits for old transactions without making others wait. SQLite has `busy_timeout` in its DSN.

On PostgreSQL the limit is set with `SET LOCAL` in a transaction, so it can't reach another session through a pooler. Elsewhere it is the session's, and is taken off after each migration, since `up` can run on a connection of the application's pool.

**The warnings.** A plain index, a unique constraint, a check, a foreign key and a type change that rewrites the table each say what waits while they run, and what to do on a large table: `Concurrently()`, or `NOT VALID` and then `VALIDATE CONSTRAINT`. A type change that keeps the stored values, as a longer `varchar`, has no such warning. They come from the dialect, through the optional `schema.LockWarner`, as the locks are the database's own. Only PostgreSQL has them so far.

## Consequences

- A migration that used to wait more than 5 seconds for a lock and then succeed now fails. Run it again, or raise the limit.
- A `DDL` or `Runner` that wraps a dialect's own by embedding the interface hides the optional methods, so it gives no lock warnings and sets no timeout until it passes them on.
