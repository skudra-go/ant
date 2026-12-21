---
id: 204
title: "An upsert on a discriminated model updates only its own kind's rows"
area: writes
status: amended
tags: [Upsert, InsertMany, InsertFrom, WithConflict, OnConflict, Discriminator, DoUpdate, Set, on-conflict, on-duplicate-key]
issues: [391]
related: [89, 91, 170]
changed_by: [229]
code: [write_upsert.go, model_config.go, internal/meta/meta.go]
tests: [tests/conformance/writing/upsert_discriminator_test.go]
---

# 204. An upsert on a discriminated model updates only its own kind's rows

> **Amended.** Decision 229 gives `Merge` the same guard, and the model's other filters (#458).

**In short:** when a conflict lands on a row of another model that shares the table by a discriminator, the conflict's update leaves that row alone. The upsert reports that it wrote nothing, and reads back nothing, as if its own kind had no such row.

## Decision

Two models that share a table by a discriminator (`Discriminator`) are each read only through their own kind. An upsert's conflict update is a write to the same table, so it takes the same condition: the model's discriminator. Without it, an upsert of a dog whose ID is a cat's row would overwrite that cat, including its kind.

ant adds the discriminator's condition to the conflict's `WHERE`, as `ownKind` does, on every database whose upsert takes one. On MySQL and MariaDB, whose `ON DUPLICATE KEY UPDATE` takes no `WHERE`, `guardSet` moves the conditions into each assignment as a `CASE`, so an assignment keeps the stored value unless the condition holds. The same guard applies to a custom `Set` and to `InsertMany` and `InsertFrom` with `WithConflict`. The read-back after an upsert also filters to the model's own kind.

The discriminator's filter is named by the constant `meta.DiscriminatorFilter`, so `ownKind` finds it without matching a string.

Rejected: leaving the update unguarded and documenting that the caller must avoid conflicts across kinds. Every query of a discriminated model already reads only its own rows, so an upsert that could write another kind's row would break that promise silently.

[Decision 229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) closes the same gap for `Merge` (#458) by guarding each matched action, so a key held by another kind cannot trigger an insert.
