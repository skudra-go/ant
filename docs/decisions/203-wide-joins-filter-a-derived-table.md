---
id: 203
title: "Wide joins filter a derived table"
area: queries
status: active
tags: [global-filter, join-on, RightJoinOn, FullJoinOn, tenant, derived-table]
issues: [446]
related: [39]
changed_by: []
code: [query_builder.go]
tests: [tests/conformance/relations/join_filters_test.go]
---

# 203. Wide joins filter a derived table

**In short:** On a RIGHT or FULL join a model's filters wrap its table in a derived table instead of the ON clause, a wide join wraps a filtered root the same way, and INNER and LEFT joins keep filters in ON.

## Decision

Decision 39 puts a joined model's filters in the ON clause so they do not turn a left join into an inner one. On a RIGHT or FULL join the joined side is the preserved one: a filter in ON rejects a row there, and the row comes back anyway with the other side NULL (#446). A soft-deleted or another tenant's joined row leaked into results.

On a wide join (RIGHT or FULL), a model's filters now wrap its table as `(SELECT * FROM t WHERE ...) AS t`, and ON holds only the join conditions, so a filter removes the model's rows whatever the join kind. A wide join can also make the root nullable, so a filtered root derives the same way. INNER and LEFT joins are unchanged: their filters stay in ON, where decision 39 put them. WithDeleted and IgnoreFilters still turn filters off, in a derived table or out of one.

Alternatives rejected: moving the filters to WHERE, which drops the preserved side's rows too and changes the join's meaning; and per-dialect handling, since the derived table is standard SQL on every database ant supports.
