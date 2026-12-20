---
id: 235
title: "On SQLite, times are written as SQLite reads them, and a decimal it would round is refused"
area: values
status: active
tags: [SQLite, time, decimal, TimeLayout, DecimalDigits, RangeError, Past, Future]
issues: [216, 460]
related: [160, 196]
changed_by: []
code: [dialect/sqlite/sqlite.go, dialect/render.go, dialect/decimal.go]
tests: [tests/conformance/value_handling/times_test.go, dialect/sqlite/sqlite_test.go]
---

# 235. On SQLite, times are written as SQLite reads them, and a decimal it would round is refused

**In short:** ant writes a time on SQLite in the layout `date()` and `strftime()` read, whatever the DSN says, and returns an error for a decimal with more digits than SQLite keeps.

## Decision

SQLite has neither a time nor a decimal type. The driver wrote a time as Go's `time.String`, which SQLite's date functions read as NULL, so a report's raw SQL and ant's own `Past` matched nothing, with no error (#216). The dialect now binds a time as text in the layout of the driver's `_time_format=sqlite`. Requiring that option in the DSN was the other choice: it would refuse every DSN written so far, for a format nobody wants otherwise.

A decimal in a NUMERIC column becomes an 8-byte float, which lost digits past 15 (#460). Storing it as TEXT would keep them but order `"9"` after `"10"`, so the column stays NUMERIC and a value it would round is refused, as `KindInvalid`.

## Consequences

- Rows written before this keep the old text. They read back as before, but a condition on the time does not match them, as the two texts differ.
- `Past` and `Future` use `strftime` with milliseconds there, since `CURRENT_TIMESTAMP` has whole seconds and sorts before a time in the same second.
