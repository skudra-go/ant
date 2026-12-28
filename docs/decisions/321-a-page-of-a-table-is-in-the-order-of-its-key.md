---
id: 321
title: "A page of a table is in the order of its key"
area: queries
status: active
tags: [api, Page, After, Table, paging, ErrNoKey]
issues: [814]
related: [143, 230]
changed_by: []
code: [table.go]
tests: [tests/features/performance/paging_test.go, tests/conformance/performance/table_page_test.go]
---

# 321. A page of a table is in the order of its key

**In short:** `db.Users.Page(ctx, 1, 20)` and `db.Users.After(ctx, cursor, 20)` work on a table. Both go in key order, and a model without a key returns `ErrNoKey`.

## Decision

`OrderBy`, `Where`, `All` and `Count` are methods of a table, so people write `db.Users.Page(ctx, 1, 20)` first, and it didn't compile (#814).

`Query.Page` leaves the ordering to the caller, and says that pages may overlap without one. On a table there is no place to give it, so a plain forward would make the shortest call the one that repeats and skips rows. `Table.Page` orders by the key, as `After` and `ChunkByKey` do.

`db.Users.Query().Page(...)` has no ordering, as before. A query can be `Distinct`, grouped by `Column` or read from another query, where a key it doesn't select can't order it.

## Alternatives

- **Unordered pages for a model without a key.** They work on small tables and lose rows on large ones, with no error. `OrderBy(...).Page` is there for a view.
