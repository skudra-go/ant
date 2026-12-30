---
id: 342
title: "A new key beats an emptied pointer, and a slice beats a copy's pointer"
area: tracking
status: active
tags: [foreign-key, navigation, move-child, unlink, PUT, SaveChanges, untracked]
issues: []
related: [32, 111, 156]
changed_by: []
code: [track_unit.go]
tests: [tests/conformance/change_tracking/moved_rows_test.go, tests/features/change_tracking/probes_test.go]
---

# 342. A new key beats an emptied pointer, and a slice beats a copy's pointer

**In short:** An emptied pointer to a parent unlinks a row only if its foreign key wasn't changed too. A row put into a parent's slice belongs to that parent, whatever the pointer that came with the copy says.

## Decision

A row says who its parent is in up to three places: its foreign key, its pointer, and the slice of a parent. Decision 32 settled two disagreements. Two more lost data with no error:

- **A new key and an emptied pointer.** `*task = body`, with `task.Owner` loaded and a new `OwnerID` in the body, left the task with no owner: the emptied pointer unlinked it. A key that differs from the stored one was set on purpose, and a body rarely holds the parent itself, so the key stays. With the key as it was, an emptied pointer still unlinks.
- **A slice and the pointer of a copy.** `to.Children = append(to.Children, *child)`, with `child.Parent` loaded, left the child where it was. The slice set the key, and then the pointer in the copy, which names the parent the copy was read with, set it back. For a row the tracker doesn't know, the slice it was put into has the say. The pointer is then recorded as it is, so the next save doesn't take it for a change.

For a tracked row nothing changes: a pointer set to another parent is a change, and the one it was loaded with is not.

## Rejected

- An error when they disagree. In both cases one of the two is only left over, and the program would have to clear it for no reason of its own.
- Clearing or updating the pointer in the copy. The save writes keys and what the database fills in, and no pointers.
