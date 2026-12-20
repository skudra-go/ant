---
id: 218
title: "JSON conditions work on every database"
area: queries
status: active
tags: [JSON, JSONContains, JSONHasKey, JSONHas, JSONLength, JSONText, OPENJSON, json_each, dialect-helpers]
issues: [523]
related: [43, 217]
changed_by: []
code: [value_json_query.go, qb/json.go, dialect/json.go, dialect/render.go, dialect/syntax.go, dialect/postgres/functions.go]
tests: [tests/conformance/value_handling/json_contains_test.go, tests/conformance/value_handling/json_query_test.go, tests/features/value_handling/json_query_test.go, dialect/json_test.go]
---

# 218. JSON conditions work on every database

**In short:** `ant.JSONContains`, `JSONHasKey`, `JSONHas`, `JSONLength` and `JSONText` are in the root, as AST nodes each dialect renders, and mean the same on all five databases. The `postgres` helpers stay as they were, as PostgreSQL's own.

## Decision

Decision 43 put database-specific helpers in `dialect/postgres`, built from raw SQL, so JSON filters on MySQL, MariaDB, SQLite and SQL Server needed raw SQL of their own (#523). Each of the four has JSON functions, so the conditions are now nodes of the AST (`qb.JSONValue`, `qb.JSONLength`, `qb.JSONHasKey`, `qb.JSONContains`), and `Syntax.JSON` says which way a dialect writes them. The root stays free of SQL text, as decision 43 wants; only the renderer writes it. Each takes a JSON column, or a probe into one (decision 217), which works from the value at its path.

Each is defined once, as PostgreSQL defines it, and the others are written to match:

| | PostgreSQL | MySQL, MariaDB | SQLite | SQL Server |
|---|---|---|---|---|
| `JSONText` | `->>` | `JSON_UNQUOTE(JSON_EXTRACT())`, null as NULL | `json_extract`, as text | `JSON_VALUE` |
| `JSONHasKey` | `jsonb_typeof = 'object' AND ? 'k'` | `JSON_CONTAINS_PATH(..., 'one', ...)` | `json_type(...) IS NOT NULL` | `OPENJSON` row with that key, of an object |
| `JSONLength` | `jsonb_array_length` of an array | `JSON_LENGTH` of an array | `json_array_length` of an array | `COUNT(*)` of `OPENJSON` of an array |
| `JSONContains` | `@>` | `JSON_CONTAINS` | spelled out with `json_each` | spelled out with `OPENJSON` |

- **Keys every database reads alike.** A key `JSONText` or `JSONHasKey` is given that holds `<`, `>`, `&`, U+2028, U+2029 or a control character, or that starts with `-`, is refused with `ErrJSONPath`, as a probe's is (decision 217): SQL Server and MariaDB do not find it.
- **Has key** is about an object's keys. PostgreSQL's `?` also matches a string element of an array, and SQL Server's `OPENJSON` gives an array's indexes as keys, so both check that the value is an object first. A key holding null is there.
- **Length** is an array's: NULL for an object, a scalar or a missing key, where `jsonb_array_length` raises an error, `JSON_LENGTH` counts an object's members and a scalar as 1, and `json_array_length` gives 0.
- **Contains** is `@>`: an object contains an object whose keys it has with values that contain theirs, an array contains an array each of whose elements one of its elements contains, a scalar equals a scalar of the same JSON type, and the value at the path, if an array, contains a scalar equal to an element. SQLite and SQL Server have no such function, so the condition is built from the value: a key at a time, an array element through `EXISTS` over `json_each` or `OPENJSON`, a scalar by its JSON type and value, each bound. Every place is reached from the column, by path (`fullkey` on SQLite, a path built from `OPENJSON`'s keys on SQL Server, in the database's collation, as a key's own is another and would make the value's undecidable), so no element is parsed as JSON on its own, which SQL Server would refuse. A number compares as a float on SQL Server.
- **One difference stays:** `JSON_CONTAINS` on MySQL and MariaDB lets a scalar or an object match an element of an array at any depth, where `@>` lets only a scalar, and only at the top. MariaDB also finds `[[1]]` in `[1]`. Writing it out by hand there would give up the function and its index, for a case rarely asked; `docs/databases.md` lists it.
- **PostgreSQL needs jsonb** for the conditions, as the helpers did: `?`, `@>` and `jsonb_typeof` take jsonb, which `ant.JSON` is. Reading values works on `json` as well. On a `json` column PostgreSQL refuses `JSONHas`, `JSONHasKey`, `JSONLength` and `JSONContains` with its own error (a function or operator that does not exist). ant does not refuse them first: the model says only what type a column was configured with, and a `json` column on MySQL takes them all.
- **The `postgres` helpers stay.** `postgres.JSONText`, `JSONContains`, `JSONHasKey` and `JSONLength` keep their SQL, so a query and an index built on them keep matching, and their doc comments point to the portable ones. `JSONSet` writes, which nothing portable does yet.

## Consequences

- A JSON condition on MySQL, MariaDB, SQLite or SQL Server needs no raw SQL.
- `JSONContains` on SQLite and SQL Server grows with the value: one `EXISTS` per array element. A large value is better split, or kept on PostgreSQL, MySQL or MariaDB, which compare it in one call.
- The root holds five more functions and `ErrJSONPath`; `dialect` holds `JSONStyle` and `Syntax.JSON`, which a dialect outside this module sets to the style it writes.
