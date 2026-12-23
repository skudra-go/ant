---
id: 271
title: "An upsert can read an insert back by its primary key"
area: writes
status: active
tags: [Upsert, MySQL, MariaDB, NULL, default, read-back]
issues: [632]
related: [91, 252]
changed_by: []
code: [write_upsert.go]
tests: [tests/conformance/writing/upsert_test.go]
---

# 271. An upsert can read an insert back by its primary key

**In short:** MySQL and MariaDB read a confirmed upsert insert back by its primary key when a conflict column was NULL or left to the database.

## Decision

A NULL conflict column is not unique, and an omitted column can receive a different value from the Go field's zero. Reading back by either input can miss a row the upsert actually inserted. If `ON DUPLICATE KEY UPDATE` reports one affected row with `clientFoundRows` off, ant can identify the insert by its supplied primary key, including a composite key, or by the auto-increment key returned from `LastInsertId`. The read still uses the write's connection and filters. If there is no such key, ant refuses the write before sending it.

Two affected rows mean an update; zero can mean a no-op. These paths keep the conflict-column lookup, where a column left to its default is compared with `DEFAULT(column)`: read back by the field's zero, the updated row was not found, and the update was rolled back with no error. A different unique key may have triggered the update, and the proposed primary key does not establish that the named conflict target matched.
