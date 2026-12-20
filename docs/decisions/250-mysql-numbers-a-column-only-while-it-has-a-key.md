---
id: 250
title: "On MySQL, a column is AUTO_INCREMENT only while a key begins with it"
area: migrations
status: active
tags: [mysql, mariadb, AUTO_INCREMENT, primary-key, DropPrimaryKey, AddPrimaryKey]
issues: [463]
related: [195]
changed_by: []
code: [dialect/mysql/ddl.go]
tests: [tests/features/migrations/mysql_test.go]
---

# 250. On MySQL, a column is AUTO_INCREMENT only while a key begins with it

**In short:** A migration that replaces a primary key on MySQL or MariaDB takes `AUTO_INCREMENT` off the old key's column first, and adds a new numbered column together with its key.

## Decision

MySQL refuses an `AUTO_INCREMENT` column that no key begins with, at every moment of a migration (error 1075). So `DROP PRIMARY KEY` failed on every table with an `ID`, and so did adding an `ID` to a table that had another key (#463). `Prepare` writes a `MODIFY COLUMN` without `AUTO_INCREMENT` before the key goes and puts it back once the new key is there. A new column and its key go in one `ALTER TABLE`, which numbers the rows there are.

One `ALTER TABLE` for every change of the table would avoid the in-between states too, but then a failure names no statement, and the file reads worse.
