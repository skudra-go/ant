---
id: 354
title: "A package that names the context compiles little for each model"
area: performance
status: amended
tags: [compile-time, build-time, generics, untyped, state, embedding, wrappers]
issues: []
related: [344, 283]
changed_by: [355]
code: [query.go, query_paging.go, query_projection.go, table.go, write_upsert.go, model_config.go]
tests: [tests/benchmarks/size_test.go]
---

# 354. A package that names the context compiles little for each model

**In short:** `Query[T]` holds its `untyped` as a named field, not an embedded one, and what `Table[T]` does for a write is a method of `state`. A package that only holds the context compiles half the functions for each model that it did.

> **Amended.** Decision 355: the methods of `Table` and `ModelBuilder` are no longer compiled in such a package at all, only where they are called.

## Decision

Go compiles every method of `Table[T]` and `Query[T]` for each model of a context struct, in each package that names the struct, called or not. The linker drops the copies, so decision 344, which looked at the program, didn't see them. An application with many models and a normal layout of packages paid for them in every build.

- **A named field.** For an embedded struct Go writes a wrapper of each promoted method, for each model. `untyped` and `builder` have some 70 methods, none of them exported. `Query[T]` is now `struct{ core untyped }`, and `Projection[R]` has a field `builder`.
- **Writes know an entity by its address**, as reads do since decision 344. A method of `Table[T]` checks its model and passes `addresses(entities)` on. `InsertMany`, `UpdateMany`, `Upsert`, `InsertFrom`, `Update` and `Reload` do their work on `state` or `untyped`.
- **So do the larger queries:** paging, `Chunk`, set operations, `From`, `Recursive`, `Restore` and `Explain`.
- **A closure in a function that gets inlined holds a call.** Go copies the closure with it, and `configureModel`'s was the whole setup of a model, twice for each.

An application of 36 related models in one context and 8 packages of services that hold it, on 12 CPUs with Go 1.27.5:

| | Before | After |
| --- | --- | --- |
| Compile a package that only holds the context | 6.5 s | 2.9 s |
| Its compiled size | 71.7 MB | 34.4 MB |
| Its functions | 20,599 | 10,370 |
| Compile a package that holds one table and runs a query | 0.6 s | 0.5 s |
| Build again after a change to the models | 51 s | 17 s |

The last step made less than 5% of the compile time go away, so what is left stays: it is mostly the public methods themselves, at about 270 for each model.

`TestCodeOfAPackageThatHoldsTheContext` counts them. It counts functions and not seconds or bytes, which depend on the machine and on Go's version.

## Rejected alternatives

- **`Table[*T]`, or generated code.** Decision 344 says why not the first, and the second changes how an application declares its models.
- **Reading rows of `Each` and of a projection without their type.** They hand out values and not addresses, so each row would cost a copy through `reflect`.
