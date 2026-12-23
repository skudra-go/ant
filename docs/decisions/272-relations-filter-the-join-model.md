---
id: 272
title: "Relations filter the join model"
area: relations
status: active
tags: [ManyToMany, HasManyThrough, HasOneThrough, Include, Has, Link, Unlink, SyncLinks, Toggle, SaveChanges, soft-delete, Filter, ErrConcurrency, ErrReadOnly]
issues: [633]
related: [40, 44, 64, 182, 208, 243]
changed_by: []
code: [model_config.go, model_schema.go, query_builder.go, query_cond.go, relation_include.go, relation_pivot.go, track_unit.go, dialect/render.go]
tests: [tests/conformance/relations/many_to_many_model_test.go, tests/conformance/relations/link_filtered_test.go, dialect/render_test.go]
---

# 272. Relations filter the join model

**In short:** A link counts only if it passes the join model's global filters, including soft delete, and linking a pair again restores the row that was deleted.

## Decision

Apply the join model's filters in typed relation loads, joins, predicates, and aggregates. A limited Include filters join rows before numbering each parent's rows. Filters use the statement's context. Ignoring filters on the owner or target does not switch off the intermediate model's filters.

A through relation uses the model named by its middle field, even without a `Table` field for that model in the context. A string-named pivot resolves against the context's models by schema, table, and both key columns. With more than one match and any filters, Ant returns `ErrBadSchema` rather than choosing which filters to apply: at open time for known relations, or when a query uses a relation introduced later. A model-less pivot has no filters.

Apply the filters before aliasing the join source, so an `Exists`, `InSub`, or scalar subquery in a filter can still refer to the join row by its qualified name.

A join table with nothing to filter is still joined by its name: `qb.Source` with both a `Table` and a `Sub` is written as the table when the conditions of `Sub` leave none.

## Writes

A hidden row links nothing, but its unique pair (decision 182) kept `Link` from adding another, and `Link` returned nil. `Link`, `SyncLinks`, `Toggle` and a tracked save now insert as before, then read the pairs through the filters, in one transaction:

- A pair whose row was only soft-deleted is restored, as `Query.Restore` does, and keeps its other columns. Of several deleted rows, the last one deleted comes back.
- A pair that another filter hides, whether its row was there or was just inserted, returns `ErrConcurrency` and links nothing. That is what a write to a hidden row returns (decision 208), and it says nothing about whether the row is another tenant's.
- `Unlink`, and the removing half of `SyncLinks` and `Toggle`, leave hidden rows alone. They still delete a visible row rather than mark it, as before.

A join table whose model has no filters costs no extra statement.

The link functions refuse a through relation with `ErrReadOnly`, as decision 64 says: its join rows are a model's own, and `Unlink` of a post from a country deleted the user between them.

## Rejected

- Inserting a new row beside a deleted one. The unique key on the pair forbids it, and the columns of the old row, such as a role, would be lost.
- Restoring nothing and returning an error for a deleted pair. Ending a membership and starting it again is ordinary, and every caller would have to handle it.
