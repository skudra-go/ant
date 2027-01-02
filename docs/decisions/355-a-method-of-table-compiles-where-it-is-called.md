---
id: 355
title: "A method of Table compiles where it is called"
area: performance
status: active
tags: [compile-time, build-time, generics, Lazy, Table, ModelBuilder, type-parameters, core.txt, breaking]
issues: []
related: [230, 283, 344, 354]
changed_by: []
code: [table.go, write_upsert.go, relation_include.go, model_config.go, model_schema.go, internal/meta/context.go, anttest/anttest.go, tests/api/testdata/core.txt]
tests: [tests/api/lazy_test.go, tests/benchmarks/size_test.go, tests/conformance/querying/table_arguments_test.go, tests/features/developer_tooling/lazy_methods_test.go, tests/conformance/testing/anttest_test.go]
---

# 355. A method of Table compiles where it is called

**In short:** every exported method of `Table` and `ModelBuilder` has a type parameter of its own, which Go infers, so only a package that calls a method compiles it. Calls stay as they were. A table no longer implements an interface, and a method used as a value needs its type argument.

## Decision

Go compiles each method of a generic type again for each type argument, in every package that can reach the type, called or not. A context struct holds a `Table[T]` for each model, so a package that only passes `*DB` on compiled some 270 functions for each of them after decision 354, and 350 in an application whose models have relations and a `Configure`.

A method with a type parameter of its own is different. Go has nothing to compile until a call gives the parameter a type, so only the packages with such a call compile it. Since Go 1.27 a method may have one.

Each exported method of `Table` and `ModelBuilder` has one now, and a call never writes it:

- **A method with arguments** takes its parameter's type from one of them: `All[Ctx context.Context](ctx Ctx)`, `Where[C Cond](c ...C)`, `Limit[N int](n N)`. `Cond` is the only type that meets the constraint `Cond`, so `Where()` and `Limit(10)` infer it too.
- **A method without arguments** has `[L Lazy](_ ...L)`. `Lazy` is `interface{ struct{} }`, which only `struct{}` meets, so Go infers it with no argument at all.
- **An unexported helper** has `[_ Lazy]`, and no parameter for it.

`Query` is left alone. `Table` and `ModelBuilder` were the only way a package reached it without using it, so its methods are compiled where a query is built.

Measured on an application with 16 tables, github.com/Maroon-Rides/api, on 12 CPUs with Go 1.27.5:

| | v0.18.2 | Now | Bun |
| --- | --- | --- | --- |
| ant functions in a package that only holds the context | 5,619 | 370 | |
| Build again after a change to a model | 15.9 s | 6.2 s | 3.8 s |
| CPU time of that build | 71 s | 18 s | 7 s |

What a query costs at run time, and what it allocates, did not change.

## What it breaks

Three uses of a table no longer compile, though decision 230 promised that nothing would before v2. This is the one exception to it. Calls, which are all that nearly every program has, stay as they were, and every application paid for the old form in every build.

- **A table as an interface.** `*ant.Table[User]` does not implement `interface{ All(context.Context) ([]*User, error) }`, as a method with a type parameter never implements one. `db.Users.Query()` does.
- **A method as a value.** `f := db.Users.All` has nothing to infer from. `db.Users.All[context.Context]` and a variable with a declared type both work.
- **A nil context.** `db.Users.All(nil)` has no type to infer.

Reflection doesn't list a method with a type parameter either, so a `text/template` can't call one on a table. `anttest.Load` found a table's model by its `Query` method, and would have stored times on SQLite as a fixture writes them, with no error. It asks ant now, through `meta.OfContext`.

Go 1.27.5 also crashes on a method value inside a composite literal or a channel send, `Handler{list: db.Users.All}`, when it has to infer the type argument (golang/go#81627, golang/go#84586). Writing the type argument out avoids it.

`TestMethodsOfTableAndModelBuilderAreLazy` fails for a new method without a type parameter. One such method whose body starts a query brings most of the cost back: it took the package above from 370 functions to 3,265.

## Rejected alternatives

- **`[_ Lazy]` on every method**, with the arguments as they were. It compiles the same. An editor that completes a call only leaves the type arguments out when it sees them in the arguments, so gopls wrote `db.Users.Where[](...)`, which is a syntax error.
- **`Query`, joins and projections as well.** It made the build little faster, and a query would no longer implement an interface either, which is the way out for a table. Tried again for v0.20.0, with `Query` alone: a build after a change to a model took 10.2 s of CPU time in place of 12.5, and about 0.3 s less to wait for on 12 CPUs. But a query's methods are used as values. Magpie, an application with ant, deletes from four tables with a slice of `q.Delete`, and that stopped with the internal compiler error above, which `go vet` doesn't report. `q.When(ok, (*ant.Query[Post]).SkipLocked)` no longer compiled either.
- **Only the methods of `Query` that take arguments and run nothing**, such as `Where` and `Limit`. It breaks none of that, and the build took about 0.1 s less.
- **The write methods without one**, so that an interface of them still works. They reach `Query` too, and the package compiled 3,265 functions.
- **Fewer methods on `Table`.** Each removed one breaks the calls themselves.
