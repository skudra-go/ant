---
id: 232
title: "Probe mistakes are caught by antvet, not the compiler"
area: tooling
status: active
tags: [ErrWrongModel, ErrNotProbe, antvet, generics, generic-methods, closures, golangci-lint]
issues: [520]
related: [4, 18, 37, 231, 290]
changed_by: [290]
code: [model_fields.go, query_cond.go, tools/antvet/analyzer/analyzer.go]
tests: [tools/antvet/analyzer/analyzer_test.go, tests/conformance/developer_tooling/builder_errors_test.go]
---

# 232. Probe mistakes are caught by antvet, not the compiler

**In short:** No Go 1.27 feature makes a field of the wrong model, or a field of an ordinary variable, a compile error without code generation or changing models from plain structs. ant keeps one way to write a condition, antvet reports both mistakes before tests run (in `go vet`, golangci-lint, the editor and CI), and the run-time errors name the fix (decision 231).

## Decision

Two mistakes compile today and fail only at the terminal call:

```go
db.Users.Where(ant.Gt(&Posts.Views, 3)) // ErrWrongModel
var u User
db.Users.Where(ant.Gt(&u.Age, 18))      // ErrNotProbe
```

`&Users.Age` has type `*int`. The model is gone before the call, so nothing typed can relate the pointer to `User`. Each way around that was tried as a small program compiled with Go 1.27.3 (kept outside the repository, summarised here):

1. **A model-bound closure**, `db.Users.Where(func(u *User) ant.Cond { return ant.Gt(&u.Age, 18) })`, where ant passes its probe as `u`. It compiles, and a closure with the wrong parameter type (`func(p *Post)`) is a compile error. But both real mistakes still compile inside it: `ant.Gt(&Posts.Views, 3)` captured from outside, and `&local.Age`. It catches a mistake nobody makes and keeps the two people do make, at the cost of a second way to write every condition and a closure per call. Subqueries that name an outer model would nest closures, which reads worse than decision 37's plain probes. Rejected.
2. **Model-typed conditions**, `Cond[T]` accepted by `Query[T].Where`. `func Gt[T any, V cmp.Ordered](field *V, v V) Cond[T]` cannot infer `T` from `*int` ("cannot infer T"), so it is written by hand, `ant.Gt[User](&Posts.Views, 3)`, and the mistake moves into the type argument. Inferring `T` from a second argument, `ant.Col(Users, &Posts.Views)`, compiles just as well. Rejected. It would also tie conditions to one model, which decision 4 chose not to do.
3. **Go 1.27 generic methods** (golang/go#77273, accepted for Go 1.27). A method such as `func (q *Query[T]) WhereGt[V cmp.Ordered](field *V, v V)` erases the model exactly as a function does. A typed probe with a generic method, `u.Gt(func(u *User) *int { return &u.Age }, 18)`, only gets there through a selector closure, which is candidate 1 again.
4. **Language proposals.** golang/go#83801 (compile-time `reflect.Descriptor[T]` for `User.Age`) would solve it, and is open, under language-change review. golang/go#51259 (struct members in constraints) is on hold and would not keep the model either. golang/go#48522 (fields shared by a type set) is closed. Nothing can be built on them today.
5. **Distinct field types** (each model field its own named type) or generated accessors would carry the model, but models would stop being plain structs or need code generation, which are the two things ant exists to avoid.

What does catch both mistakes before tests run is static analysis. antvet follows probes, query variables and the models a query reads, across packages, and reports both mistakes, with a suggested fix for a field of an ordinary variable when exactly one probe of the model is in scope. Where it reaches the developer was checked against current tools:

- gopls cannot load third-party analyzers, so antvet does not appear through gopls alone.
- `go test` runs a fixed subset of vet checks (`go help test`: atomic, bools, buildtag, directive, errorsas, ifaceassert, nilfunc, printf, stdversion, stringintconv, tests), so it never runs antvet. Go 1.28 can, behind an experiment (decision 290).
- `go vet -vettool="$(go tool -n antvet)" ./...` runs it with the version pinned in the project's `go.mod` through Go's tool directive (checked on Linux and on Windows PowerShell with Go 1.27).
- golangci-lint loads it as a module plugin (decision 215), and editors that run golangci-lint on save (VS Code's Go extension, GoLand) show its reports as squiggles. That is the closest thing to a compile error available.

## Consequences

- A condition is still written one way, `ant.Gt(&Users.Age, 18)`, and the docs say plainly that the compiler checks the column's type and name but not its model; antvet checks the model.
- Projects that skip antvet see these mistakes at the first run of the query, with an error that says what to write instead (decision 231).
- If golang/go#83801 or a successor is accepted, this decision is revisited: a descriptor that keeps the model could let ant check it in the type system.

## Rejected alternatives

- Model-bound closures and model-typed conditions, for the reasons above.
- Code generation of typed column constants, as ent and Jet do: it catches these mistakes at compile time and is the right tool for teams that accept a generator, but it is not ant.
