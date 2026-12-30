---
id: 341
title: "A save goes from a parent to what it holds"
area: tracking
status: active
tags: [SaveChanges, slice, element, append, slices.Delete, orphan, composite-key, shared-key, HasOne, replaced-entity, TrackGraph]
issues: []
related: [30, 111, 149, 332]
changed_by: []
code: [track_unit.go, track_graph.go]
tests: [tests/conformance/change_tracking/moved_rows_test.go, tests/conformance/keys_and_identity/shared_key_child_test.go, tests/property/graph_test.go]
---

# 341. A save goes from a parent to what it holds

**In short:** A save matches the relations of an entity only after those of the parent whose slice holds it, and at the address where that slice has it. A row is found by its whole key, with the part that is its parent's filled in, and a struct put in place of a loaded row with the same key is an edit of that row.

## Decision

A save compares what a relation holds with what it held when it was loaded. It did so for the tracked entities in the order they were tracked, each at the address it was tracked at. A nested `Include` reads the rows of the lowest level first, so an element was often compared before the slice that holds it was looked at. Its old address can by then hold something else:

- After `slices.Delete`, its neighbor or nothing. The save took the element's own children for removed and deleted them: taking a folder out of its parent's slice deleted the pages of the folder.
- After an `append` that moved the slice, the element as it was. An edit to what the element holds was not seen, and was lost.

Entities that don't live in a slice are matched first, then the elements their slices hold, and so on down. An element that no known parent holds comes last, and one whose memory holds another row is not compared at all.

A new parent counts as a holder also when it is reached only through another new one, as the save writes both. The search for rows that moved runs only when a relation misses one.

**That search goes by live memory too.** It starts at the entities that own their address and follows what they hold. An element's old address counts only if no relation holds its row. Go leaves the old array of a slice whole when an `append` or `slices.Concat` makes a new one, so the element there still held a line that was cut out since, and the save took the line for one that is kept.

A row removed after it moved to another parent is deleted, also when that parent is removed. It was unlinked, as a row that leaves its parent is.

**Rows with a key of their parent's.** A line decoded as `{Number: 1}` into `order.Lines`, whose key is (OrderID, Number), was compared with the key (0, 1), found nowhere, and inserted before the stored line was deleted, which the database refused. The parent's part is now filled in before rows are compared, by `TrackGraph` too. It is taken back if the save fails, and by `HasChanges`, which changes no entity.

**A row whose key is its parent's** (`Profile.UserID`), given to a stored parent, doesn't say whether it is new: it has the same key either way. If the save filled the key in, the row is new and is inserted. If the application gave it, as in `user.Profile = &Profile{UserID: user.ID}`, the save looks for the row, inserts it if there is none, and otherwise treats it as any stored row put into a relation. Such a row was taken for a stored one, and since its key is its only link to the parent, no statement was left that would have missed it: the save wrote nothing and returned no error.

**A has-one replaced by a struct with the same key.** `user.Profile = &Profile{ID: id, Bio: "new"}` saved nothing and returned no error. As for an element of a slice, the entry of the row goes to the new struct, whose values are saved. That includes the zero ones. A struct with another key, or none, still replaces the row (decision 149).

**What a removed parent holds is not written again.** A tracked child can still point at a parent that an earlier save deleted, and the walk reaches the parent through that pointer. The parent then looked new, so its own children were saved with a key that is gone, and every later save of the session failed on the foreign key. The child's entry remembers that the parent it points at was deleted, until the pointer changes. A rollback takes that back with the rest.

**An element of a slice that wasn't loaded** is matched by its key as well once a save wrote it. Taking it out of the slice says nothing about the row, as before, but no longer makes later saves fail with `ErrKeyChanged`.

## Rejected

- Treating the rows a save put into an unloaded slice as all it holds. A program that fills `parent.Items` with one batch after another would delete each batch with the next.
- Inserting every such row without looking. One that is stored, and was put there to complete the graph, is accepted today, and the insert would be refused by its key.
- Reading the loaded rows again before the save. The tracker knows enough, and a save would cost a query for each relation.
