---
id: 337
title: "One MERGE action picks its values by CASE"
area: writes
status: active
tags: [Merge, WhenMatchedIf, SQL-Server, soft-delete, CASE]
issues: []
related: [333]
changed_by: []
code: [dialect/render.go, dialect/syntax.go, dialect/sqlserver/sqlserver.go]
tests: [tests/conformance/writing/merge_test.go, tests/property/write_test.go]
---

# 337. One MERGE action picks its values by CASE

**In short:** where a database takes one update and one delete in a `MERGE`, ant writes several `WhenMatched` clauses as one of each, with a `CASE` that picks the first clause a row fits.

## Decision

SQL Server refuses a `MERGE` with two `WHEN MATCHED ... UPDATE` (error 10714). A soft delete is an update, so `WhenMatchedIf(...).Delete().WhenMatched(...)`, the example in `Merge`'s own doc comment, failed there for each model with a `DeletedAt`. The random test of writes found it.

The renderer now joins them. `CASE WHEN first THEN 1 WHEN second THEN 2 END` tells whether a row is updated, deleted or left alone, and each column takes its value from a `CASE` over the conditions of the updates. A column that a clause does not assign keeps its value. A condition that is NULL falls through, as it does in a clause. A merge with one of each is written as before.

## Rejected alternatives

- **Refusing it with a clear error.** The two clauses of a soft-deleted model are the common use of `Merge`, and it worked on PostgreSQL.
- **Two statements.** The second would see the rows of the first, and `Merge` promises one.
