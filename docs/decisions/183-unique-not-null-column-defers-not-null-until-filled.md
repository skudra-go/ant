---
id: 183
title: "A new unique NOT NULL column is added NULL and filled before NOT NULL"
area: migrations
status: active
tags: [unique, not-null, backfill, zero-value, SET NOT NULL, add-column]
issues: [304]
related: [52, 131]
changed_by: []
code: [schema/change.go, schema/script.go, dialect/postgres/ddl.go, dialect/mysql/ddl.go, dialect/sqlserver/ddl.go, dialect/sqlite/ddl.go]
tests: [tests/features/migrations/unique_not_null_test.go, schema/script_not_null_test.go]
---
# 183. A new unique NOT NULL column is added NULL and filled before NOT NULL

**In short:** A new single-column `UNIQUE` `NOT NULL` column on a table with rows no longer gets the dialect zero value as a blanket `DEFAULT`: every existing row would receive the same zero (the empty string for text), and the unique constraint then fails with SQLSTATE 23505 on the duplicate the default itself wrote (#304). It follows the shape decision 131 gave a required foreign-key column: the column is added nullable, the generated file warns that the caller must fill distinct values between the two statements, and only then is `SET NOT NULL` emitted; the unique constraint is a later change and is added after that.

## Decision

`schema.Backfill` detects a newly added `NOT NULL` column that is the sole column of a unique constraint or unique index the same plan adds (`uniqueSingleColumn`). Instead of assigning `AddColumn.Backfill` the dialect zero value, it sets `AddColumn.DeferNotNull`; each DDL renderer then gives the column the same nullable-then-NOT-NULL shape it already gives `AddColumn.References`:

- PostgreSQL emits `ADD COLUMN` with the column forced nullable followed by `ALTER COLUMN ... SET NOT NULL`.
- MySQL and MariaDB emit `ADD COLUMN` nullable followed by `MODIFY COLUMN ... NOT NULL`.
- SQL Server emits `ADD` nullable followed by `ALTER COLUMN ... NOT NULL`.
- SQLite cannot alter a column to `NOT NULL`, so its rebuild emits the nullable `ADD COLUMN` in place first; the caller's fill `UPDATE` runs at that point; the rebuild then copies the filled column into the final table whose `CREATE TABLE` has the `NOT NULL` column and unique constraint (the `RebuildTable.From` is adjusted to include the added nullable column, so `Copied` selects it).

`AddColumn.Warning` explains that the fill values must be distinct and shows the `UPDATE ... SET <col> = ...` step. Plan ordering already places `addColumns` before `addRest` (which carries `AddUnique` and unique `CreateIndex`), so the constraint is created after the NOT NULL step.

The generated file is plain SQL the caller edits, as in decision 131: with no fill, `up` fails on a non-empty table at the NOT NULL enforcement, which names the problem (PostgreSQL "contains null values"; MySQL "Invalid use of NULL value"; MariaDB 11.8 reports the same strict-mode rejection as error 1265 "data truncated"; SQL Server rejects the NULLs; SQLite fails the rebuild copy with "NOT NULL constraint failed"). The test fills the column from an already-unique column and then reaches `No drift`. Refusing at diff time when no fill expression is supplied was considered (the claim on #304 leaned that way) but not taken: the generator does not know the table's rows or a suitable distinct expression, and the deferred skeleton plus the explicit warning matches the established foreign-key story. A placeholder `UPDATE` that quietly fails on `up` is the bug this issue reports; the skeleton instead fails loudly at NOT NULL enforcement.

A composite unique key whose new column is one of several keeps the zero-fill path: the other key columns can still distinguish rows, and the single-column case is the one where the zero default is guaranteed to duplicate. Nullable unique columns are unchanged (PostgreSQL and SQLite allow multiple NULLs).

## Tests

`tests/features/migrations/unique_not_null_test.go` reproduces #304 with two existing rows on every dialect (`each`): `TestNewUniqueNotNullColumnOnRows` asserts the dialect-specific nullable `ADD` precedes NOT NULL enforcement and the unique constraint, with no blanket `DEFAULT ''`; inserts the fill `UPDATE unique_nicks SET nick = name` at the ADD fill point; applies the file; reaches `No drift`; and stores the distinct fills `alice`, `bob`. `TestNewUniqueNotNullColumnUnfilledFails` applies the skeleton unfilled and asserts the dialect's loud NOT NULL rejection (it does not re-run the same project, since MySQL/MariaDB/SQL Server commit DDL outside a transaction and leave the earlier statements applied). `TestNewUniqueTimeColumnOnRows` covers a `time.Time` unique column whose zero is a statement-time function, filling distinct timestamps on every dialect. `TestNewTwoUniqueColumnsSQLiteRebuild` covers two deferred columns in one SQLite rebuild. The PostgreSQL-only `TestNewUniqueUUIDNotNullColumnOnRows` pins the per-row `gen_random_uuid()` generator path; `TestConstantZeroFill`, `TestConstantTimeFunctionFillsAreConstant` and `TestUniqueSingleColumnDetection` in `schema/script_304_test.go` pin the type-based classifier. The decision-131 foreign-key test (`TestNewRequiredForeignKeyColumn`) stays green.

## Review boundaries (PR #369, 2026-12-09)

Two cases the first implementation over-matched, both raised in review and covered by tests:

- **The classifier follows the column type, not the SQL text.** The zero fill is shared by every row for every type except `uuid`: `Dialect.Zero("uuid")` is `gen_random_uuid()`, a per-row generator. Statement-time functions such as `now()` (PostgreSQL `timestamptz`), `CURRENT_TIMESTAMP(6)` (MySQL/MariaDB `datetime(6)`) and `SYSUTCDATETIME()` (SQL Server `datetime2`) are evaluated once for the backfill and give every existing row the same timestamp even though their SQL contains parentheses, so a `time.Time` unique column must defer on every dialect rather than fail the duplicate unique key. `constantZeroFill(columnType)` therefore returns true for every type except the `uuid` base type. `TestNewUniqueTimeColumnOnRows` fills two rows with distinct timestamps and asserts `No drift` + `COUNT(DISTINCT seen) = 2` on PostgreSQL/MySQL/MariaDB/SQLite locally and SQL Server in CI; `TestNewUniqueUUIDNotNullColumnOnRows` (PostgreSQL) pins the generated `... uuid NOT NULL DEFAULT gen_random_uuid()` shape and two distinct stored UUIDs; `TestConstantZeroFill` and `TestConstantTimeFunctionFillsAreConstant` pin the classifier.
- **Several deferred columns in one SQLite rebuild are all carried.** A single rebuild can add more than one deferred unique column (for example `Nick` and `Alias` together). `deferredAddColumns` returns every `DeferNotNull` column; each is added nullable in place and appended to `RebuildTable.From`, so `Copied` selects and copies every filled column into the rebuilt table. Returning only the first left the other new column with no value and violated its `NOT NULL`. `TestNewTwoUniqueColumnsSQLiteRebuild` pins both `ADD COLUMN` statements and the filled copy.
- **Partial unique indexes are excluded.** A `CreateIndex` with `Index.Where != ""` constrains only rows matching the predicate; rows outside it cannot collide on the shared zero, so `uniqueSingleColumn` does not qualify it and it keeps the zero-fill path (`partial_unique_index_keeps_zero_fill`).

The feature test also asserts the deferred-fill warning on its own `-- WARNING:` comment line (matching the exact `UPDATE <table> SET <col> = ...` text) instead of loose `Contains("UPDATE")`/`Contains("unique")` substrings that also match the SQL statements.

- **Every dialect renders the deferred shape.** The nullable-ADD-then-enforce shape is implemented by each dialect's DDL builder: PostgreSQL `SET NOT NULL`, MySQL/MariaDB `MODIFY ... NOT NULL`, SQL Server `ALTER COLUMN ... NOT NULL`, and SQLite's rebuild with the nullable in-place `ADD`. The feature test runs the full fill/apply/drift/row assertion on every database the local matrix provides and SQL Server in CI; the uuid generator test stays PostgreSQL-only because `gen_random_uuid()` is the PostgreSQL zero.
