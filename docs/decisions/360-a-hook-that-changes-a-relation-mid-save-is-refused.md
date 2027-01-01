---
id: 360
title: "A hook that changes a relation mid-save is refused"
area: hooks
status: active
tags: [hooks, BeforeInsert, AfterInsert, SaveInterceptor, Saving, relations, SaveChanges, Insert, unit of work]
issues: [835]
related: [47, 123]
changed_by: []
code: [track_hooked.go, track_unit.go, internal/meta/meta.go]
tests: [tests/conformance/lifecycle/hook_relations_test.go]
---

# 360. A hook that changes a relation mid-save is refused

**In short:** A save plans its rows before its hooks run, so a hook or interceptor that adds, moves or drops a row of a relation being saved gets an error, and the save rolls back.

## Decision

A `BeforeInsert` that appended a child lost it without a word, and the append could move the slice, so the keys of the other children went to memory the entity no longer held and the next save inserted them again (#835). Now the unit notes what the relations hold before the first hook, and compares after each Before hook and once more before the commit. A save with no hook, no `SaveInterceptor` and no `Events.Saving` notes nothing.

These are still fine, since none of them loses a row:

- loading a relation in a hook, with the hook's ctx;
- writing a row of its own with that ctx;
- changing the fields of a row in place;
- a new row that an After hook puts into a relation that was empty: it waits for the next save, as the fields that the hook sets do (decision 123);
- any relation under `InsertOnly` or `Table.Update`, which don't follow relations.

## Rejected alternatives

- **Saving what the hook added.** The plan would have to be made again in the middle of a save: its batches, the order of its tables, its links and its join rows. The new rows have hooks of their own, which can add more.
- **Leaving Before hooks' rows to the next save.** An `Insert` has no next save, so the row would be lost just as silently.
