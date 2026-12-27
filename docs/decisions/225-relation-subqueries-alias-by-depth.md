---
id: 225
title: "A relation subquery names its table by depth"
area: queries
status: amended
tags: [relations, Has, HasOne, subquery, alias, postgres]
issues: [536]
related: [37]
changed_by: [243, 311]
code: [query_cond.go, query_expr.go, qb/qb.go]
tests: [relation_nested_test.go, qb/aliased_test.go]
---

# 225. A relation subquery names its table by depth

**In short:** Relation subqueries alias their inner table as `ant_related` at depth one and `ant_related_<n-1>` at deeper nesting, and `qb.Aliased` walks into relation `EXISTS` subqueries while leaving plain subqueries untouched.

> **Amended.** A subquery whose name is taken by one around it is renamed, as a filter's or an aggregate's is, whose depth nothing counts (decision 243).
> Ordinary subqueries also follow an outer alias when it is not hidden by a local binding (decision 311).

## Decision

When a relation condition (`Has`, `HasOne`, `HasNone`) is nested inside another, naming every level's inner table `ant_related` causes the inner correlation to refer to the enclosing table's unaliased name, which is no longer in scope once the outer relation aliases that table (#536). Tracking nesting depth on `Cond` lets a depth-one relation keep `ant_related` while each enclosing level at depth `n > 1` uses `ant_related_<n-1>`, giving every level a distinct alias to correlate against.

To rewrite the inner subquery's outer reference to that alias, `qb.Exists` carries a `Relation` flag set only by relation conditions. `qb.Aliased` descends into `Where` on a marked `Exists` so its correlation follows the enclosing level's alias, while leaving unmarked `Exists` and other nested `SELECT` nodes unchanged.
