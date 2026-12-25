---
id: 289
title: "A save that missed a row runs again row by row"
area: tracking
status: active
tags: [SaveChanges, ConcurrencyError, batch, UPDATE FROM, filters, savepoint, postgres, sqlite]
issues: [701]
related: [208, 265]
changed_by: []
code: [track_unit.go, table.go]
tests: [tests/conformance/change_tracking/shared_update_conflict_test.go]
---

# 289. A save that missed a row runs again row by row

**In short:** when a shared `UPDATE` writes fewer rows than it was given, the save is undone and run once more with each row in a statement of its own, so the `ConcurrencyError` names the row that is gone.

## Decision

A shared `UPDATE` (decision 265) says how many rows it wrote, not which. The save then looked for the first of its rows that the model's filters no longer showed. It looked after the `UPDATE`, so a row that the save itself had moved out of a filter, as one set to a status the filter hides, was named instead of the one someone had deleted (#701). An application that reloads the row the error names, and saves again, then works on the wrong row.

The save is now undone, to its savepoint when it is in a transaction, and run again as it is when a trigger refuses the shared `UPDATE`: each row alone, hooks again, and interceptors' `SavingChanges` and the events told once. Each statement checks its row before it changes it, so the first that writes nothing names the row. If the row is back by then, put there by another transaction, the save succeeds, as it would have if it had started a moment later.

Only a save that missed a row pays for this: everything it wrote before the miss is written again, hooks included, and its changed rows cost a statement each, up to the one missing. A save that finds all its rows runs the same statements as before. If the undo itself fails, there is no second run, and the conflict comes back, without a key, with the error of the rollback.

## Rejected alternatives

- **`RETURNING` on every shared `UPDATE`** names the rows written with no second run, but every save would read back a key for each row to serve the few that fail.
- **`RETURNING` only in the second run** would keep the rows together there, which is faster for a save of thousands of rows that fails. It needs a third way to write a row, for the failing path alone, beside the shared and the single one.
- **Looking for the rows by key alone, without the filters**, finds a deleted row but not one that another transaction moved out of a filter, which the save must not write to either.
- **Reading the rows before the `UPDATE`** costs each save a statement, and leaves a moment between the two in which a row can go.
