---
id: 262
title: "A key InnoDB cannot hold is refused by diff"
area: migrations
status: active
tags: [mysql, mariadb, index, unique, text, varchar, key length, utf8mb4, 1071, 1170]
issues: [476]
related: [196, 198]
changed_by: []
code: [dialect/mysql/keys.go, dialect/mysql/ddl.go]
tests: [dialect/mysql/migrations_test.go, tests/features/migrations/mysql_test.go]
---

# 262. A key InnoDB cannot hold is refused by diff

**In short:** On MySQL and MariaDB, `diff` and `EnsureCreated` refuse a key the server cannot hold, as one on a `text` column or longer than 3072 bytes on MySQL, with an error that names the column and the way out.

## Decision

The server refuses such a key with error 1170 or 1071. DDL there runs outside a transaction (decision 198), so `up` failed after it had made the table, and left it without the key and the history marked failed (#476). The dialect checks the keys a plan adds, and the keys on a column whose type changes.

A `varchar` counts four bytes a character, as in utf8mb4, unless its collation or type names another character set. MariaDB is checked for less: it keeps a unique key of any length as a hash, and cuts a column of a plain index, `text` included, to what fits.

A key that is in the schema already is not checked, so a project whose database has another default character set is not stopped by one that works.

## Alternatives considered

- A warning: the migration would still fail on every server with default settings.
- An index prefix picked by ant: a unique key on a prefix refuses rows the model allows.

## Consequences

A database whose default character set takes fewer than four bytes a character must say so on the column, with `Collation`, to get a key between 768 and 3072 characters long.
