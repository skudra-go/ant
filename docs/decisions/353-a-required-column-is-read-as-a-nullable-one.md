---
id: 353
title: "A required column is read as a nullable one"
area: queries
status: active
tags: [Nullable, NullablePtr, EqCol, EqColNullable, InSub, pointers, sql.Null]
issues: []
related: []
changed_by: []
code: [query_expr.go, query_cond.go]
tests: [tests/features/querying/nullable_columns_test.go]
---

# 353. A required column is read as a nullable one

**In short:** `ant.NullablePtr` gives an expression of a `V` the type `*V`, as `ant.Nullable` gives it `sql.Null[V]`. `ant.EqColNullable` is the short form for two columns.

## Decision

A function that takes two values wants one Go type for both, and an optional foreign key is a `*int64` where the key it refers to is an `int64`. That stopped `EqCol`, `InSub`, `NotInSub`, `SetExpr`, `IntoExpr` and the `...Expr` comparisons. One conversion answers all of them, and the SQL stays what it would be if the types matched.

`EqColNullable` is there because comparing a foreign key with its key is most of the need. Its arguments have different types, so swapped ones don't compile.

The way back, from `*V` to `V`, is `Coalesce`, which says what NULL becomes.

## Rejected alternatives

- **A nullable form of each function.** Seven more names for one conversion.
