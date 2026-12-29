---
id: 314
title: "A relation's condition is built once its models are configured"
area: relations
status: amended
tags: [Has, HasOne, HasNone, CountRelated, Where, Configure, scope, qb.Deferred, ErrBadSchema]
issues: [778]
related: [65, 225, 243]
changed_by: [326]
code: [qb/qb.go, query_cond.go, query_expr.go, model_schema.go, dialect/render.go]
tests: [qb/deferred_test.go, tests/conformance/relations/relation_condition_test.go, tests/concurrency/configure_test.go]
---

# 314. A relation's condition is built once its models are configured

**In short:** `Has`, `HasOne`, `HasNone` and the aggregates of related rows leave their subquery for later while a model they read is not configured, so a relation's `Where` can use them on any model. A condition that leads back to its own relation is `ErrBadSchema` when the context opens.

> **Amended.** Decision 326 defers a subquery written with `ant.From` as well, and ends a `Configure` that waits for itself with `ErrBadSchema`.

## Decision

`Has` needs the keys and the conditions of the relation it reads, so it configured the two models first. In a relation's `Where` that is called from `Configure`, and a model being configured waited for itself: the program hung with no error (#778). Two models whose conditions read each other's did the same.

The subquery is now a `qb.Deferred` while either model is not configured, on `qb.Exists` and on `qb.Subquery`. It is built the first time a statement needs it, and kept. The models it refers to and its depth (decision 225) are known without it. Once both models are configured, which every query after `Open` finds, the subquery is built at once as before.

A relation whose condition leads back to itself, as `Busy` being the children that have `Busy` children, has no SQL. `Open` follows each relation's conditions and refuses such a circle, naming the relation. It looks in every clause of the subqueries on the way, such as those of `Exists` and `InSub`. It also builds what was left for later, so a mistake in a condition shows there and not at the first query.

## Rejected alternatives

- `qb.Lazy`, as a model's filters use: it is a condition, and an aggregate such as `CountRelated` is a value.
- Writing the inner condition as true, as decision 243 does for a filter met inside itself. A filter is made for each request, so `Open` cannot see what it reads. A relation's condition is fixed, and leaving a part of it out would give rows it does not describe, with no error.
- A state that says a model's `Configure` is running, to defer only then. "Not configured yet" is enough, needs no second state, and keeps two goroutines that configure two models from waiting for each other.
