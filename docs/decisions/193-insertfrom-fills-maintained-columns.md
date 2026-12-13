---
id: 193
title: "InsertFrom fills maintained columns"
area: writes
status: active
tags: [InsertFrom, timestamps, version, Discriminator, INSERT SELECT]
issues: []
related: [38, 41, 66, 80, 170]
changed_by: []
code: [write_upsert.go, write_merge.go]
tests: [tests/conformance/writing/insert_from_stamps_test.go, tests/features/writing/bulk_test.go]
---

# 193. InsertFrom fills maintained columns

**In short:** `InsertFrom` supplies omitted timestamps, the starting version and the discriminator with the same values as other inserts.

## Decision

An insert from a query can copy business columns without copying model metadata. Ant supplies its maintained values in the insert projection when the caller leaves them out. An explicitly mapped value takes precedence. Other omitted columns use their database defaults.

The default conflict update still draws its column list from the caller's mappings and applies ant's usual update timestamp and version increment. The insert-only values are therefore kept out of the default replacement list.

Requiring duplicate database defaults would make the result depend on the schema rather than the configured model and clock.
