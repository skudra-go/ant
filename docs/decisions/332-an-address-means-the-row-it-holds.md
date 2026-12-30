---
id: 332
title: "An address means the row it holds"
area: tracking
status: active
tags: [Remove, MarkModified, Entry, sort, slices.Delete, relation-slice, address]
issues: []
related: [30, 292]
changed_by: []
code: [internal/track/track.go]
tests: [internal/track/track_test.go, tests/property/regressions_test.go, tests/conformance/change_tracking/rollback_after_test.go]
---

# 332. An address means the row it holds

**In short:** `ant.Remove(ctx, db, &post.Comments[i])` means the row whose key is in that element, though the element's address was another row's before.

## Decision

Decision 292 moves the entry of the row that is in the memory to its address, if the address belongs to another row's entry. It left two cases:

- The row that is there now has an instance somewhere else that still holds it, as when a child is taken out of one slice and another moves into its place. The entry of the address was used then, and `Remove` deleted the row that used to be there.
- The row that had the address moved too, as when a slice is sorted. Its entry went to a private copy, and an edit made at its new place failed the save with "was put into a relation without being loaded".

In the first case, the entry of the row in the memory is now the answer. In the second, the other entry takes the address that became free if its row is there, and a private copy is marked as one, so that a save looks for its row in the relation.

This holds for elements of a relation. If the key of an entity that stands alone is edited to another row's key, the entry of its address is used as before, so the edit of a key is still refused.
