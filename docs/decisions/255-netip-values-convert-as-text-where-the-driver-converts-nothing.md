---
id: 255
title: "netip values convert as text where the driver converts nothing"
area: values
status: active
tags: [netip, inet, cidr, Scanner, Valuer, PlainValues]
issues: [501]
related: [134, 136]
changed_by: []
code: [internal/meta/read.go, internal/meta/meta.go, dialect/render.go, tools/antvet/analyzer/rawsql.go]
tests: [internal/meta/read_test.go, dialect/netip_test.go, tests/conformance/value_handling/netip_test.go]
---
# 255. netip values convert as text where the driver converts nothing

**In short:** On MySQL, MariaDB, SQLite and SQL Server, where no driver converts a `netip.Addr` or a `netip.Prefix`, ant binds each as its text and reads the text back, with the zero value as `NULL`, as pgx writes it on PostgreSQL.

## Decision

Decision 134 mapped `netip.Addr` and `netip.Prefix` to `inet` and `cidr` on PostgreSQL and read them back there, and every dialect's migrations mapped them to a text column. But only pgx converts the values: on the other four, `Open` refused a model with either field, because `database/sql` passes neither to a driver nor fills one from a driver's text. So `diff` happily created a column that no application could open (#501).

Ant now converts the values itself on those dialects, through the same two seams it already converts other values at: a `Scanner` of its own reads the text (decision 134's readers, extended to `netip.Addr` and `netip.Prefix`, their pointers and their `sql.Null` forms), and binding writes the text instead, in `dialect.boundValue`, where a dialect that converts only plain values (`Syntax.PlainValues`) asks for it. PostgreSQL is untouched: pgx still receives and returns the values itself, and the readers also accept the value a driver hands back itself, so a read through them stays right there. The zero address and prefix bind as `NULL` and read back as zero, as pgx writes them, so their columns allow `NULL` as they already did. `IsValue` counts both types as the single column they hold, as it does a type ant reads itself, so a `Pluck` of one reads a column, not a row.

Rejected:

- Dropping the column mapping on the other dialects, so `diff` stops creating the column: the column is a fine home for an address as text, and models already written against it stay valid.
- Leaving the refusal: it names the field but leaves the feature PostgreSQL-only while migrations promise it everywhere.
