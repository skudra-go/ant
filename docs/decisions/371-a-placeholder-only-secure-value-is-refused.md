---
id: 371
title: "A placeholder-only secure value is refused when written"
area: security
status: active
tags: [secure, Value, Exact, placeholder, writeonly, UnmarshalJSON, zero-value]
issues: [854]
related: [95, 322]
changed_by: []
code: [secure/secure.go, secure/exact.go, internal/valuer/secure.go, internal/track/snapshot.go, track_unit.go, write_upsert.go, errors_kind.go]
tests: [tests/features/value_handling/encrypted_placeholder_test.go, tests/conformance/value_handling/encrypted_echo_test.go, tests/conformance/value_handling/encrypted_echo_bulk_test.go]
---

# 371. A placeholder-only secure value is refused when written

**In short:** a `secure.Value` or `secure.Exact` that decoded the `"[encrypted]"` placeholder onto an unknown zero value refuses to be written while its `V` is still zero; a loaded or set value, including an empty string, zero or NULL, is real data and is kept.

## Decision

`secure.Value.MarshalJSON` writes `"[encrypted]"`, so an API client that reads an entity and sends it back sends the placeholder for every encrypted field. `UnmarshalJSON` kept `V` as it was, which protects a loaded row. On a zero struct it named no value, and a whole `Update` then encrypted an empty value over the stored secret (#854).

A placeholder decoded while the value is unknown (`known` is false) and `V` is zero marks the value as placeholder-only. Writing it fails with an error that names the placeholder while `V` is still zero, so `Update`, `UpdateMany` and `Insert` refuse it. Setting `V`, by a plain value or `secure.New`, makes it writable again; setting either the `Value` or the `Exact` is enough.

`known` is set only when `V` is zero, the only time it changes behaviour: by `Scan` (including a NULL column), `New`, `NewExact` and JSON that is not the placeholder. A row loaded with an empty string or `0` is therefore real data: a placeholder decoded onto it leaves that value alone, and `SaveChanges` still saves the rest of the entity. Only an unknown zero value is refused. A non-zero value carries no `known` flag, so `NewExact("k")` equals `EachKey("k")[0]`, and assigning the same secret does not write the row.

A `writeonly` field that holds only the placeholder is still treated as unset, as decision 322 requires: ant asks the value through `IsZero` and `HoldsPlaceholder`, and only of `secure.Value` and `secure.Exact`, so a PUT that echoes the placeholder back leaves the secret column alone and saves the other columns. A plain writeonly value still writes.

A placeholder is never the zero that leaves a column to its default. It is bound like any other value, so `Value` refuses it on every path. Otherwise a mixed `InsertMany` with `DoUpdate` wrote one row's empty secret over the secret of the next row.

A `Key` names no value, so an `Exact` with a key and a placeholder is refused. The placeholder is recognised however its JSON is escaped.

A failed write and a rollback put back a secret of zero as it was given, and not only as zero, so a placeholder decoded onto it later still keeps it.

The flags are no part of the value: to change tracking, two zero secrets are the same whatever their flags. So a placeholder decoded onto a tracked entity is no change, also for a `writeonly` field, which no read fills.

The error is `secure.ErrPlaceholder`, and `KindOf` gives it `KindInvalid`, since the request is at fault.

`Value` and `Exact` now have unexported fields, so a literal without keys, such as `secure.Value[string]{"x"}`, no longer compiles in another package. Write `secure.New("x")`, or `secure.Value[string]{V: "x"}`. `go vet` already reports such a literal.

## Alternatives

- **Skip the column instead of refusing it.** A caller who did not load the row gets no value written, and the rest of the entity is saved; that hides a lost secret from a whole `Update`, and a new entity with only the placeholder would be inserted with an encrypted empty value. Refusing names the mistake, and a writeonly field keeps its skip.
- **Refuse on the flag alone.** Once the caller sets `V`, the decoded placeholder is stale and the value is real. Refusing until the field is decoded again would reject a valid write.
- **Use `reflect.Value.IsZero` on the struct.** The flag makes it nonzero, so a writeonly field echoed back stops being skipped, and an empty `secure.New("")` would not use a column default. `IsZero` and `HoldsPlaceholder` together mark the two secure types, so no other type's `IsZero` is asked.
