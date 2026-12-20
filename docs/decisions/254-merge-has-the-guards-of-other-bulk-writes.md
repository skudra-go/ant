---
id: 254
title: "Merge has the guards of other bulk writes"
area: writes
status: active
tags: [Merge, ErrNoCondition, ErrReadOnly, bulk-write, guard]
issues: []
related: [23]
changed_by: []
code: [write_merge.go]
tests: [tests/conformance/writing/merge_test.go]
---

# 254. Merge has the guards of other bulk writes

**In short:** `Merge` refuses a read-only model with `ErrReadOnly`, and a matched clause that nothing narrows with `ErrNoCondition`.

## Decision

`Update`, `Delete`, `Upsert` and `InsertFrom` check the model is one that can be written, and the first two that a condition can exclude rows (decision 23). `Merge` checked neither. A merge with no join condition, as one built from an empty slice of them is, joins every row to the source, so `WhenMatched().Delete()` with a source of one row emptied the table. A merge into a model made with `b.View` wrote to what it reads.

- **Where the condition may be.** The join condition, or the clause's own in `WhenMatchedIf`. One of them is enough, and each matched clause is looked at by itself. What counts is what counts for `Delete`: an empty `ant.And()` or `ant.NotIn` does not.
- **`WhenNotMatched` alone needs none.** It changes no row that is there.
- **No way around it in `Merge`.** Changing every row is `db.Stock.AllRows().Update(...)`, or `.Delete`, which says so.
