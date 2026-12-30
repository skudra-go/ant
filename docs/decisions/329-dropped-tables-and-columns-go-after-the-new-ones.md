---
id: 329
title: "Dropped tables and columns go after the new ones"
area: migrations
status: active
tags: [diff, DropColumn, DropTable, data-migration, move-data]
issues: []
related: [11]
changed_by: []
code: [schema/diff.go]
tests: [schema/diff_test.go, tests/features/migrations/move_data_test.go]
---

# 329. Dropped tables and columns go after the new ones

**In short:** a migration drops a table or a column after it has made what is new, so a statement that copies the data fits between the two.

## Decision

Moving a column to a table of its own is a common change: an address leaves `customers` for `addresses`. The migration that `diff` wrote dropped the column first and made the table last, so there was no place in the file for the `INSERT ... SELECT` that keeps the data. The change took two migrations, or reordering the file by hand.

Dropped columns and tables now come right after the added columns. Some still have to go first:

- everything, when the migration makes an enum again, as the old type must not be in use
- a column with a number of its own, or one on a table that gets such a column or a `rowversion`, since SQL Server and MySQL take one per table
- a column whose name a new one takes, in any case
- a table whose name, or the name of a constraint or an index it has, is taken by the new schema

They do not go to the very end, because a plan with a concurrent index is split into two files there.

## Alternatives

- Write the copy too: ant cannot know which data goes where.
- Always drop last: two names clash in the cases above, and the migration fails.
