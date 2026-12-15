---
id: 226
title: "Upsert and Merge keep soft deletes, and Merge keeps to its model's rows"
area: writes
status: active
tags: [Upsert, InsertMany, WithConflict, Merge, DeletedAt, soft-delete, Discriminator, filters]
issues: [380, 458]
related: [80, 119, 124]
changed_by: []
code: [write_upsert.go, write_merge.go]
tests: [tests/conformance/writing/upsert_test.go, tests/conformance/writing/merge_test.go]
---

# 226. Upsert and Merge keep soft deletes, and Merge keeps to its model's rows

**In short:** An upsert's default update leaves `DeletedAt` out, so it no longer brings a soft-deleted row back. `Merge`'s matched clauses get the model's filters (discriminator, soft delete, global filters), and its `Delete` is a soft delete for a model with a `DeletedAt` field.

## Decision

A sync that upserts a feed by SKU revived every product the shop had deleted: the default update wrote every updatable column, the entity's zero `DeletedAt` among them (#380). `DeletedAt` now joins the key, the constraint's columns, `CreatedAt` and the version in being left out of the default update; `DoUpdate(ant.F(&X.DeletedAt))` restores a row on purpose. `InsertMany` with `WithConflict` and `InsertFrom` build their update from the same clause.

`Merge` applied none of the target model's filters, so a merge through `Dogs` renamed and deleted cats on the shared table (#458), updated soft-deleted rows, and its `Delete` removed soft-deleted models' rows for good (#380). Each matched clause now ANDs the model's filters into its condition, which keeps it to the rows the model's queries see. They go into the clause, not `ON`: in `ON`, a deleted or other kind's row would count as not matched, and `WhenNotMatched` would insert it again, against the same key. `Delete` on a soft-deleted model sets `DeletedAt`, as `Query.Delete` does, and `UpdatedAt` and the version with it.

## Consequences

- An upsert of a soft-deleted row still updates its other columns, and the row stays deleted; with a partial unique index (`WHERE deleted_at IS NULL`) the upsert inserts a new row instead, as decision 124 says.
- A merge's matched rows that a filter hides are left as they are, and no clause runs for them.
- A hard delete through `Merge` on a soft-deleted model needs raw SQL; `Query.ForceDelete` covers the plain case.
