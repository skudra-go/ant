---
id: 372
title: "One name for each thing, before v1"
area: queries
status: active
tags: [api, ToSQL, ToSQLContext, NewWith, Unfiltered, Ordered, Number, NeExpr, GteExpr, LteExpr, LoadMissingOne, breaking]
issues: []
related: [27, 145, 146, 167, 169, 227, 230, 241, 339]
changed_by: []
code: [query.go, query_expr.go, query_join.go, query_projection.go, relation_include.go, table.go, metrics/metrics.go]
tests: [tests/features/querying/compare_expressions_test.go, tests/features/loading/load_test.go, tests/features/lifecycle/filters_test.go, tests/api/deprecated_test.go]
---

# 372. One name for each thing, before v1

**In short:** the deprecated names are gone, `ToSQL` takes the context and replaces `ToSQLContext`, `metrics.New` takes the options and replaces `NewWith`, and the sets that had gaps are whole: `NeExpr`, `GteExpr`, `LteExpr` and `LoadMissingOne`.

## Decision

v1 keeps every name it ships, so the API loses its doubles first. None of the names removed here is in the core of decision 230.

| Before | Now |
| --- | --- |
| `q.ToSQL()`, `q.ToSQLContext(ctx)` | `q.ToSQL(ctx)` |
| `metrics.New()`, `metrics.NewWith(options...)` | `metrics.New(options...)` |
| `db.Users.Unfiltered()` | `db.Users.AllRows()` |
| `ant.Ordered`, `ant.Number` | none, as no helper needs them (decision 145) |

**`ToSQL(ctx)`.** The two differed in one way: `ToSQL()` ran the global filters with an empty context. With a filter that reads a tenant from the context, it failed or showed SQL that never runs. `UpdateSQL` and `DeleteSQL` took a context already. So the one that is left takes it too, on `Query`, the joins and `Projection`.

**`NeExpr`, `GteExpr` and `LteExpr`** join `EqExpr`, `GtExpr` and `LtExpr`. `NeExpr` reads NULL as `Ne` does (decision 146): a side that ant knows can be NULL is different from a value. Two NULLs are neither equal nor different. So it is `(a <> b OR (a IS NULL AND b IS NOT NULL))`, with a term for each side that can be NULL, and a plain `<>` where neither can. `Not(a.NeExpr(b))` is `a.EqExpr(b)`.

**`LoadMissingOne`** is to `LoadOne` what `LoadMissing` is to `Load`.

## Rejected alternatives

- **Old names kept as deprecated wrappers.** They would stay until v2, and completion would offer both names all that time. The compiler finds every use, and each has one replacement.
- **`ToSQL()` without a context, and no other form.** It can't show what runs with a filter that reads the context.
- **`IS DISTINCT FROM` for `NeExpr`.** MySQL and MariaDB don't have it, and SQL Server has it only since 2022.
- **`a <> b OR a IS NULL`**, as `Ne` writes it. The other side of `Ne` is a value. Here it can be NULL as well, and two NULLs would differ.
