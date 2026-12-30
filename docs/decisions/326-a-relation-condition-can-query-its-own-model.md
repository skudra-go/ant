---
id: 326
title: "A relation's condition can query its own model"
area: relations
status: active
tags: [Configure, Where, subquery, InQuery, Exists, qb.Deferred, ErrBadSchema, deadlock]
issues: [812]
related: [225, 243, 314]
changed_by: []
code: [qb/qb.go, query_builder.go, query_subquery.go, query_expr.go, query_join.go, model_schema.go, dialect/render.go]
tests: [tests/conformance/relations/relation_condition_test.go]
---

# 326. A relation's condition can query its own model

**In short:** a subquery with no context is built when the statement around it is rendered, so a relation's `Where` can use `ant.SubOf` with a query of the model that is being configured. A `Configure` that waits for itself is `ErrBadSchema` after five seconds, not a hang.

## Decision

Decision 314 deferred `Has` and the aggregates of related rows. A subquery written with `ant.SubOf` still configured its model at once. In that model's own `Configure` this waited for the `sync.Once` it ran in, so `ant.Open` never returned.

A query with no context now names its model without configuring it, and the subquery becomes a `qb.Deferred` that is built on rendering. `qb.In` takes one as its list. A query with a context configures at once as before, since it belongs to code that runs after `Open`.

Something else in `Configure` can still lead back to it, as a query with a context does. `Model.Configure` therefore waits for at most `meta.ConfigureLimit` and then gives the model `ErrBadSchema`, which names it.

## Alternatives

- Find the goroutine that configures the model, to refuse at once: Go gives no supported way to tell goroutines apart.
- Defer every query: one with a context reports its errors where it is written, and that is worth keeping.
