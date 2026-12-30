---
id: 331
title: "A rollback puts back what the save wrote to memory"
area: tracking
status: active
tags: [SaveChanges, InTx, rollback, foreign-key, UpdatedAt, version, relation-slice]
issues: []
related: [30, 93, 292]
changed_by: []
code: [track_unit.go, internal/track/track.go]
tests: [tests/conformance/change_tracking/rollback_after_test.go, tests/property/regressions_test.go, tests/property/tracker_test.go]
---

# 331. A rollback puts back what the save wrote to memory

**In short:** after a rollback, the foreign keys and relation values that a save wrote into entities are as they were, and an entry keeps its row unless the row was new.

## Decision

A save writes into the entities: the foreign key of a child whose parent changed, the values a relation's `Where` asks for, and the type of a polymorphic one. A rollback took back keys, versions and times, but left those. Two things went wrong at the next save:

- A child that was moved to another parent, rolled back, and moved back again kept the other parent's key. It looked like a key the application had set, so the child was saved under the wrong parent.
- A new child kept the key of a parent whose insert was rolled back.

The unit of work now keeps the first value a field had, before it replaces it, and puts that back.

The rollback also decided whether an entry was still of a row by looking at the entity's key. After `slices.Delete` the memory is empty, so the entry lost its row. The next save then took the empty values as an edit and wrote them over the row. Now only an entry that is new again lets go of its key.

## Alternatives

- Copy every entity before a save: most saves commit, and a copy of each row would cost more than the save's own work.
