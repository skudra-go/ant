---
id: 308
title: "up looks for a first migration's tables in the schema the file sets"
area: migrations
status: active
tags: [adopt, baseline, up, ErrNotBaselined, repair, search_path, schema]
issues: [628]
related: [261]
changed_by: []
code: [migrate/existing.go, migrate/operate.go]
tests: [migrate/internal_test.go, tests/features/migrations/adopt_test.go, tests/features/migrations/up_test.go]
---

# 308. up looks for a first migration's tables in the schema the file sets

**In short:** When the first migration sets its own `search_path`, the existing-table check looks for its unqualified tables in the first schema of the path that exists, and a failed run tells the user to remove what it made before `up` runs it again.

## Decision

The check in decision 261 queried each table name as the file wrote it, so a first migration with `CREATE SCHEMA app; SET search_path = app, public; CREATE TABLE widgets (...)` collided with `public.widgets` from another application. The check now reads `SET [LOCAL | SESSION] search_path` and `CREATE SCHEMA` as it walks the statements, and resolves an unqualified table the way PostgreSQL does: to the first schema in the path that exists or that the file creates. Only that schema is checked, so a later schema such as `public` is not checked when an earlier one exists. When the earlier schema does not exist and the file does not create it, resolution falls through to the next existing schema, so a conflict there still stops `up`. Quoted identifiers are read as written, and `"$user"` stands for the current user's schema. A qualified name is tested as written, and without a `SET search_path` the connection's search path still decides.

After `repair` clears a failed run, `up` runs the file again from the start. If the failure left tables behind, the baseline advice in `ErrNotBaselined` would record the migration without making the rest of it. `repair` now says to remove what the failed run left first, and to run `baseline` instead if the user finished the migration by hand; `ErrNotBaselined` also says to remove what an earlier failed run made before suggesting `baseline` for a database that already had the schema.

## Consequences

- A table that exists only in a later schema than the first schema the file's `SET search_path` resolves to no longer stops `up`.
- A table in the first existing schema still stops `up`, including one in `public` when the path names a schema that is neither there nor created by the file.
- `SET search_path` statements with `"$user"` resolve to the current user's schema, so the default `"$user", public` falls through to `public` only when the user's schema is not there.
- The `repair` message keeps naming `baseline` for the case where the user finished the migration by hand.
