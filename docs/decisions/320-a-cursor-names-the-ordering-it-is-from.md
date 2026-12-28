---
id: 320
title: "A cursor names the ordering it is from"
area: queries
status: active
tags: [After, cursor, paging, keyset, ErrCursor]
issues: [813]
related: [171, 275, 294]
changed_by: []
code: [query_cursor.go, query_paging.go]
tests: [tests/features/performance/paging_test.go]
---

# 320. A cursor names the ordering it is from

**In short:** a cursor carries a short sum of its ordering: the columns, their directions and where their NULLs go. `After` returns `ErrCursor` for a cursor from another ordering. One from before this has no sum and is read as it was.

## Decision

A cursor held only the values of the ordering columns, so a query with another ordering of the same types took it and started its page at a meaningless place, with no error (#813). An API that takes `?sort=` and `?cursor=` meets this when a client changes the sort and keeps the cursor. The handler answers 400 for `ErrCursor`, which never came.

The key that `After` adds to every ordering is part of the sum, so `OrderBy(&Posts.Title)` and `OrderBy(&Posts.Title).ThenBy(&Posts.ID)` share their cursors. The table is not part of it: the same rows can be read through a view or `From`. Conditions are not either, since a place in an ordering means the same whatever the filter.

A cursor was a JSON array and is now an object, which tells the two apart. Renaming an ordering column ends the cursors made before the rename. While a deploy runs, an instance of an older version answers a new cursor with `ErrCursor`.

## Alternatives

- **The column names in the cursor as they are.** They would be in links, for anyone to read.
- **Refusing a cursor with no sum.** Cursors are in links and in clients, and those still mark the right place.
