---
id: 359
title: "Restore refuses a recursive query that left deleted rows out"
area: queries
status: active
tags: [Restore, WithDeleted, Recursive, RecursiveOne, From, FromCTE, Union, Intersect, Except, soft-delete]
issues: [901]
related: [40, 305, 319]
changed_by: []
code: [query.go, query_builder.go]
tests: [tests/conformance/lifecycle/soft_delete_test.go]
---

# 359. Restore refuses a recursive query that left deleted rows out

**In short:** `Restore` returns an error that says where to call `WithDeleted` when the query it reads from left deleted rows out, where it restored nothing.

## Decision

`Recursive` and `RecursiveOne` apply the soft-delete filter inside each part of the recursive query. `Restore` lifts the filter only of the query it runs on, which comes too late, so `q.Recursive(&Folders.Children).Restore(ctx)` returned 0 and no error (#901). It is now an error. `From`, `FromCTE` and the set operations follow the same rule, whether their source is recursive or a plain query whose own soft-delete filter is in force: a union is refused when both sides have it, an intersection when either has it, and `EXCEPT` when its first side has it.

Rejected: lifting the filter inside the built recursive query when `Restore` runs. The same `Recursive(...)` value reads only live rows with `All` and `Count`, so `Restore` would walk another tree than the one the caller could look at, and rewriting the sources of `From` and of set operations would be a second way of building each of them.
