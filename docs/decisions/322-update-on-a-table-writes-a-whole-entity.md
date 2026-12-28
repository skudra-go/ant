---
id: 322
title: "Update on a table writes a whole entity"
area: writes
status: active
tags: [api, Update, Table, whole-entity, PUT, ErrNotFound, ErrZeroKey, writeonly, rules]
issues: [814]
related: [96, 110, 120, 150]
changed_by: []
code: [table.go, track_unit.go, query_plan.go, lifecycle_hooks.go]
tests: [tests/features/writing/update_entity_test.go, tests/conformance/writing/update_whole_test.go]
---

# 322. Update on a table writes a whole entity

**In short:** `db.Users.Update(ctx, user)` writes every column of an entity to the row with its key, with no session. It is the counterpart of `Insert(ctx, user)`, for a PUT handler or a generic repository.

## Decision

A `Repo[T]` over `*ant.Table[T]` had `Find`, `All`, `Insert` and `DeleteByID`, and no body for its `Update` (#814): `UpdateMany` wants the columns named, and `MarkModified` wants a session, so the `*DB` as well.

`Update` runs in the unit of work that `SaveChanges` and `Insert` use, so rules, hooks, observers, versions and `Touch` work as they do there. It differs where the entity may never have been loaded:

- **Every column is written, zeros included.** The entity is the whole new row. A write that skipped zeros could not clear a field, and would not say so.
- **What the entity can't know is left alone.** No read fills a `writeonly` field, so the empty password hash of a loaded user is not the row's, and writing it would lock the user out. Its zero is skipped, and so are its rules, in `SaveChanges` as well. `CreatedAt` and immutable fields are never written, and are read back if the entity holds none, as a handler sends the entity back.
- **A row that is not there is `ErrNotFound`**, a 404, and `ErrConcurrency` is kept for one that is there with another version. `SaveChanges` returns `ErrConcurrency` for both, since it loaded the row.
- **Soft-deleted rows are not found.** `SaveChanges` may update one it loaded. Here the entity of a request holds no `DeletedAt`, and writing that would bring the row back.
- **A generated key that is zero is `ErrZeroKey`.** The key comes from the path, and forgetting to copy it is the usual slip. As a 404 it would look like bad data.
- **Relations are ignored**, as `InsertOnly` ignores them. A body with no posts must not delete the posts.
- **A version or `UpdatedAt` token the entity carries is checked.** A zero one is not known. A token the application writes itself is not checked, since the entity may already hold its new value.

## Alternatives

- **`Save`, which inserts or updates.** GORM's `Save` turns a wrong key into a new row. `Upsert` does that here, and says so.
- **Only document the three lines with `MarkModified`.** They need the `*DB`, which a repository over a table does not have.
- **Skip zero fields.** It suits a PATCH and surprises a PUT. A PATCH names its columns with `ant.Set`.
