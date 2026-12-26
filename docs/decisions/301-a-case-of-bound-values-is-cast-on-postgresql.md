---
id: 301
title: "A CASE of bound values is cast on PostgreSQL"
area: dialects
status: active
tags: [CASE, parameters, casts, ValueType, pgx]
issues: [768]
related: [74, 200]
changed_by: []
code: [dialect/render.go, dialect/syntax.go, dialect/postgres/postgres.go, dialect/postgres/ddl.go]
tests: [dialect/case_values_test.go, tests/conformance/querying/case_values_test.go]
---

# 301. A CASE of bound values is cast on PostgreSQL

**In short:** when every result of a `CASE` is a bound value, PostgreSQL gets a cast on each number, bool and time.

## Decision

PostgreSQL gives a parameter the type of what stands beside it. In `CASE WHEN ... THEN $1 ELSE $2 END` nothing does, so it takes both as text, and pgx refuses to write a number or a bool as text. The query failed before it was sent, though it ran on SQLite.

`Syntax.ValueType` names the type of such a value, and PostgreSQL is the only dialect that sets it. The type is the one a column of that Go type gets. Strings and bytes need no cast. A `CASE` with a column or another expression among its results gets none either, since that gives the parameters their type.

## Alternatives

- **Casting every bound value** changes the SQL of queries that work, and a cast to the wrong width can keep an index from being used.
- **Casting the whole `CASE`** does not help: its results are still text inside.
