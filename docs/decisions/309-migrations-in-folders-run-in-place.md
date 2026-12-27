---
id: 309
title: "Migrations in folders run in place"
area: migrations
status: active
tags: [migrate, versions, folders, subfolders, order, ErrOutOfOrder, ErrDuplicateVersion, "ant:replaces", squash, diff, Config.Name, go:embed]
issues: []
related: [11, 58, 127]
changed_by: []
code: [migrate/source.go, migrate/engine.go, migrate/operate.go, migrate/generate.go, migrate/migration.go]
tests: [tests/features/migrations/folders_test.go, tests/features/migrations/source_test.go]
---

# 309. Migrations in folders run in place

**In short:** `migrations/versions` may have folders inside it, and migrations run as a walk of them finds them: entries by number or name, a folder whole at its place. Versions stay unique across folders, and every command counts along that order.

## Decision

Folders inside `versions` were ignored without a word, so a long history could not be grouped by year, release or module. The owner decided on 2026-12-27 that they run depth first: read the entries of the folder in order, run a file, go into a folder, and do the same there.

**The order of entries.** Files keep the order they had, by version, so 9 comes before 10 whatever the padding. A folder is compared by the number its name starts with, and by its whole name if it has none. A project without folders runs exactly as before.

**A version is used once across all folders.** The history records a migration by its version alone, and `--to`, `baseline` and `ant:replaces` name one by it. The error names the two paths.

**Go migrations.** One has no folder, so it runs after every file with a lower version. The same goes for a migration of a custom `Source` that sets no `File`.

**Versions need not rise along the order**, so nothing may compare them to learn what runs first. `up --to`, `baseline`, `script --from` and the check for a migration older than an applied one use the place in the order. A new file in a folder that already ran is therefore `ErrOutOfOrder` even with the highest version, since a new database runs it earlier than this one did; `Config.OutOfOrder` allows it.

**`diff` writes next to the last migration to run**, so that what it writes runs last. In `versions` itself, `0012` would run before a folder named `2026`. The file can be moved, and a `Config.Name` with a folder in it chooses one. The snapshot belongs to the file with the highest version, which is the last one written, wherever it is.

**A squash** replaces everything through the highest version. A database that stopped before the last migration to run can have the highest version already, and would have recorded the baseline without the rest. Where the two differ the directive names both, `-- ant:replaces 0003 last 0002`, and a database needs both.

**Folders that start with a dot or an underscore are left out**, as `go:embed` leaves them out. A binary with embedded migrations would otherwise run fewer than the disk has.

SQL in such folders was ignored before and now runs, or is refused if its name has no version, so a project that keeps other SQL there moves it out or renames the folder to start with `_`.

## Alternatives

- **Order by version across all folders.** Folders would be only a way to group files, and would not say anything about the order they show.
- **Let each folder number its own from 0001.** The history would need the path as its key, which changes what existing databases have recorded, and moving a file would make it a new migration.
- **Order by name only.** `10_b.sql` would move before `9_a.sql` in projects that have run them the other way round.
