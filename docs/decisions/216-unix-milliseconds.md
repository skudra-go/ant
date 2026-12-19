---
id: 216
title: "UnixMilli, and stamped Unix times held as stored"
area: models
status: active
tags: [UnixTime, UnixMilli, CreatedAt, UpdatedAt, timestamps]
issues: [366]
related: [41]
changed_by: []
code: [internal/meta/meta.go, track_unit.go, ant.go]
tests: [tests/conformance/value_handling/times_test.go]
---

# 216. UnixMilli, and stamped Unix times held as stored

**In short:** `ant.UnixMilli` stores a time as milliseconds since 1970 in a `bigint`, beside `ant.UnixTime`'s seconds, and is maintained on `CreatedAt` and `UpdatedAt`. A stamped `UnixTime` or `UnixMilli` is cut to the column's precision in the struct too.

## Decision

Whole seconds lose the order of events within one second, and many systems already keep milliseconds (#366). `UnixMilli` mirrors `UnixTime`: zero stored as 0, read back in UTC, compared as an integer.

When ant stamps one of them, the struct now holds the time cut to what the column keeps. Before, a stamped `UnixTime` held nanoseconds the column dropped, so the struct differed from the row it wrote, and a reload changed it. A time the application sets is written as given and cut by the database as before.

## Rejected alternatives

- A precision option on `UnixTime`: a type says what the column holds at every use, including in conditions, where an option on the model would not reach.
