---
id: 185
title: "An unexported embedded struct promotes its exported fields"
area: models
status: active
tags: [embedded, unexported, reflection, meta, encoding/json]
issues: [388]
related: [87]
changed_by: []
code: [internal/meta/meta.go]
tests: [tests/conformance/model_definition/embedded_test.go]
---

# 185. An unexported embedded struct promotes its exported fields

**In short:** ant maps the exported fields of an embedded struct whose type is unexported, as it does those of an exported one.

## Decision

Embedding a small lowercase struct is ordinary Go: it shares columns while keeping the helper type private to its package. ant skipped every unexported field before looking at whether it was embedded, and reflect reports an embedded lowercase type as unexported, so its fields were left out of the model with no error. Reads, writes and migrations all lost those columns (#388).

Go promotes the exported fields of such a struct, and `encoding/json` maps them, so ant does the same: an anonymous struct field that is not a value is walked whether or not its type is exported. Its own unexported fields stay unmapped, like any other unexported field. ant reaches the fields through their offsets, so their being promoted through an unexported type makes no difference to reading or writing them.

Refusing the model at `Open` with `ErrBadSchema`, the other way to end the silence, was rejected: it would make users export a type only for ant, where Go and `encoding/json` already accept it.

An unexported embedded pointer to a struct is refused with `ErrBadSchema`, as an exported one is, rather than skipped. Decision 87 refuses an embedded pointer for the reason that applies here too: ant would need a rule for when its columns being NULL mean a nil pointer.
