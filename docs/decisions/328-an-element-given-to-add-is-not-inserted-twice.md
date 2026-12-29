---
id: 328
title: "An element given to Add is not inserted twice"
area: tracking
status: active
tags: [Add, SaveChanges, relations, slices, append, ErrAddedTwice]
issues: [729]
related: [273]
changed_by: []
code: [track_unit.go, errors.go, internal/meta/meta.go]
tests: [tests/conformance/change_tracking/added_element_test.go]
---

# 328. An element given to Add is not inserted twice

**In short:** a save that would insert a new element of a tracked parent's slice once for the slice and once for an `Add` of its old address returns `ErrAddedTwice` and writes nothing.

## Decision

`Add` tracks an address. An `append` that grows the slice copies its elements to another one, and the save finds new children in the slice by itself, so it inserted the same child twice with no error. The child has no key yet, so nothing says that the two are one row.

A save now compares each new element with the added entities that have no key and that no relation holds. If every value is the same, apart from a foreign key to the parent that one of them lacks, it returns `ErrAddedTwice`. The message says to leave out the `Add`.

Two cases need no error:

- With a key that the application chose, the key says which row it is. If the values are the same too, the element takes over the entry.
- `slices.Delete` clears the memory at the end of a slice. An added entity with no value in it, in the spare memory of a tracked parent's slice, is left out of the save.

An element that was edited after it moved differs from the added copy, and both are inserted. The comment on `Add` says so.

## Alternatives

- Let the element take over whenever the values are the same: two rows with the same values may be what the application wants, and one would be lost without a word.
- Refuse `Add` on an element of a tracked parent's slice: `Add` would have to look through every tracked parent each time, which makes adding many entities quadratic.
