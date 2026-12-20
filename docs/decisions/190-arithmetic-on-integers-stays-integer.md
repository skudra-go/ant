---
id: 190
title: "Arithmetic on an integer Expr stays integer arithmetic"
area: queries
status: active
tags: [Div, Plus, Times, Sum, integer-division, DECIMAL, numeric, Expr]
issues: [435, 436]
related: [147]
changed_by: []
code: [query_expr.go, qb/qb.go, dialect/render.go, dialect/syntax.go, dialect/mysql/mysql.go, dialect/postgres/postgres.go]
tests: [tests/conformance/querying/integer_arithmetic_test.go, qb/aliased_test.go]
---

# 190. Arithmetic on an integer Expr stays integer arithmetic

**In short:** `Div` on an `Expr` of an integer type cuts the fraction off, toward zero, on every database, as Go's `/` does. `Plus`, `Minus`, `Times` and `Div` on a sum read into an integer field on every database. The arithmetic node records that its operands are integers (`qb.Binary.Integer`), and each dialect writes it accordingly.

## Decision

`Div` wrote `/`. On integers that cuts the fraction off on PostgreSQL, SQLite and SQL Server. MySQL and MariaDB divide exactly, so `Div(10).Eq(3)` matched other rows there, and a projection into an `int64` failed to scan "3.6000" (#435). A sum adds a second case. PostgreSQL's `SUM` of a `bigint` is a `numeric`, which `/` divides exactly ("13.2000000000000000"). MySQL's `SUM` is a `DECIMAL`, and MySQL types a bare `?` beside one as `DECIMAL(65,30)`, so `Sum(...).Plus(1000)` came back as "1066.000000000000000000000000000000" and failed to scan (#436). The Go type, `Expr[int64]`, promised an integer.

`Expr.binary` marks the node `Integer` when `V`, read through a pointer or an `sql.Null` (`heldType`), is a signed or unsigned integer kind. The renderer then:

- writes a division as `DIV` on MySQL and MariaDB, and as `div(a, b)` on PostgreSQL (`Syntax.IntegerDiv`). PostgreSQL now has a syntax of its own for this one field. SQLite and SQL Server keep `/`, which already truncates.
- on MySQL alone, writes a bound value in integer arithmetic as `CAST(? AS SIGNED)`, or `UNSIGNED` past the largest signed value (`Syntax.CastIntegers`). Then a sum plus a value is a whole `DECIMAL`. MariaDB takes the value's own type and needs no cast.

`qb.Aliased`, which rewrites a condition for an aliased table, keeps the mark.

A float or decimal `Expr` keeps `/` and its fraction. `Inc` and `Dec` write their own node and are unchanged.

Rejected: converting decimal text with a zero fraction to an integer when it's scanned. That would fix only the reads. `Where`, `Having` and `Order` would still compare exact quotients on MySQL, MariaDB and PostgreSQL, so the same query would still match different rows on different databases.
