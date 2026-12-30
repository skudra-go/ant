---
id: 340
title: "drift takes a unique, NOT NULL column as the key"
area: migrations
status: active
tags: [drift, primary-key, unique, NoKey, adoption]
issues: [232]
related: [57, 174]
changed_by: []
code: [migrate/operate.go]
tests: [tests/features/migrations/unique_key_test.go]
---

# 340. drift takes a unique, NOT NULL column as the key

**In short:** a table without a primary key matches a model whose key is on columns that are unique and never NULL there, so an application can keep a schema it did not make and still have `Find`, tracking and `UpdateMany`.

## Decision

listmonk's `settings` table has `key TEXT NOT NULL UNIQUE` and no primary key. A model with `b.Key(&Settings.Key)` works on it, since ant needs a key only to name one row. But `drift` asked to drop the constraint and add a primary key, so the model had to be `NoKey` (#232).

`drift` now counts such a constraint as the key, when the live table has no primary key, the constraint or a unique index covers exactly the key's columns, and none of them can be NULL. An index with a condition or an expression does not count. If the model declares the constraint as well, that is still checked.

A new database made from the same models gets a primary key. Both serve ant alike.

## Rejected alternatives

- **A builder call that names the constraint as the key.** It would put a fact about one database into the model, and change nothing in what ant does with it.
- **The same rule in `schema.Reconcile`.** The dialect kit and the random migration test use that to prove that a migration really made the key.
