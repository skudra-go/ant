---
id: 316
title: "Open refuses models written for another tool"
area: models
status: active
tags: [Open, Id, NoKey, TableName, protobuf, timestamppb, oneof, ErrBadSchema, ErrNoKey, breaking]
issues: [301]
related: [125, 152, 180]
changed_by: []
code: [model_misread.go, internal/meta/proto.go, model_schema.go, errors_kind.go]
tests: [tests/features/model_definition/habits_test.go, internal/meta/proto_test.go]
---

# 316. Open refuses models written for another tool

**In short:** a key spelled `Id`, a `TableName` method, a protobuf message used as a field and a few more habits from generators and other ORMs opened and went wrong later; `Open` now refuses each one and says what to write.

## Decision

Decision 125 refuses a model that ant would misread. These still opened:

- **A field `Id` and no key**, as `protoc-gen-go` spells it. The table had no primary key, every insert stored id 0, and `SaveChanges` wrote nothing. `Find` had an error for it (#301), and by then the rows were wrong. `b.Key(&...Id)` or `b.NoKey()` settles it. A view needs neither.
- **`TableName() string`**, from GORM and Bun, that names another table than ant would use. A name given with `b.Table` or by a convention wins, so a struct shared with GORM can keep the method. A tag on a `Table` field was ignored as well.
- **A protobuf message as a field**, such as `*timestamppb.Timestamp`. ant took the pointer for a relation and asked for a foreign key, and giving the field a column type failed as "a relation, not a column". The error now names the Go type to use. A message is known by its `ProtoReflect` method, so ant imports no protobuf module.
- **A oneof inside `ant.JSON`**. `encoding/json` writes the interface and can't read it, so the insert worked and every later read of the row failed.
- **A struct of nothing but a `time.Time`**, which OpenAPI generators make for a date. A pointer to one was a relation, and PostgreSQL stored the text Go prints for it.
- **A model with no column**, whose `CREATE TABLE` most databases refuse.

A message whose fields are all plain columns still works as a model, and is let through.

`KindOf` answers `KindInvalid` for `ErrNoAssignment`. An update with nothing to set is almost always an empty `PATCH`, which is the client's to fix, and it was a 500.

## Alternatives

- **Take `Id` as the key.** It would give existing tables a primary key in their next migration, and leave two spellings of one rule.
- **Call `TableName`.** It would move a model to another table on an upgrade, with no error. The method can be there for GORM alone.
- **Map `*timestamppb.Timestamp` to a time column.** It needs a way to bind and scan the type on each of the five databases, and a dependency or reflection to do it. `time.Time` and one call to convert do the same. It can still be added, as the field is refused today.
- **Refuse every message as a model.** Some work, and people have them.
