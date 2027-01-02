---
id: 230
title: "The core query API changes only by addition"
area: queries
status: amended
tags: [api, compatibility, stability, deprecated, semver, api.txt]
issues: []
related: []
changed_by: [242, 355, 373]
code: [docs/api.txt]
tests: [tests/api/core_test.go]
---

# 230. The core query API changes only by addition

**In short:** From v0.9.0 on, the 93 declarations in `tests/api/testdata/core.txt` (the core query API) are never removed or changed in a 0.x or 1.x release. They only gain additions, and a test fails when a line goes.

> **Amended.** Decision 242 completes the list before v0.9.0, to 134 declarations, with the types, constructors, errors and struct fields the first ones need. Decision 355 makes one exception in v0.18.3: the methods of `Table` get a type parameter, which a call never writes. Decision 373 makes a second exception in v0.20.0, the same one for the methods of `Query`.

## Decision

The core is the part of the root package that nearly every program calls: opening a context, the `Table` and `Query` methods, conditions, transactions and the errors. Its declarations are listed one per line, in the form of `docs/api.txt`, in [`tests/api/testdata/core.txt`](../../tests/api/testdata/core.txt).

- **When.** The promise starts with the first release after v0.8.0, v0.9.0, and holds in every 0.x and 1.x release. A break waits for v2.
- **What changes are allowed.** Adding a function, method, type, option or parameter-free overload. Everything outside `core.txt` can still change in 0.x, with a note in the release.
- **Replacing a name.** The old name keeps working and gets a `// Deprecated:` comment that points to its successor. It is removed in the next major version at the earliest.
- **Out of scope**, as the compatibility page of ant-docs says: `internal`, the exact text of SQL, the text of error messages, and the packages `dialect` and `qb`.
- **The test.** `TestCoreAPIUnchanged` in `tests/api/core_test.go` fails when a line of `core.txt` is missing from the source or from `docs/api.txt`. A renamed function, a changed parameter or result and a removed type all change the line, so each one fails. A new declaration adds a line that is not in `core.txt`, so it passes. The failure names this decision and says a break needs a major version.
- **Who may change `core.txt`.** `go test ./tests/api -update` rewrites `docs/api.txt` only, and the core test ignores the flag. Editing `core.txt` is a reviewed decision, made for v2 only (a new decision that supersedes this one).

## Consequences

- Contributors: a change to a core signature fails `tests/api`. The fix is to keep the old declaration and deprecate it, not to update a file.
- Users: they can move between 0.x and 1.x releases without changing code that calls the core.
- ant: a mistake in a core signature lives until v2, kept working through `Deprecated`. The core list is chosen small for that reason, so the cost stays low.

## Rejected alternatives

- Freezing all of `docs/api.txt` now: too broad before 1.0, since it would also freeze migration, schema and helper packages that are still taking shape.
- A promise without a test: one accidental rename would ship it broken, and reviewers would find it only after users did.
- Semantic versioning only from 1.0: users asked for stability now, and the core is settled enough to promise it.
