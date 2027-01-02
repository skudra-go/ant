---
id: 339
title: "A rename is rewritten by a tool"
area: tooling
status: amended
tags: [Deprecated, go-fix, antvet, upgrade, compatibility, Unfiltered]
issues: [516]
related: [230]
changed_by: [372]
code: [tools/antvet/analyzer/renames.go, query.go, table.go]
tests: [tests/api/deprecated_test.go, tools/antvet/analyzer/analyzer_test.go]
---

# 339. A rename is rewritten by a tool

**In short:** the old name of anything ant renames stays as a wrapper that `go fix` or antvet replaces, so an upgrade does not mean editing calls by hand.

> **Amended.** Decision 372 removes the two entries' old names, `Unfiltered`, from ant. antvet keeps them, since its fix runs before the upgrade. It also drops the list of names that no tool rewrites from `tests/api/deprecated_test.go`, as it was empty: add it back with the first such name.

## Decision

The old name stays, with a `Deprecated:` line that names the new one. Then:

- **An alias, a constant or a function without type parameters** is marked `//go:fix inline`, and `go fix ./...` rewrites its uses.
- **Anything generic, which includes every method of `Query[T]` and `Table[T]`,** goes into the table in `tools/antvet/analyzer/renames.go`. antvet reports the old name and offers the new one, and `go fix -fixtool=$(which antvet) ./...` applies it. Go's own inliner skips such calls without a word (Go 1.27).
- **A name that neither can rewrite,** such as a constraint, is listed with its reason in `tests/api/deprecated_test.go`, which fails for a deprecated name that has none of the three.

The first entries are `Query.Unfiltered` and `Table.Unfiltered`, now `AllRows`.

A change of behaviour or of arguments is not a rename. Its release notes say what to edit.
