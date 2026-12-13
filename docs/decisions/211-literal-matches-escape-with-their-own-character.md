---
id: 211
title: "Literal matches escape with their own character on every database"
area: queries
status: active
tags: [Like, ILike, Contains, StartsWith, EndsWith, ESCAPE, search]
issues: [165]
related: []
changed_by: []
code: [query_cond.go, qb/qb.go, dialect/render.go]
tests: [tests/conformance/querying/like_test.go, tests/features/querying/like_test.go]
---

# 211. Literal matches escape with their own character on every database

**In short:** `ant.Contains`, `StartsWith` and `EndsWith` (and `IContains`, `IStartsWith`, `IEndsWith`) match a term as written. They escape `%`, `_`, `[` and `!` in it with `!` and write `ESCAPE '!'`, the same on all five databases. `Like` is unchanged.

## Decision

Every search box wrote `ant.Like(field, "%"+term+"%")`, where a `%` or `_` in the term is a wildcard, and a backslash is LIKE's default escape on PostgreSQL and MySQL but not on SQLite or SQL Server, so no spelling of the term was safe everywhere (#165).

- New functions rather than an escape helper for `Like`: what a search wants is "contains this text", and three names say it without the caller building a pattern. `Like` keeps its meaning, so no existing pattern changes.
- Always an `ESCAPE` clause, so no database's default applies. `!` rather than a backslash, whose meaning is what differs between the databases.
- `[` is escaped too: SQL Server reads `[abc]` as a character class. The others read `![` as `[`.
- The case-insensitive forms follow `ILike`: `ILIKE` on PostgreSQL, `LOWER(...) LIKE LOWER(...)` elsewhere, with the same clause.
- An empty term matches every row whose value is not NULL, as `strings.Contains` would.
- `qb.Compare` gains `Escape`, which the renderer writes; the root sets it only to its own character, never to caller text.

## Rejected alternatives

- `ant.Like(field, "%"+ant.Literal(term)+"%")`, a wrapper inside the pattern (offered on #165): it needs `Like` to write an `ESCAPE` clause for every pattern, which changes what a backslash means in existing patterns on PostgreSQL and MySQL.
- Letting each dialect pick its escape: the same Go call would build different patterns per database.
