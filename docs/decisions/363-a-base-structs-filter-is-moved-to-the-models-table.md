---
id: 363
title: "A base struct's filter is moved to the model's table"
area: models
status: active
tags: [Filter, Configure, ModelBuilder, embedded, Base, tenant, qb]
issues: [844]
related: [214]
changed_by: []
code: [model_config.go, qb/qb.go]
tests: [tests/conformance/model_definition/base_filter_test.go, qb/aliased_test.go]
---

# 363. A base struct's filter is moved to the model's table

**In short:** A filter added in a base struct's `Configure` names the base's probe fields each time it runs, so its condition is rewritten to the model's table and columns.

## Decision

Every other builder call resolves its fields once, and decision 214 maps the base's there. A filter's function runs for each query, and returned a condition on the table of the base, which there is none of, so `Open` passed and every read failed (#844). Now `qb.Moved` rewrites what the function returns, in subqueries too. The values bound beside the model's fields, in comparisons, functions, raw SQL and subqueries too, are bound as its configuration says: a day for a date column, and hidden from logs for a sensitive one.

## Rejected alternatives

- **Refusing it at `Open` and naming `ConfigureMixin`.** What a filter reads is known only when it runs, with a context that `Open` doesn't have.
