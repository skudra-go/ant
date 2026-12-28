---
id: 323
title: "PostgreSQL writes maps and UUID arrays without a statement description"
area: values
status: active
tags: [pgx, jsonb, arrays, UUID, bind]
issues: [809]
related: [134, 239, 267]
changed_by: []
code: [internal/meta/json.go, internal/meta/parameter.go]
tests: [internal/meta/bound_test.go, tests/conformance/value_handling/postgres_parameters_test.go]
---

# 323. PostgreSQL writes maps and UUID arrays without a statement description

**In short:** For a JSON column ant binds a map as JSON text. For a UUID array it binds a slice of UUIDs as a slice of strings.

## Decision

In `exec` and `simple_protocol` modes pgx has to encode the arguments before PostgreSQL tells it their types. The same insert that worked with the default statement cache failed for a map or a slice of UUIDs (#809).

The field that supplies the argument knows the column type. It gives pgx a value it can encode in all modes. A nil map or slice stays SQL NULL, and an empty one stays an empty object or array. Types that supply their own conversion keep it.

Converting every map at the driver boundary would also convert a map for an `hstore` column and raw SQL arguments with no known column. Registering types on a connection would require access to every connection in a pool supplied by the caller and would give each Go type a single meaning across columns.
