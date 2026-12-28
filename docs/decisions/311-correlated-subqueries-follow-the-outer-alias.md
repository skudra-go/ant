---
id: 311
title: "Correlated subqueries follow the outer alias"
area: queries
status: active
tags: [Exists, InSub, Aliased, correlation, subquery]
issues: [778]
related: [225, 314]
changed_by: []
code: [qb/qb.go, dialect/render.go]
tests: [qb/aliased_test.go, qb/deferred_test.go, tests/conformance/relations/relation_condition_test.go]
---

# 311. Correlated subqueries follow the outer alias

**In short:** A correlation in an ordinary subquery follows the outer row when it gets an alias. A locally bound table still takes precedence.

## Decision

A relation's condition can use `Exists` or `InSub` over an independent model and refer to the candidate related row from that query. Leaving the ordinary subquery untouched made it read the owner instead of the candidate when both rows came from the same table.

Alias rewriting visits ordinary subqueries as well as relation subqueries, including derived sources. A local table or alias that hides the old qualifier keeps its references. A lateral source sees the sources to its left. If a local source would hide the new alias from a moved correlation, it takes a name unused by the subquery's sources and typed references.

Dependency collection also visits `Exists` in expressions. Rendering rejects re-entry into the same deferred condition with `ErrBadSchema`, including for models first used in a join after `Open`.
