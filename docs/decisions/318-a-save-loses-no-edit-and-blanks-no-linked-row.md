---
id: 318
title: "A save loses no edit of a row without a key, and blanks no linked row"
area: tracking
status: active
tags: [SaveChanges, NoKey, ErrNoKey, many-to-many, stub, Include, HasChanges, data loss]
issues: []
related: [93, 156, 273]
changed_by: []
code: [track_unit.go, internal/track/track.go]
tests: [tests/conformance/change_tracking/lost_edits_test.go]
---

# 318. A save loses no edit of a row without a key, and blanks no linked row

**In short:** `SaveChanges` returns `ErrNoKey` for a changed row of a model without a key, where it returned nil and wrote nothing, and a many-to-many element with only its key set links the row as it is, also when the row was linked before.

## Decision

**A model without a key.** A session didn't track its rows, so an edit of one was dropped and `SaveChanges` returned nil. A session now tracks them by address and keeps their values, as it did already for one it inserted. A changed one is `ErrNoKey`, naming the model and the field, before anything is written. A row that was only read costs its snapshot and is in nobody's way. A read-only model, as a view is, is not tracked, and neither are the elements of a relation's slice: without a key, an element that moved can't be told from one that changed.

**A many-to-many element with only its key.** `post.Tags = []Tag{{ID: 1}, {ID: 9}}` is how a handler sets the tags a form sent. Tag 9 was linked. Tag 1, which was linked before, was compared with its loaded row, and every zero in the element was saved as an edit: the tag lost its name on every post that had it. The element now names the row, as one that was never loaded does. An element with any other value set is an edit, as before.

An element set in the place of the loaded one, as `post.Tags[0] = Tag{ID: 1}` does, is still an edit: it is the same memory as `post.Tags[0].Name = ""`, and nothing tells the two apart.

## Not changed

A has-many element with only its key still writes its zero values, if its row was loaded. A child belongs to its parent, and `order.Lines = req.Lines` with a line of `{ID: 3, Quantity: 0}` means the zero.

## Rejected

- Saving a row without a key by all of its old values. Two equal rows would both change.
- An error for a many-to-many element with only its key. It is the plain way to write a set of links.
