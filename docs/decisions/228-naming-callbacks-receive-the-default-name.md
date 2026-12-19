---
id: 228
title: "Naming callbacks receive the default name"
area: models
status: active
tags: [WithNaming, naming]
issues: [392]
related: [67, 117]
changed_by: []
code: [options_conventions.go, internal/meta/meta.go]
tests: [tests/features/model_definition/inheritance_test.go, tests/features/migrations/options_test.go]
---

# 228. Naming callbacks receive the default name

**In short:** `Naming.Table` and `Naming.Column` receive both the Go name and the name ant derives from it.

## Decision

A shared database may require every table name to start with a prefix. Giving
the callback the conventional name lets it map `Author` to `tbl_authors` using
ant's own snake case and pluralization. Existing callbacks can keep using the
Go name by accepting an unused second argument.

For an embedded field, the column callback receives the conventional name of
the field itself. Ant then prepends the embedded prefix, so a callback that
maps `ZipCode` to `col_zip_code` yields `addr_col_zip_code` under `addr_`.
