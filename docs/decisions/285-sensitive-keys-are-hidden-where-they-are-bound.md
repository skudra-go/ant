---
id: 285
title: "Sensitive keys are hidden where they are bound"
area: security
status: active
tags: [Sensitive, qb.Secret, LogValues, keys, foreign-key, Include, Link]
issues: [638]
related: [68]
changed_by: []
code: [internal/exec/observe.go, tooling_sensitive.go, table.go, query.go, query_plan.go, relation_include.go, relation_pivot.go, track_unit.go, internal/meta/meta.go]
tests: [tests/features/developer_tooling/sensitive_test.go, tests/conformance/developer_tooling/sensitive_keys_test.go, tests/conformance/developer_tooling/sensitive_driver_test.go]
---

# 285. Sensitive keys are hidden where they are bound

**In short:** A key whose column is Sensitive is wrapped in `qb.Secret` by each lookup, save, include and join table write, and the keys of a relation are hidden if either side of it is Sensitive.

## Decision

Decision 68 wrapped the values the application compares and assigns. The keys ant binds by itself, in `Find`, `Reload`, `DeleteByID`, the `WHERE` of a save, `Include`, `Related`, `Touch` and `Link`, went to the log in clear (#638).

Both sides of a relation hold the same key, so one Sensitive side hides it for both. A join table has columns and no fields, so its `meta.Pivot` takes the answer from the relation's link. A join table with a model of its own takes it too, for the two columns of the pair.

A save that copies a Sensitive key from a parent into a child's foreign key hides it there as well, on the word of the link it copies along. The foreign key's own field is not changed: a relation is resolved on first use, on metadata every context shares, so a flag set then would depend on what ran before. A foreign key the application sets itself, as in `Insert(&Pass{SeatToken: token})`, is hidden only if its own column is Sensitive.

A `qb.Secret` is taken off each argument after the interceptors have seen it, just before the driver. A `driver.Valuer` can only give the few types database/sql knows, so a Sensitive `netip.Addr` failed to encode, with the address in the error. A tracer set on the driver itself, such as pgx's, therefore sees the value, as it does for any other column; ant's log and interceptors do not.

On PostgreSQL an `Include` binds its keys as one array. Hidden keys are bound one by one instead, as they are on every other database. ant reads at most 10,000 keys a statement, in an include as in the check of a graph's children, so they fit.

## Alternatives

- **Hide the array as one value.** ant could take the array out before the driver, but `ToSQL` gives its arguments to the application, whose driver cannot encode a slice inside a `qb.Secret`.
