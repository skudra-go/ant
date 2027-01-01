---
id: 364
title: "A touch moves the parent's version"
area: tracking
status: active
tags: [Touch, version, optimistic-concurrency, ETag, ErrConcurrency, UpdatedAt, relations, SaveChanges]
issues: [904]
related: [80, 110, 208]
changed_by: []
code: [track_unit.go, model_config.go]
tests: [tests/conformance/change_tracking/touch_version_test.go, tests/conformance/change_tracking/touch_test.go]
---

# 364. A touch moves the parent's version

**In short:** A child's write with `Touch` counts as an edit of the parent, so it moves the parent's version on as well as its `UpdatedAt`, once for each save.

## Decision

`Touch` set the parent's `UpdatedAt` and left its version, so an `ETag` made from the version stayed the same, and a client kept its cached article with the old comment (#904). A touch says that the parent changed, and the version counts its changes, so both move. A parent with a version and no `UpdatedAt` is touched too.

- **Once for each save.** A parent that the save writes itself has its new version from that write, and a touch adds none. An article inserted with its comments has version 1.
- **The session knows.** The entities it holds of the parent get the new version, and a rollback takes it back, so the next save of a parent does not fail over the program's own comment.
- **A touch never conflicts.** It moves the stored version on whatever that is, so two people can comment at once. If the row isn't the one the session loaded, its entity keeps the old version.
- **A save of the parent can.** An article loaded before someone else wrote a comment is stale, and saving it is `ErrConcurrency`. A model that wants the one without the other leaves out `Touch`, or the version.

## Rejected alternatives

- **Leaving the version, and saying to make the `ETag` from `UpdatedAt`.** The row would have two answers to whether it changed.
- **An option on `Touch`.** Nobody has asked to touch a versioned parent without moving its version.
