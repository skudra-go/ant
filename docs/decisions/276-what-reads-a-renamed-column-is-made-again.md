---
id: 276
title: "What reads a renamed column is made again around the rename on MySQL and SQL Server"
area: migrations
status: active
tags: [mysql, sqlserver, rename, --rename, RenameColumn, generated column, computed column, check, expression index, default, Prepare, "3959", "3108", "3837", "3766", "1846", "15336", "4928", "5074"]
issues: [644]
related: [55, 198, 199]
changed_by: []
code: [dialect/mysql/rename.go, dialect/sqlserver/remake.go, internal/planned/planned.go, schema/diff.go, schema/schematest/dependents.go]
tests: [schema/schematest/dependents.go, tests/conformance/migrations/dialect_support_test.go, tests/features/migrations/mysql_test.go, internal/planned/planned_test.go, dialect/mysql/migrations_test.go, dialect/sqlserver/migrations_test.go]
---

# 276. What reads a renamed column is made again around the rename on MySQL and SQL Server

**In short:** MySQL renames a column in one `ALTER TABLE` with the checks, generated columns, expression indexes and defaults that read it, or in three when a foreign key is on the column. SQL Server drops them before the rename and adds them again once the columns have changed, computed columns included.

## Decision

PostgreSQL, MariaDB and SQLite follow a rename through every expression that reads the column. MySQL and SQL Server refuse the rename while one does, and only once the migration runs. On MySQL that left the statements before it applied.

**MySQL** refuses for a check (error 3959), a generated column (3108), an index on an expression (3837) and another column's default (3766), unless the same `ALTER TABLE` drops or rewrites it. So a table's renames and everything that reads them go into one statement, which runs whole or not at all, though nothing else of a migration does there. A generated column is written again in place, so it keeps its indexes, its keys and its position. It is written `STORED`, as ant always writes one. Where someone made it `VIRTUAL` by hand, MySQL refuses the whole statement (error 3106), and the file needs that word changed.

A statement that adds a check or computes a column copies the table, and MySQL renames a column that a foreign key is on, or points at, only in place (error 1846). Then there are three statements: what reads the column goes, with a generated column made a plain one that keeps its values; the rename; and it all comes back. Always writing three was rejected, as it gives up the single statement where most renames can have it.

Both ways hold writes back while MySQL goes through the whole table, and the file warns about it. Adding the check `NOT ENFORCED` in place and enforcing it later was rejected: enforcing copies the table too.

**SQL Server** has transactions, so the order is all that matters. It changes nothing about a computed column, not even its name (error 4928), so one that is renamed, that reads a renamed column, or that reads one whose type, nullability or collation changes (error 5074), is dropped and added again, with the indexes, keys and checks on it and the foreign keys that point at it. This replaces what [decision 199](199-sql-server-defaults-dependents-and-identity.md) left to the author of the file. The column moves to the end of the table, as it already did for a new expression.

**What the plan changes itself** is not done twice. A check or an index that the plan drops or renames goes with the rename, and comes back once, as the models have it. A generated column that becomes a plain one does so before the rename, so its values stay.

**The text is the models'**, not the old one with the name replaced: `date(created)` is a function call however a column called `date` is renamed. An expression that seems to read a column and doesn't costs a check made again.

The diff also reads a renamed column in a default, as it did in checks and generated columns, so a default that only follows the rename is no change of its own.

Refusing such a rename in `diff`, with the statements to write by hand, was rejected: the order is known, and getting it wrong loses the data the rename was meant to keep.
