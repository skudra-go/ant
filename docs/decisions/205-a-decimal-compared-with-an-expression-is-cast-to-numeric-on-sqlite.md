---
id: 205
title: "A decimal compared with an expression is cast to NUMERIC on SQLite"
area: dialects
status: active
tags: [Syntax.CastNumeric, qb.Compare, Decimal, decimal, SQLite, HAVING, Sum]
issues: [384]
related: []
changed_by: []
code: [query_expr.go, qb/qb.go, dialect/render.go, dialect/syntax.go, dialect/sqlite/sqlite.go]
tests: [query_expr_internal_test.go, dialect/sqlite/sqlite_test.go, tests/conformance/querying/having_decimal_test.go]
---

# 205. A decimal compared with an expression is cast to NUMERIC on SQLite

**In short:** on SQLite, a `decimal.Decimal` compared with an expression (a `Sum`, a `Max`, arithmetic) is written `CAST(? AS NUMERIC)`; a decimal compared with a plain column is left bare.

## Decision

The SQLite driver binds a decimal's string `Value` as TEXT. A column with NUMERIC affinity converts that text before it compares, but the result of an expression has no affinity, and SQLite orders every number before every text value. So `ant.Sum(&Items.Price).Gt(ten)` was never true, and `Lt(ten)` matched every row.

`qb.Compare` has `Decimal`, which marks a compare whose value is a decimal. `Expr[V]` sets it where it builds the compare, from the type `V`, not from the value at render time: `decimal.Decimal`, a pointer to one, `decimal.NullDecimal`, `sql.Null[decimal.Decimal]` a struct that embeds a `Decimal` and a named type defined over `Decimal` (`type Money decimal.Decimal`, which needs its own `Value`) all count. `Eq`, `Ne`, `Gt`, `Gte`, `Lt` and `Lte` carry it, and `qb.Aliased` keeps it.

`Syntax.CastNumeric` says which databases need the cast (SQLite). The renderer writes it only when the left side is not a plain column, because the column's affinity already converts the value there. The cast covers an expression on the left only: `In`, `Between` and an expression on the right are not cast.

## Alternatives

Guessing from the value's type name at render time missed `NullDecimal`, `sql.Null` and named types, so those compared as text and gave the same wrong rows. Casting every decimal would change the SQL of a compare against a column, which needs no cast.
