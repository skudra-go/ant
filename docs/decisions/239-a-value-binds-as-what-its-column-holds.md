---
id: 239
title: "JSON on MySQL and bytes on SQL Server bind as what their column holds"
area: values
status: active
tags: [JSON, RawMessage, varbinary, nvarchar, bind, TypedBytes, mysql, sqlserver]
issues: [545, 546]
related: [196, 217]
changed_by: []
code: [dialect/json.go, dialect/bind.go, dialect/syntax.go, internal/meta/meta.go, internal/meta/json.go, internal/meta/read.go, qb/qb.go]
tests: [tests/conformance/value_handling/stored_bytes_test.go, dialect/json_test.go, dialect/sqlserver/bytes_test.go]
---

# 239. JSON on MySQL and bytes on SQL Server bind as what their column holds

**In short:** MySQL compares a JSON column with `CAST(? AS JSON)`, and on SQL Server a `json.RawMessage` binds as text and a NULL for a binary column as a binary NULL.

## Decision

**MySQL.** It takes text beside a JSON column for a JSON string, which equals no object or array, so `Eq` and `In` matched nothing, and an update by them changed nothing (#545). `qb.Column.JSON` says a column holds JSON, set where every condition gets its column, from the column type the model names or the one migrations give its Go type. The renderer then casts the value. Going by the value's type instead would cast beside a text column that holds JSON, where the cast matches nothing. `LIKE` is left alone, as it reads the column as text.

**SQL Server.** go-mssqldb sends bytes as `varbinary` and a NULL of no type as `nvarchar`. The server refuses the second in a binary column (#546). It accepts the first in an `nvarchar` one, and reads the bytes as UTF-16, so a `json.RawMessage` was stored as other characters, with no error. A value of bytes now binds by the column ant gives its type: as a string for `json.RawMessage` and a type whose `ColumnType` is text, and as bytes, NULL or not, for the rest.

## Consequences

- A `json.RawMessage` in a column whose type the model names as binary, as `b.Column(&X.Payload).Type("varbinary(max)")`, binds as bytes. One in a binary column the model says nothing about, as in a table ant did not make, is refused by SQL Server (error 257), which no value suits both that column and the text one ant makes: name the type.
- A `[]byte` in a column the model makes `nvarchar` is still stored as UTF-16. Use a string.
- A `json.RawMessage` that ant wrote to SQL Server before holds the wrong characters.
