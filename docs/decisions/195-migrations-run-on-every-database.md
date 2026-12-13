---
id: 195
title: "Migrations run on every database, and each says what it refuses"
area: migrations
status: active
tags: [migrations, mysql, mariadb, sqlite, sqlserver, EnsureCreated, drift, script, ErrUnsupported, Lacks]
issues: [305, 382, 184, 232]
related: [49, 50, 194, 196, 197, 198, 199]
changed_by: []
code: [dialect/mysql/migrations.go, dialect/sqlite/migrations.go, dialect/sqlserver/migrations.go, dialect/postgres/migrations.go]
tests: [tests/conformance/migrations/dialect_support_test.go, tests/features/migrations/setup_test.go, tests/features/migrations/mysql_test.go, tests/features/migrations/sqlite_test.go, tests/features/migrations/sqlserver_test.go]
---

# 195. Migrations run on every database, and each says what it refuses

**In short:** diff, up, status, drift, script, `EnsureCreated` and `SchemaOf` work on PostgreSQL, MySQL, MariaDB, SQLite and SQL Server; a feature a database does not have is refused with `ErrUnsupported` when the migration is written, never at run time.

## Decision

Until now migrations existed on PostgreSQL alone ([decision 49](049-postgresql-first.md)), and the most common request was for the others (#305). Each database now has all five parts ([decision 194](194-migration-support-is-made-of-replaceable-parts.md)), and the feature tests in `tests/features/migrations` run on every database in `ANT_TEST_DATABASES`, with a file of their own for what is particular to one (`mysql_test.go`, `sqlite_test.go`, `sqlserver_test.go`).

What a database lacks is refused when diff writes the file, with the reason:

| | PostgreSQL | MySQL | MariaDB | SQLite | SQL Server |
|---|---|---|---|---|---|
| Enums | type | `ENUM(...)` | `ENUM(...)` | text + CHECK | nvarchar + CHECK |
| Sequences | yes | no | no | no | yes |
| Partial indexes | yes | no | no | yes | yes (filtered) |
| Expression indexes | yes | yes (8.0.13) | no | yes | no |
| Comments | yes | yes | yes | ignored | MS_Description |
| Identity added to a column | yes | yes | yes | rebuild | refused |
| A file of DDL in a transaction | yes | no ([198](198-mysql-ddl-files-run-without-a-transaction.md)) | no | yes | yes |
| `script` that guards each file | yes | no | no | no | yes |

SQLite has no schemas, partitions or index methods, and only PostgreSQL and SQL Server have an index's INCLUDE columns; each is refused the same way.

SQLite has no comments, so it keeps none and drift ignores them; refusing would make every model with a comment unusable on SQLite. MariaDB's sequences are left out: they are tables, which MariaDB's own `information_schema` reports as tables, and no user asked.

`script` needs an `IF` outside a routine to run each migration only once. MySQL, MariaDB and SQLite have none, so there it says to run `migrate up`, or to use `script --plain`.
