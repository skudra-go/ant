---
id: 285
title: "Sensitive keys are hidden where they are bound"
area: security
status: active
tags: [Sensitive, qb.Secret, LogValues, keys, foreign-key, Include, Link]
issues: [638]
related: [68]
changed_by: []
code: [internal/exec/observe.go, tooling_intercept.go, dialect/render.go, dialect/postgres/pgxext/pgxext.go, tooling_sensitive.go, table.go, query.go, query_plan.go, relation_include.go, relation_pivot.go, track_unit.go, internal/meta/meta.go]
tests: [dialect/rows_test.go, tests/features/developer_tooling/sensitive_test.go, tests/conformance/developer_tooling/sensitive_keys_test.go, tests/conformance/developer_tooling/sensitive_driver_test.go]
---

# 285. Sensitive keys are hidden where they are bound

**In short:** A key whose column is Sensitive is wrapped in `qb.Secret` by each lookup, save, include and join table write, and a key ant itself copies or matches across a relation is hidden if either side of it is Sensitive. The driver gets the value as it is.

## Decision

Decision 68 wrapped the values the application compares and assigns. The keys ant binds by itself, in `Find`, `Reload`, `DeleteByID`, the `WHERE` of a save, `Include`, `Related`, `Touch` and `Link`, went to the log in clear (#638).

Both sides of a relation hold the same key, so one Sensitive side hides it for both. A join table has columns and no fields, so its `meta.Pivot` takes the answer from the relation's link. A join table with a model of its own takes it too, for the two columns of the pair.

A save that copies a Sensitive key from a parent into a child's foreign key hides it there as well, on the word of the link it copies along. A foreign key the application sets itself, as in `Insert(&Pass{SeatToken: token})`, is hidden only if its own column is Sensitive.

A `qb.Secret` is taken off each argument after the interceptors have seen it, just before the driver. A `driver.Valuer` can only give the few types database/sql knows, so a Sensitive `netip.Addr` failed to encode, with the address in the error. A tracer set on the driver itself, such as pgx's, therefore sees the value, as it does for any other column; ant's log and interceptors do not.

`pgxext.Batch` hands its arguments to pgx with no executor between, so it takes the secrets off itself. `ToSQL` gives them to the application still hidden.

On PostgreSQL an `Include` binds its keys as one array, and an array of hidden keys is hidden as one value.

ant's log puts `[redacted]` in the list of values itself, in `WithLogger` and in `Debug`. A `slog.Handler` asks only an attribute how it logs, not a value inside a list, so a JSON log printed the `V` of each `qb.Secret`.

## Alternatives

- **Mark the foreign key's field Sensitive when its relation is resolved.** Every use of the column would be hidden, but the answer would depend on which relation was used first.
- **Bind hidden keys of an `Include` one by one.** It needs no array of secrets, but loses the one statement for any number of keys.
