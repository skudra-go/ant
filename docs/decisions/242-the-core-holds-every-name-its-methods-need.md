---
id: 242
title: "The core holds every name its methods need"
area: queries
status: active
tags: [api, compatibility, core.txt, api.txt, Set, OnConflict, Tx, KindOf, Page, CursorPage]
issues: [561]
related: [230]
changed_by: []
code: [tests/api/testdata/core.txt, docs/api.txt]
tests: [tests/api/core_test.go, tests/api/api_test.go]
---

# 242. The core holds every name its methods need

**In short:** `core.txt` gains what a program needs to call the frozen methods, 134 declarations in all, and a test fails when a core line uses a type the list does not hold.

## Decision

Decision 230 froze `Query.Update(ctx, ...Assignment)` and `Table.Upsert(ctx, e, *Conflict)`, and neither `ant.Set` nor `ant.OnConflict`, so a program that used only frozen methods could still break in 0.9.x (#561). Before v0.9.0 starts the promise, the list gains:

- the types in frozen signatures: `Assignment`, `Conflict`, `FieldRef`, `InsertOption`, `TxOption`, and `Expr`, which `SetExpr` takes
- what makes them: `Set`, `Inc`, `SetExpr`, `OnConflict` and the methods of `Conflict`, `F`, `BatchSize`, `WithConflict`, `Isolation`, `ReadOnly`
- `Context.Tx`, which the docs prefer over `Begin`, and `InTx`
- the errors the frozen methods return, `ErrPaging`, `ErrCursor` and `ErrMultipleRows`, and how a handler tells errors apart: `KindOf`, `ErrorKind`, its constants, `IsUniqueViolation` and `IsRetryable`
- the fields of `Page` and `CursorPage`, with their JSON names, which clients of an API read

`docs/api.txt` now records the exported fields of the root package's structs, with their `json` tags. It named the type only, so a renamed `Page.Items` passed unnoticed.

`TestCoreAPIIsComplete` reads the types in every core line and requires each in the list, with the fields of a struct.

## Rejected alternatives

- Freezing the expression API with `Expr`: what builds one, such as `Col`, is still taking shape. `Expr` is in the list because a frozen signature names it.
- Recording the fields of every package: `dialect` and `qb` are outside the promise, and their structs change with each dialect feature.
