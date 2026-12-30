---
id: 292
title: "A mark belongs to the row, not to its address"
area: tracking
status: amended
tags: [Remove, MarkModified, Detach, Entry, SaveChanges, slices.Delete, relation-slice, relocate, address]
issues: [716]
related: [149, 273]
changed_by: [332]
code: [internal/track/track.go, track_entry.go, track_unit.go]
tests: [tests/features/change_tracking/remove_element_test.go, internal/track/track_test.go, tests/property/tracker_test.go]
---

# 292. A mark belongs to the row, not to its address

**In short:** `ant.Remove(ctx, db, &post.Comments[i])` deletes the row that the element held when it was called, whatever the slice does before the call or after it. `MarkModified`, `Detach` and `Entry` follow the row in the same way.

> **Amended.** Decision 332 covers a row that has another instance, and rows that trade places, as in a sorted slice.

## Decision

The tracker finds an entry by the address of its entity, and the elements of a relation slice change address: `slices.Delete` shifts the ones behind it, and `append` can move them all. `SaveChanges` matches them by key first, but marks were set and read by address alone. `Remove` followed by `slices.Delete`, which is how one takes a child out, left the mark on the address, where the next child had moved, and deleted that child (#716).

- **When a mark is set**, `At` looks at the key in the memory. If the address belongs to the entry of another row, the entry of the row that is there now is moved to it first.
- **When a save moves an entry** to an address that a removed row had, the removed row's entry goes to a private copy of its row, and is deleted by the key it was loaded with. `Restore` did this already for a removal that a rollback brings back.
- **When a save starts**, a removed entry whose memory holds another row, or a new one, goes to a private copy in the same way. So a row appended where the removed one was is inserted.
- An element that a save inserted counts as one of its slice, as a loaded one does.
- An element that moved keeps the changes to its own relations: they are matched at its new address, once.

An address that still holds its row is left alone, so two instances of one row stay apart, as before. A slice's old array, which an `append` left behind, is such an address.

## Alternatives

- **Finding an entry by key only.** Two instances of one row, as with a loaded pointer and a slice element, each have an entry and their own changes.
- **An error when a mark's address holds another row.** The call is clear about which row it means, and it is the usual way to write it.
