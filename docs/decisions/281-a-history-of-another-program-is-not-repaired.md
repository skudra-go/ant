---
id: 281
title: "A history of another program is not repaired"
area: migrations
status: active
tags: [HistoryTable, repair, up, status, renumber, Go migrations, ErrChecksum, ErrMissing]
issues: [404]
related: [58, 59, 127]
changed_by: []
code: [migrate/existing.go, migrate/engine.go, migrate/operate.go, migrate/cli.go]
tests: [tests/features/migrations/team_test.go]
---

# 281. A history of another program is not repaired

**In short:** `up`, `repair` and `status --check` refuse a history in which no migration that ran is one of the files, when none of the tables the files create is there either, and say to give each program a `Config.HistoryTable`. A Go migration is matched with the history by its name as well as its version.

## Decision

Two programs that migrate one database and leave `Config.HistoryTable` as it is share `ant_migrations`. Each read the other's rows as its own files, edited or gone, and was told to run `repair`. If both first files were named `0001_init`, `repair` recorded the second program's as applied: `up` then had nothing to apply, and its tables were never made. If the versions differed, `repair` removed the first program's history (#404).

**How another program's history is recognised.** Migrations ran, every one of them is `changed` or `missing`, and none of the tables this program's files create is in the database. The last part tells it from a project whose only migration was edited, which has its tables and gets the advice it always got. A history with one matching, failed or squashed migration is the program's own.

**What is refused.** `up`, `status --check` and `repair` give one error, joined with `ErrChecksum` and `ErrMissing` as before. It names what ran, without the advice for a file of one's own, and says to set `HistoryTable`, or to run `reset` if there is no other program and no data to keep. `status` prints the same text under its table instead of "Apply with: up".

**Go migrations.** One has no contents to compare, and its row was matched by version alone. After two branches both took 0002 and one was renumbered, a database that had run the other branch's 0002 listed the Go migration as applied, though it never ran there. A row with another name is now another migration, as decision 127 has it for files. A file renamed with the same contents is still the same migration; a Go migration renamed after it ran is refused, since nothing shows that it is the same one, and the error says to use the old name.

## Alternatives

- **A row for the program's name in the history.** It would settle the question, but every history that exists lacks it, and the name would be one more thing to configure.
- **Refuse whenever nothing matches a file, whatever tables there are.** Someone who edits their only migration, as everyone does in the first hour, would be told about other programs.
- **Only add a sentence to the error.** `repair` would still do the damage for whoever ran it first.
