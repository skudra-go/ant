---
id: 327
title: "Values with hidden state are copied through Value and Scan"
area: tracking
status: active
tags: [SaveChanges, snapshot, driver.Valuer, sql.Scanner, decimal, big.Int, secure.Value, Gob]
issues: [730]
related: [273]
changed_by: []
code: [internal/meta/meta.go, internal/track/snapshot.go]
tests: [internal/track/valuer_snapshot_test.go, tests/conformance/change_tracking/hidden_state_test.go]
---

# 327. Values with hidden state are copied through Value and Scan

**In short:** a tracked value whose type keeps pointers, slices or maps in unexported fields is copied with its own `Value` and `Scan`, so a change made in place by a method is saved.

## Decision

The snapshot copied a struct, and with it the pointer to a map or slice that its fields hide. A method such as `Set.Add` then changed the snapshot too, the two were equal, and `SaveChanges` saved nothing and reported no error.

Such a type is now copied by scanning what `Value` gives into a new value. Which types need it is worked out once for each type. The fields are compared first, and `Value` is asked only if they differ, since some types never write the same bytes twice: `secure.Value` seals with a new nonce, and `ant.Gob` writes a map in any order. Without that, a row nobody touched would be written by every save. A type whose `Value` can't be read back to an equal value is shared as before.

A type that hides nothing but a `*big.Int`, such as `decimal.Decimal`, is copied directly. That takes about 40 ns, where `Value` and `Scan` take about 700.

## Alternatives

- Copy unexported memory in depth for every type: a type may point into a registry or hold a lock, as `time.Location` does, and a copy of those breaks it.
- Compare what `Value` gives and nothing else: it rewrites untouched rows, as above, and is slower.
