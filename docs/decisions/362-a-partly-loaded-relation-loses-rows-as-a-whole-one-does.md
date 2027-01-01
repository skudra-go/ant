---
id: 362
title: "A partly loaded relation loses rows as a whole one does"
area: tracking
status: active
tags: [Include, Omit, Column, NoTracking, SaveChanges, relations, orphan, unlink, tracking]
issues: [837]
related: [33]
changed_by: []
code: [relation_include.go, track_unit.go, internal/track/track.go]
tests: [tests/conformance/change_tracking/partial_relations_test.go]
---

# 362. A partly loaded relation loses rows as a whole one does

**In short:** An include with `Omit`, `Column` or `NoTracking` doesn't track its rows, but the tracked parent knows which it held, so taking one out deletes or unlinks it on save.

## Decision

Rows that an include loads with some columns, or with `NoTracking`, are not tracked, since a zero value there may be a column that wasn't read. The parent didn't note them either. So taking one out of its slice saved nothing and gave no error, while the same code without `Omit` deleted the row (#837). Now the tracker notes their keys, and the relation is the same list of rows however much of them was read. Edits to the fields of such a row are still not saved.

A row that left is read whole before it is deleted or unlinked, so its hooks, interceptors and observers see what they would after a full include. If it is gone by then, or has another parent, it is left alone.

A belongs-to pointer that is cleared unlinks as well. An include whose rows don't have their key notes nothing.

## Rejected alternatives

- **An error that says to load the rows whole.** It is right for an edited field, which can't be told from a column that wasn't read. Which rows a relation holds is known.
- **Deleting by key alone.** `BeforeDelete` and the observers would get an entity with nothing but its key.
