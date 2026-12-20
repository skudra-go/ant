---
id: 243
title: "A filter may read through relations, its own model's too"
area: queries
status: active
tags: [Filter, HasOne, Has, HasNone, SumRelated, CountRelated, Lazy, Aliased, alias, recursion, self-reference]
issues: [563, 564]
related: [40, 225]
changed_by: []
code: [qb/qb.go, dialect/render.go, query_builder.go, query_expr.go, write_upsert.go, write_merge.go]
tests: [tests/conformance/lifecycle/relation_filters_test.go, qb/aliased_test.go]
---

# 243. A filter may read through relations, its own model's too

**In short:** A relation subquery that has the name of one around it is renamed as it is put there, and a model's filter is not applied again inside its own condition.

## Decision

**Names.** Decision 225 names a relation's subquery by the depth of the conditions the caller nested. A model's filter is built on its own, when the statement is written, and starts at depth one again. So with a filter `HasOne(&Members.Org)`, `Has(&Orgs.Members)` put an `ant_related` inside an `ant_related`, and its join condition compared the inner table with itself. PostgreSQL and SQL Server refused it, and the other three looked the column up outside and gave the right rows (#563). An aggregate of related rows, such as `SumRelated`, had no depth either, and inside a `Has` it was not correlated with the subquery's row at all.

`qb.Aliased` is where columns of an outer table are moved to its alias, so it is where a clash can be seen: the columns from outside still name their table, and the subquery's own already name its alias. A relation's subquery that has the alias itself is now renamed there, to `ant_related_f1` and so on, with every column that is its own, the filters built later included. This holds at any depth, whoever wrote the levels. `qb.Subquery` carries the `Relation` flag that `qb.Exists` has, so that aggregates are reached too. SQL with no clash is unchanged.

**Recursion.** A filter through a relation to its own model read the model, which has the filter, without end: the query never returned (#564). So did two models whose filters read each other. `qb.Lazy` has a `Key` that says which filter it is, and the renderer writes a filter met inside its own condition as true. The model's other filters still apply there. A filter of folders on their parent looks at the parent and not at the parent's parent.

## Rejected alternatives

- `Open` refusing such a filter: it runs per request, so `Open` cannot see what it reads, and "hide what is in an archived folder" is a fair thing to ask.
- A limit on depth with an error: the rule would depend on a number, and a filter on its own model would always fail.
- A counter for names, kept by the renderer: by then a column from outside and one of the subquery's own both name `ant_related`, and cannot be told apart.
