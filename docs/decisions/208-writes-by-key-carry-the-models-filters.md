---
id: 208
title: "Writes by key carry the model's filters"
area: tracking
status: active
tags: [global-filter, tenant, SaveChanges, Upsert, InsertMany, ErrConcurrency, security]
issues: [397]
related: [39, 204]
changed_by: []
code: [track_unit.go, write_upsert.go, model_config.go]
tests: [tests/conformance/lifecycle/tenant_writes_test.go, tests/conformance/writing/upsert_discriminator_test.go]
---

# 208. Writes by key carry the model's filters

**In short:** SaveChanges' updates and deletes, the parent touch, and an upsert's update add the model's global filters, all but the soft delete, to their WHERE, so a key from a request body cannot change or delete a row the model's queries cannot see.

## Decision

Decision 39 put filters on every query, and `DeleteByID` and bulk writes carry them, but `SaveChanges` built its statements from the key alone. A handler that attaches a request body and saves it then wrote by whatever key the client sent: tenant 8 updated or deleted tenant 7's row, and an `Upsert` on a column unique across tenants moved tenant 7's row to tenant 8 (#397).

The filters now go on those writes, as decision 204 already did for the discriminator on an upsert:

- **SaveChanges:** an update or delete of a row the filters hide affects no row, and returns `ErrConcurrency`, as for a row that is gone. The touch of a parent's `UpdatedAt` is filtered the same way.
- **Upsert and InsertMany with WithConflict:** the conflict update carries the filters, so a conflict on a hidden row writes nothing, and `Upsert` reports `false`.
- **The soft delete is left out.** A write by key may still update a soft-deleted row, which is how it behaved before, and a hidden row is not a stale one.
- A filter that fails, such as a tenant filter with no tenant in the context, fails the write, as it fails a query.

Inserts are not filtered: an insert has no row to hide. `InsertMany` runs no hooks, so a `BeforeInsert` that stamps a tenant does not run there; its doc comment says to set the column on each row.

## Rejected alternatives

- Returning `ErrNotFound` for a hidden row was rejected: `SaveChanges` already reports a row that is not there as `ErrConcurrency`, and a different error would tell a client that the key exists for another tenant.
- Applying the soft-delete filter too was rejected: it would break saving an entity loaded `WithDeleted`.
