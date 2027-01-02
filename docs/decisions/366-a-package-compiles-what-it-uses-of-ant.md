---
id: 366
title: "A package compiles what it uses of ant"
area: performance
status: active
tags: [compile-time, build-time, generics, Lazy, Table, Expr, ModelBuilder, atomic, sync.Map, untyped]
issues: []
related: [283, 344, 354, 355]
changed_by: []
code: [ant.go, table.go, query.go, query_expr.go, query_cond.go, model_fields.go, model_config.go, model_schema.go, query_plan.go, query_builder.go, lifecycle_hooks.go, internal/meta/meta.go, internal/meta/json.go, internal/track/track.go]
tests: [tests/benchmarks/size_test.go]
---

# 366. A package compiles what it uses of ant

**In short:** what a context reaches holds no generic type of the standard library, `Table` reads without a `Query`, and an `Expr` is a typed name for a plain expression. Nothing in the exported API changes.

## Decision

Decision 355 stopped a package from compiling the methods of `Table` that it doesn't call. Three things still cost every package that names a context, or that runs one query.

- **Generic fields behind the context.** The compiler makes every method of a generic type that has no type parameter of its own again in each package that can reach the type, through any chain of fields. A `Table` has a context, which has its tracker, its models and its cache of SQL. Those held `atomic.Pointer` and `sync.Map`, so a package with `type Service struct{ DB *store.DB }` compiled 230 functions of `sync/atomic` and `internal/sync`. They are `atomic.Value` and a map under a lock now, which have no type parameters.
- **A `Query` for every read.** `db.Users.Find` and `All` started a `Query[User]` and called its method, which made the package compile all of `Query`, 118 functions for each model. They use the `untyped` query inside it now.
- **`Expr` did its work itself.** Each of its methods held the code that builds SQL, for each type of value. `Expr[V]` has one field now, an `expression`, which has the code once. What takes a field pointer turns it into a `fieldPointer`, its address and its type, and hands that on.

`Table` and `ModelBuilder` have one method with no type parameter each, `parts`, because ant finds a context's tables and a model's `Configure` by reflection, which doesn't see the others.

Measured on an application with 16 tables, github.com/Maroon-Rides/api, on 12 CPUs with Go 1.27.5, as the median of 10 builds after a change to a model:

| | v0.19.0 | Now | Bun |
| --- | --- | --- | --- |
| Time | 5.7 s | 4.5 s | 3.3 s |
| CPU time | 19.4 s | 12.3 s | 6.9 s |

Queries cost and allocate what they did.

## What keeps it so

`tests/benchmarks/size_test.go` counts functions, not seconds: those of a package that only holds the context, and those of `Query` in one that only reads through `Table`. To see what a package compiles, run `go tool nm -size $(go list -export -f '{{.Export}}' ./pkg)`.

## Rejected alternatives

- **Generated code for each model.** It would be one more step in every application's build (decision 344).
- **An interface or an `any` between `Table` and the context.** It hides the fields from the compiler too, at the cost of an assertion wherever a table uses its context, which is everywhere.
- **Type parameters on the methods of `Query` and `Expr`,** as those of `Table` have. It takes away most of what is left, and breaks code that uses a query as an interface or a method as a value (decision 355).
