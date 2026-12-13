---
id: 224
title: "Not found names the model and the key"
area: tooling
status: active
tags: [ErrNotFound, NotFoundError, errors, Find, First, Single, DeleteByID, Reload, Sensitive]
issues: [432]
related: [31, 68, 180]
changed_by: []
code: [errors.go, query.go, table.go, query_projection.go, query_raw.go]
tests: [tests/conformance/developer_tooling/not_found_test.go]
---

# 224. Not found names the model and the key

**In short:** Reads and deletes that find no row return a `*NotFoundError` that names the model and, for a lookup by key, the key: `ant: not found: Subscription 99999`. It unwraps to `ErrNotFound`, so `errors.Is` and `KindOf` work as before.

## Decision

`ErrNotFound` was returned bare from `Find`, `First`, `Single`, `DeleteByID`, `Reload`, `FindKey`, `Projection.First` and `RawQuery.First`, so a log line could not tell one lookup from another, with or without `WithDetailedErrors` (#432). `ConcurrencyError` already named its row, so not-found follows its shape:

- `Model` is the model's Go type name, or the row type's name for a raw statement.
- `Key` is the key a lookup by key used: the argument of `Find` and `DeleteByID`, the entity's key for `Reload`, the parts in key order for `FindKey`. A query by conditions has none, and its condition values stay out of the error, since they are often personal data (an email).
- A key whose column is `Sensitive` is left out, and `Error` prints `[redacted]` in its place (decision 68).

The text always names the model, not only under `WithDetailedErrors`: it holds no SQL and no values beyond the key, which an operator needs to act.

## Consequences

- Code that compared `err == ant.ErrNotFound` stops matching. The errors page and the sentinel's comment have always said to use `errors.Is`; the docs now say so where `ErrNotFound` appears.
- A not-found allocates one small error. `FirstOrCreate` and `FirstOrNew` take that path on every miss; the cost is one allocation next to a round trip.

## Rejected alternatives

- Wrapping with `fmt.Errorf("%w: ...")`: callers could not read the model or key without parsing text.
- Naming the key only under `WithDetailedErrors`: the key is what an operator needs most, and holds less than the SQL that option adds.
