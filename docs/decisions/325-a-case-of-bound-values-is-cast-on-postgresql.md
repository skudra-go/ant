---
id: 325
title: "A CASE of bound values is cast on PostgreSQL"
area: dialects
status: active
tags: [CASE, parameters, casts, ValueType, pgx]
issues: [768]
related: [74, 200]
changed_by: []
code: [dialect/render.go, dialect/syntax.go, dialect/postgres/postgres.go, dialect/postgres/ddl.go, internal/valuer/case.go, query_expr.go, write_assign.go]
tests: [dialect/case_values_test.go, tests/conformance/querying/case_values_test.go, tests/features/writing/case_times_test.go]
---

# 325. A CASE of bound values is cast on PostgreSQL

**In short:** when every result of a `CASE` is a bound value, PostgreSQL gets a cast on each number and bool, and on a time where that cannot change it.

## Decision

PostgreSQL gives a parameter the type of what stands beside it. In `CASE WHEN ... THEN $1 ELSE $2 END` nothing does, so it takes both as text, and pgx refuses to write a number or a bool as text. The query failed before it was sent, though it ran on SQLite.

`Syntax.ValueType` names the type of such a value, and PostgreSQL is the only dialect that sets it. The type is the one a column of that Go type gets. Strings and bytes need no cast. A `CASE` with a column or another expression among its results gets none either, since that gives the parameters their type.

A `CASE` that is written to a column whose model declares a type is cast to that type instead, in `SetExpr`, `InsertFrom` and `Merge`. PostgreSQL would convert a `timestamptz` that goes into a `timestamp` or a `date` by the session's time zone, and store another time.

A `CASE` compared with a column, in `EqExpr`, `GtExpr` and `LtExpr`, is cast to the column's type without its length or precision, which is the type PostgreSQL gives a lone value beside that column. With the precision, a value would be rounded first and could match a row it does not equal.

A time gets the cast to `timestamptz` only when the statement returns the `CASE`, and otherwise only the cast to a type that a column declares. Anywhere else, as inside another function, in a subquery or into a column with no declared type, ant can't tell whether the time meets a column without a time zone, where the session's zone would change it. The query then fails as before, which is safer than another time.

## Alternatives

- **Casting every bound value** changes the SQL of queries that work, and a cast to the wrong width can keep an index from being used.
- **Casting the whole `CASE`** does not help: its results are still text inside.
