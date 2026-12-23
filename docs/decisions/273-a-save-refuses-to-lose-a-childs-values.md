---
id: 273
title: "A save refuses to lose the values of a child that was not loaded"
area: tracking
status: active
tags: [SaveChanges, Insert, relations, ErrNotTracked, Include, TrackGraph, request-body]
issues: [624]
related: [80, 93, 156]
changed_by: []
code: [track_unit.go, internal/track/snapshot.go]
tests: [tests/conformance/change_tracking/unloaded_children_test.go]
---

# 273. A save refuses to lose the values of a child that was not loaded

**In short:** Before it writes, a save compares each existing row put into a has-many or has-one relation without being loaded with the stored one, and returns `ErrNotTracked` if a value set there would not be saved.

## Decision

Of such a row a save writes only the foreign key and the relation's scope (decision 156), so that a zero field doesn't overwrite the row. The other values were dropped with no error, and the session took them for saved: a handler that put the lines of a request body on an order it had loaded without them answered 200 and stored nothing (#624).

The save now reads those rows first, in one query for each model, and returns `ErrNotTracked` naming the row and the fields if a value differs from the stored one. Nothing is written, and the changes stay pending. `Include` before the edit, or `TrackGraph`, saves the values.

- A zero value counts as not given, as in decision 156, so a row with only its key is linked as it is.
- A copy that holds what the row holds, as one read with tracking off, loses nothing and is linked.
- A row the same save writes through a loaded copy is compared with that copy.
- The version and the timestamps are left out: the update checks the version, and ant keeps the timestamps.
- The read runs only for a row that carries values. Loaded children and new ones cost nothing.

A parent, or a many-to-many target, that a save only refers to is not checked. Its row is not written at all, and a copy of it is often old, as from a cache, which is no reason to refuse the save.

## Rejected

- Writing the values that are set. A save would then change some fields and not others by whether they are zero, which is the confusion change tracking avoids.
- An error for any value besides the key. It would refuse a row read with tracking off and moved to another parent, which works and loses nothing.
