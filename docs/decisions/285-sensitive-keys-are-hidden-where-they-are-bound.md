---
id: 285
title: "Sensitive keys are hidden where they are bound"
area: security
status: active
tags: [Sensitive, qb.Secret, LogValues, keys, foreign-key, Include, Link]
issues: [638]
related: [68]
changed_by: []
code: [tooling_sensitive.go, table.go, query.go, relation_include.go, relation_pivot.go, track_unit.go, internal/meta/meta.go]
tests: [tests/features/developer_tooling/sensitive_test.go]
---

# 285. Sensitive keys are hidden where they are bound

**In short:** A key whose column is Sensitive is wrapped in `qb.Secret` by each lookup, save, include and join table write, and the keys of a relation are hidden if either side of it is Sensitive.

## Decision

Decision 68 wrapped the values the application compares and assigns. The keys ant binds by itself, in `Find`, `Reload`, `DeleteByID`, the `WHERE` of a save, `Include`, `Related`, `Touch` and `Link`, went to the log in clear (#638).

Both sides of a relation hold the same key, so one Sensitive side hides it for both. A join table has columns and no fields, so its `meta.Pivot` takes the answer from the relation's link.

On PostgreSQL an `Include` binds its keys as one array, which a driver cannot read out of a `qb.Secret`. Hidden keys are bound one by one instead, as they are on every other database. ant reads at most 10,000 keys a statement, in an include as in the check of a graph's children, so they fit.

## Alternatives

- **Hide the array as one value.** pgx encodes a slice by its Go type, and `qb.Secret` is a `driver.Valuer`, which cannot give one.
