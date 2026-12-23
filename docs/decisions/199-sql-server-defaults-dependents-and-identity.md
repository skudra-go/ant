---
id: 199
title: "SQL Server: defaults found by column, dependents remade around ALTER COLUMN, identity changes refused"
area: migrations
status: active
tags: [sqlserver, Prepare, AlterColumn, default_constraints, dropDefault, IDENTITY, Guarded, script, sp_getapplock, MS_Description, SameExpression]
issues: [305]
related: [194, 195, 94, 144]
changed_by: [276]
code: [dialect/sqlserver/ddl.go, dialect/sqlserver/remake.go, dialect/sqlserver/runner.go, dialect/sqlserver/inspect.go, dialect/sqlserver/split.go, migrate/migration.go]
tests: [tests/features/migrations/sqlserver_test.go, dialect/sqlserver/migrations_test.go, tests/conformance/migrations/dialect_support_test.go]
---

# 199. SQL Server: defaults found by column, dependents remade around ALTER COLUMN, identity changes refused

**In short:** a default is dropped by looking up its name in `sys.default_constraints`, whatever made it; a column that changes type, nullability or collation has the indexes, keys and checks on it dropped before and made again after; adding or removing IDENTITY is refused; `script` runs each statement in a batch of its own inside one transaction.

## Decision

**Defaults.** A default in SQL Server is a constraint with a name, and a default made without one gets a name SQL Server makes up. A migration that changes a default finds it by its table and column in `sys.default_constraints` and drops it with dynamic SQL, then adds the new one with `ALTER TABLE ... ADD DEFAULT (x) FOR col`. Naming the defaults ant makes was rejected: a database made by hand, or by another tool, has system names, and its first migration would fail.

**A default on a new nullable column** reaches the rows the table holds, as `ADD ... NULL DEFAULT (x) WITH VALUES`. Without it SQL Server leaves them NULL, where the other four databases fill them, so one model would give other data there. The migration property test (#613) found it.

**A column's dependents.** SQL Server cannot change a column's type, nullability or collation while an index, key or check uses it (error 5074). `Prepare` drops them before the table's first such change and makes them again once every column has changed: foreign keys in other tables that point at the column, the table's own foreign keys, indexes, uniques, checks that mention the column, and the primary key. What the plan drops or renames itself is done once, with these.

**A renamed column's checks and filtered indexes.** SQL Server refuses `sp_rename` on a column one of them reads (errors 15336 and 5074). `Prepare` drops them before the first rename of the table and makes them again once the columns have changed, as the plan leaves them. A computed column that reads the renamed one is refused the same way, and is dropped and added again too ([decision 276](276-what-reads-a-renamed-column-is-made-again.md)).

**Identity.** SQL Server cannot add IDENTITY to a column, or take it away. Writing a copy into a new column was rejected, as it changes the column's position and every foreign key that points at it; a warning was rejected, as drift would then report the difference forever. The DDL refuses with `ErrUnsupported`, and the error says to make a new column, copy the values into it and drop the old one, by hand.

**Statements that need a variable** are written as one statement with no semicolon inside (`DECLARE @ant_sql ... EXEC sp_executesql @ant_sql`). T-SQL needs none, so Split keeps it whole and up does not mistake its BEGIN for a transaction.

**script** guards each migration with `IF NOT EXISTS (SELECT 1 FROM ant_migrations ...)` and runs each of its statements in an `EXEC` of its own, as up runs them one by one: a statement can make a view, which must be the first in its batch, and two statements can declare the same variable. They run in a transaction inside TRY ... CATCH, so a migration that fails leaves nothing and records nothing, as PostgreSQL's DO block does.

**Savepoints.** `ROLLBACK TRANSACTION <name>` rolls back to a savepoint and keeps the transaction open, so up does not count it as a file that ends its own transaction.

**The rest.** The lock is `sp_getapplock` owned by the session. Comments are the `MS_Description` property that SQL Server's tools show. A computed column is written `AS CAST((e) AS type) PERSISTED`, and the inspector takes the `CONVERT` SQL Server stores back off. `SameExpression` reads `x IN (a, b)` and the `x = b OR x = a` SQL Server stores as one, and `CURRENT_TIMESTAMP` as `getdate()`. A unique constraint allows one NULL, as SQL Server's always do.
