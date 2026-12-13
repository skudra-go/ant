---
id: 210
title: "A violation names its constraint, or its columns where the database gives no name"
area: tooling
status: active
tags: [ConstraintName, ConstraintColumns, IsUniqueViolation, errors, RegisterViolations, dialect]
issues: [302]
related: [45, 180, 206]
changed_by: []
code: [errors_kind.go, dialect/syntax.go, dialect/postgres/violation.go, dialect/mysql/mysql.go, dialect/sqlite/sqlite.go, dialect/sqlserver/sqlserver.go, internal/errs/errs.go]
tests: [tests/conformance/developer_tooling/constraint_test.go, dialect/postgres/violation_test.go, dialect/mysql/mysql_test.go, dialect/sqlite/sqlite_test.go, dialect/sqlserver/sqlserver_test.go]
---

# 210. A violation names its constraint, or its columns where the database gives no name

**In short:** `ant.ConstraintName(err)` returns the name of the constraint or unique index a write broke, and `ant.ConstraintColumns(err)` the columns where the database lists them instead. Each dialect reads its driver through `dialect.RegisterViolations`, beside `RegisterErrors`.

## Decision

`IsUniqueViolation` could not say which unique key a write hit, so "email already taken" needed driver code that differs per database (#302). The databases give different things, and the API says so rather than inventing what one of them lacks:

| | name | columns |
|---|---|---|
| PostgreSQL | `PgError.ConstraintName` | `PgError.ColumnName` (NOT NULL) |
| MySQL, MariaDB | from the message: `for key '...'` (the last one, after the quoted value; MySQL's `table.` prefix dropped), `` CONSTRAINT `...` ``, `constraint '...'` | NOT NULL: `Column '...'` |
| SQL Server | from the message: `constraint '...'`, `unique index '...'`, `constraint "..."` | NOT NULL: `into column '...'` |
| SQLite | named CHECK, unique index on an expression | unique and primary key columns, NOT NULL column |

- Two functions with one answer each, not a struct: the common case is one comparison, `ant.ConstraintName(err) == "users_email_key"`.
- MySQL, MariaDB and SQL Server give the name only in the message. Each is read after a fixed phrase that comes with the error number, and never includes the value the message quotes: MySQL's value comes before the last `for key`, SQL Server's after the name. The phrases are the servers' English ones: on a SQL Server or MySQL whose messages are set to another language, the name and the columns are empty rather than wrong. SQLite names a unique index on an expression (`index 'users_lower_email'`) in place of its columns, and that is read as the name.
- SQLite never names a unique or foreign key constraint. Looking the name up from the columns would need a query (`PRAGMA index_list`), which a classifier must not run, or the models of the context, which a free function of an error does not have. `ConstraintColumns` gives the columns instead; a foreign key on SQLite has neither.
- PostgreSQL's fields are read by reflection, as `Explain` reads pgx, so the dialect still imports no driver.

## Rejected alternatives

- `Constraint(err) (name string, columns []string)` (the contributor's proposal on #302): one call answers two questions, and most callers need only the name.
- Resolving SQLite's columns to the model's index name: it needs the context, and would name the model's index even where a migration named it differently.
