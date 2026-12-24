---
id: 283
title: "A method is looked up by a constant name"
area: performance
status: active
tags: [binary-size, linker, reflect, MethodByName, hooks]
issues: [668]
related: [274]
changed_by: []
code: [lifecycle_hooks.go, model_config.go]
tests: [tests/benchmarks/size_test.go]
---

# 283. A method is looked up by a constant name

**In short:** ant never calls `reflect`'s `MethodByName` with a name in a variable, or `Method` and `Methods`. Any of these makes Go's linker keep every exported method of every type in the program that uses ant.

## Decision

The linker leaves out the methods a program never calls. `ant.Table` and `ant.Query` have about 80 between them for each model, so most of ant is left out of an ordinary program. That stops, for the whole program and its other dependencies, once anything reachable looks a method up in a way the compiler can't follow, since the method could then be any.

The check of hook signatures (decision 274) looked each hook up by a name in a loop. In v0.11.0 that took a program with 21 models, each with a query, an insert and a find, from 19.1 MB to 28.2, and each more model from 95 KB to 357. The names are now constants, one function for each hook, which the compiler marks by name: only methods called `BeforeInsert`, `Configure` and so on are kept.

`TestBinarySizeBudgets` builds a small program with every dialect, `migrate`, `metrics` and a logger, and fails if a method it doesn't use is linked. It checks symbols rather than bytes, which move with the Go version and the platform.

A program can still lose this through another package, such as `text/template`, which calls methods by name.

## Alternatives

- **A limit in bytes.** It would need raising with every feature, and wouldn't say what went wrong.
- **Finding a wrong signature without `reflect.Method`.** An interface can say that a method has the right signature, not that one with the name and another signature is there.
