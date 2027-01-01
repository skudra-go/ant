---
id: 366
title: "A placeholder-only secure value is refused when written"
area: security
status: active
tags: [secure, Value, Exact, placeholder, writeonly, UnmarshalJSON, zero-value]
issues: [854]
related: [322]
changed_by: []
code: [secure/secure.go, secure/exact.go, track_unit.go]
tests: [tests/features/value_handling/encrypted_placeholder_test.go]
---

# 366. A placeholder-only secure value is refused when written

**In short:** a `secure.Value` or `secure.Exact` that decoded the `"[encrypted]"` placeholder onto an unknown zero value refuses to be written while its `V` is still zero; a loaded or set value, including an empty string, zero or NULL, is real data and is kept.

## Decision

`secure.Value.MarshalJSON` writes `"[encrypted]"`, so an API client that reads an entity and sends it back sends the placeholder for every encrypted field. `UnmarshalJSON` kept `V` as it was, which protects a loaded row. On a zero struct it named no value, and a whole `Update` then encrypted an empty value over the stored secret (#854).

A placeholder decoded while the value is unknown (`known` is false) and `V` is zero marks the value as placeholder-only. Writing it fails with an error that names the placeholder while `V` is still zero, so `Update`, `UpdateMany` and `Insert` refuse it. Setting `V`, by a plain value or `secure.New`, makes it writable again; setting either the `Value` or the `Exact` is enough.

`known` is set only when `V` is zero, the only time it changes behaviour: by `Scan` (including a NULL column), `New`, `NewExact` and JSON that is not the placeholder. A row loaded with an empty string or `0` is therefore real data: a placeholder decoded onto it leaves that value alone, and `SaveChanges` still saves the rest of the entity. Only an unknown zero value is refused. A non-zero value carries no `known` flag, so `NewExact("k")` equals `EachKey("k")[0]`, and assigning the same secret does not write the row.

A `writeonly` field that holds only the placeholder is still treated as unset, as decision 322 requires: the zero check asks the secure value through its `SecureZero` marker, which ignores the flags and is only implemented by `secure.Value` and `secure.Exact`, so a PUT that echoes the placeholder back leaves the secret column alone and saves the other columns. A plain writeonly value still writes.

## Alternatives

- **Skip the column instead of refusing it.** A caller who did not load the row gets no value written, and the rest of the entity is saved; that hides a lost secret from a whole `Update`, and a new entity with only the placeholder would be inserted with an encrypted empty value. Refusing names the mistake, and a writeonly field keeps its skip.
- **Refuse on the flag alone.** Once the caller sets `V`, the decoded placeholder is stale and the value is real. Refusing until the field is decoded again would reject a valid write.
- **Use `reflect.Value.IsZero` on the struct.** The flag makes it nonzero, so a writeonly field echoed back stops being skipped, and an empty `secure.New("")` would not use a column default. `SecureZero` lets ant ask whether the underlying value is empty without asking other types' `IsZero`.
