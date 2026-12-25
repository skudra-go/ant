---
id: 294
title: "A cursor holds a value in a form that gives it back"
area: queries
status: active
tags: [After, cursor, paging, keyset, ErrCursor, Valuer, Scanner, JSON]
issues: [717]
related: [171, 275]
changed_by: []
code: [query_cursor.go]
tests: [query_cursor_internal_test.go, tests/conformance/performance/cursor_value_test.go]
---

# 294. A cursor holds a value in a form that gives it back

**In short:** a cursor keeps an ordering value in the JSON of its Go type, as before, and in the form its type stores when that JSON loses something. `After` returns `ErrCursor` if neither gives the value back.

## Decision

A type with `Value` and `Scan`, such as money kept in an unexported field, is `{}` in JSON. The next page then started after the zero value, which is the first page again, forever and with no error (#717).

`After` now reads back each value it is about to write, and compares what the two store. If they differ, the cursor holds what the type's `Value` gives, named by its kind, as `{"ant_int":500}`, and the next call passes that to `Scan`. Text is tried as bytes too, since drivers differ in which of the two they give a `Scan`.

The common types keep the text they had, so a cursor handed out before an update still works. The check runs once per page, on one row.

## Alternatives

- **The stored form for every `Valuer`.** It changes cursors that work, and those are in links and in clients.
- **`ErrCursor` for a type with no JSON form.** The type already says how it is stored and read.
