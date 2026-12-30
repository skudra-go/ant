---
id: 344
title: "The work behind a generic API is not generic"
area: performance
status: active
tags: [binary-size, generics, untyped, unsafe, compile-time]
issues: [668]
related: [283]
changed_by: []
code: [query.go, query_builder.go, exec.go, relation_include.go, relation_joined.go, internal/scan/scan.go]
tests: [tests/benchmarks/size_test.go]
---

# 344. The work behind a generic API is not generic

**In short:** `Query[T]` holds nothing but an `untyped`, whose methods build, run and read a query without knowing `T`. The compiler makes them once, not once for each model.

## Decision

Go compiles the code of a generic function again for each struct type it is used with. `Query[T]` did all its work in methods of its own, so each model in an application brought its own copy of the row reader, the joined includes and the loaders of relations. In a program with 22 pairs of related models, each pair took 243 KB (#668).

None of the fields of a `Query[T]` depend on `T`. They are now those of `untyped`, and so are the methods that don't return a `T`. The code that reads rows knows an entity by its address and its `meta.Model`, as the tracker always has. `typed` turns the addresses into a `[]*T` at the end, in place. Loaders of relations take the related query as a `*untyped`.

Two things need the type at compile time to be fast: allocating a block of entities, and copying one. A `source` has them as an interface, `memory`, whose implementation for each model is two lines.

A pair of models now takes 68 KB, and the program with 22 of them went from 13.6 MB to 9.8. Most queries make one allocation fewer.

New code that a query runs goes on `untyped`. `TestCodeForEachModelIsSmall` fails when a function that is compiled for each model has more than 2 KB of code.

## Rejected alternatives

- **`Table[*T]`.** All pointer types share one copy of generic code, so this would leave almost nothing for each model. It changes every declaration in every application.
- **`reflect` to allocate and to copy entities.** It costs an allocation for each block, and time for each row of an `Include`.
- **A limit on the size of the program.** Decision 283 says why.
