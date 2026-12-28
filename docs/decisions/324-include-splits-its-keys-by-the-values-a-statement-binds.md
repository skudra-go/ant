---
id: 324
title: "Include splits its keys by the values a statement binds"
area: relations
status: active
tags: [Include, IncludeOne, Load, SaveChanges, parameters, MaxParameters, loadBatch]
issues: [811]
related: [263, 286, 302, 307]
changed_by: []
code: [relation_include.go, track_unit.go]
tests: [tests/conformance/loading/include_parameters_test.go, tests/conformance/change_tracking/unloaded_children_parameters_test.go]
---

# 324. Include splits its keys by the values a statement binds

**In short:** a read by keys, as an Include makes, is rendered first, and takes fewer keys if its statement binds more values than the database allows.

## Decision

An Include gave its keys nine tenths of the database's parameter limit, and hoped that the values of its own condition, and of the model's filters, fit in the last tenth. On SQL Server, 2,000 parents and a condition of 401 values made a statement of 2,201 values, which it refused (#811). The read that `SaveChanges` makes of children put into a relation without being loaded did the same with the values of the model's filters.

Each read starts with up to 10,000 keys, capped at the parameter limit on databases that bind each key separately. If the rendered statement fits, it runs as rendered. Otherwise, as many keys as are over the limit are left for the next statement, which starts from the size that fit. Diagnostics count a split read once, including a read to match keys by collation (decisions 286 and 307).

`SaveChanges` collects keys and chooses the columns to compare for one such group of children at a time. The model's filters can split that group into smaller reads.

An ordered Include through a join table reads by parents when its related keys take more than one statement (decision 302). It switches to parents as soon as the key count or the rendered statement rules out a single read. It never renders a smaller group of related keys that it cannot use.

A condition that passes the limit alone is sent as it is, and the database's error says so. With a Limit, that ordered read by parents binds the condition twice, so there it has half the room.

## Rejected

- A larger share for the condition. Any fixed share is too small for some query, and splits others for nothing.
- Counting the values with a statement of one key first. It renders one more statement for each Include with more than one parent, to serve the few that split.
