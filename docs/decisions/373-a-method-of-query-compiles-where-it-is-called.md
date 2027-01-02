---
id: 373
title: "A method of Query compiles where it is called"
area: performance
status: active
tags: [compile-time, build-time, generics, Lazy, Query, type-parameters, core.txt, breaking]
issues: []
related: [230, 283, 344, 355]
changed_by: []
code: [query.go, query_aggregate.go, query_paging.go, table.go, tests/api/testdata/core.txt]
tests: [tests/api/lazy_test.go, tests/benchmarks/size_test.go, tests/conformance/querying/table_arguments_test.go, tests/features/developer_tooling/lazy_methods_test.go]
---

# 373. A method of Query compiles where it is called

**In short:** the exported methods of `Query` have a type parameter that Go infers, as those of `Table` do, so a package compiles only the ones it calls. Calls, and queries kept in variables, stay as they were. A query no longer implements an interface, and a method used as a value needs its type argument.

## Decision

Decision 355 gave the methods of `Table` type parameters and left `Query` alone. Once `Table` was done, a package that starts a query on a model still compiled all of `Query`'s methods for it, about 60, of which it calls a few.

The methods have the forms that decision 355 describes. A parameter that is itself a query has the type `*Q`, with `Q Query[T]`, as in `Union[Q Query[T]](other *Q)`.

Measured on github.com/Maroon-Rides/api, with 16 tables, building again after a change to a model, in alternating pairs with Go 1.27.5:

| | Before | Now |
| --- | --- | --- |
| CPU time, 12 CPUs | 12.4 s | 10.2 s |
| Time on 12 CPUs | 4.5 s | 0.3 s less in the median pair, faster in 7 of 8 |
| Time on 4 CPUs | 4.1 s | 3.5 s, faster in 5 of 5 |
| Size of its programs | 86.3 MB | 84.3 MB |

## What it breaks

This is the second exception to the promise of decision 230, and the last chance for it before v1.

- **A query as an interface.** Decision 355 named `db.Users.Query()` as the way out for a table, and it no longer is. A small type with an ordinary method is:

  ```go
  type adults struct{ db *AppDB }

  func (a adults) All(ctx context.Context) ([]*User, error) {
  	return a.db.Users.Where(ant.Gte(&Users.Age, 18)).All(ctx)
  }
  ```

- **A method as a value.** `f := q.All` is `f := q.All[context.Context]`, or a func that calls it. In a composite literal, such as `Handler{list: q.All}`, Go 1.27.5 stops with an internal compiler error unless the type is written out (golang/go#81627), and `go vet` doesn't see it.
- **A method expression given to `When` or `Scope`.** `q.When(ok, (*ant.Query[Post]).SkipLocked)` needs a func that calls it, as the method takes `...L` too.
- **A nil context**, and **a method called from a `text/template`**, as for a table.

None of ant's tests needed a change to a call. Eleven uses of a method as a value, all in literals, and two of a query as an interface did.

## Rejected alternatives

- **Joins, projections and `Expr` as well.** It took 0.3 s off the CPU time and nothing measurable off the build. `Eq(v)` would be listed as `Eq[L Lazy](v V, _ ...L)`.
- **Leaving out `All`, `Count` and the other calls that run a query**, so that an interface of them still works. Which methods an interface may name would then be a list to remember.
