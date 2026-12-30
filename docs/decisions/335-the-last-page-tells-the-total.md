---
id: 335
title: "The last page tells the total"
area: queries
status: active
tags: [Page, Count, paging, round-trips, SkipLocked]
issues: []
related: [143, 321]
changed_by: []
code: [query_paging.go]
tests: [tests/features/performance/paging_test.go, tests/property/query_checks_test.go]
---

# 335. The last page tells the total

**In short:** `Page` reads the rows first, and counts them with a second query only when the page does not say how many there are.

## Decision

`Page` ran `COUNT(*)` and then read the page. When a page has fewer rows than it asked for, it is the last one, and the total is what came before it plus what it holds. Many lists in an application fit on one page, filtered ones above all, and each of them cost a round trip and a count that told nothing new.

It still counts when the page is full, when it is empty and not the first, and when the query locks rows, since `SkipLocked` leaves rows out of a page that the total includes.

The total and the rows of a last page now come from one statement, so they always agree. With two, a row inserted in between was counted and not shown.

## Rejected alternatives

- **`COUNT(*) OVER ()` in the page's own query.** It makes the database read every matching row for each page, and says nothing on a page past the end.
- **Running both queries at once on two connections**, as Bun does. It takes two of the pool's connections per request, which a pool under load does not have to spare, and can't be done in a transaction.
