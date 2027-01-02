---
id: 231
title: "Probe errors name the call and the fix"
area: tooling
status: active
tags: [ErrNotProbe, ErrWrongModel, ErrNotColumn, ErrNotRelation, ErrKeyType, probes, errors, runtime.Callers]
issues: []
related: [18, 224, 69]
changed_by: []
code: [model_fields.go, query_builder.go, table.go]
tests: [tests/conformance/developer_tooling/error_hints_test.go, tests/features/developer_tooling/error_text_test.go, model_fields_internal_test.go]
---

# 231. Probe errors name the call and the fix

**In short:** A probe mistake that reaches run time says which ant function got it, what it got, the models involved and what to write instead, in Go terms: `ant: pointer is not a field of a probe from ant.Fields: ant.Gt got a *int; pass a field of a probe from ant.Fields[User](), not a field of a local variable or a copy`. The sentinel leads the text unchanged and `errors.Is` matches it as before.

## Decision

The five errors a probe mistake makes said too little to act on. `ErrNotProbe` was the bare sentinel, so a log line could not tell which of a chain's twenty field pointers was wrong. Each now adds, after the sentinel's text:

- **ErrNotProbe**: the function and the pointer's Go type (`ant.Gt got a *int`), and the fix. Once the error reaches a query, the fix names that query's models (`from ant.Fields[User]()`); elsewhere it shows the general form, `as &Users.Age with var Users = ant.Fields[User]()`.
- **ErrWrongModel**: what used the field (`Where`, `OrderBy`, `GroupBy`, `Having`, `Set`, `Column`, `Omit`, `With`, `Include`, `IncludeJoined`, or the function for a join), the field and the query's models as before (`Post.Views in a query of User`), and the fix: a field of the query's probes, or join the other model (`Join`, `JoinOn`); for a relation, a relation of the query's probes and the model that owns the one used.
- **ErrNotColumn**: `User.Posts is a relation`, the function that needed a column, and the fix: use a column of `User`, or filter with `ant.Has` (`ant.HasOne` for a relation that holds one row).
- **ErrNotRelation**: `User.Name is a column`, the function that needed a relation, and the fix: a field that holds related rows.
- **ErrKeyType**: the function (`Table.Find`, `Query.Find`, `Table.DeleteByID`, `Table.FindKey`), the type passed, the model's key field and its type, and the type to pass. `FindKey` with the wrong number of parts names the key columns in order.

The detail goes in the wrapping, as decisions 69 and 224 keep it: the sentinels' texts do not change, and `errors.Is` and `KindOf` work as before. Unlike decision 224, no caller needs to read these parts as fields, so the four whose text is complete when built are `fmt.Errorf("%w: ...")`. `ErrNotProbe` is a small unexported type, because the query it reaches later adds its models to the fix.

**Each message is built once.** The error is made where the mistake is found. A query adds its models in one place, `builder.fail`, which every condition, ordering, assignment and relation of a query passes through, and only to an `ErrNotProbe` that names none yet: a mistake inside a subquery names the subquery's model, and the outer query leaves it. It copies the error rather than changing it, since a condition can be shared by queries of different models.

**The function name comes from the stack.** These mistakes are found in `fieldOf` and `relation`, which some 25 public functions reach through helpers shared by conditions, orderings, assignments, includes and configuration. On the error path only, `calledName` walks `runtime.Callers` with `runtime.CallersFrames` (which gives inlined calls their frames) outward while frames are in package `ant` itself, not a subpackage, skips closures, range-over-func bodies and unexported functions, and takes the outermost exported one before the application's code: `Table.Include`, not the helpers it calls. Generic instantiations, which hold shape names with spaces, dots, parentheses and nested brackets, are dropped with a depth counter, so `ant.(*Query[go.shape.struct { ... }]).OrderBy` reads `Query.OrderBy`. An `ErrWrongModel` found at the terminal call says the clause that used the field instead, as the stack there holds only the terminal.

**No field-name guessing.** For a pointer that is not a probe field, ant knows its type and nothing else. Offsets of a local copy are not tied to a model, and two fields of one type are indistinguishable, so a "did you mean `&Users.Age`?" would be wrong as often as right. The fix names the probe to take the field from, and antvet, which sees the source, suggests the field (decision 232).

## Consequences

- The happy path is unchanged: no stack walk, no allocation and no extra work unless an error is being built. The allocation budgets in `tests/benchmarks` stay as they were.
- A failing call costs a stack walk of a few microseconds, once per mistake.
- Code that compared these errors with `==` was already broken for `ErrNotColumn`, `ErrNotRelation`, `ErrWrongModel` and `ErrKeyType`, which were wrapped before; `ErrNotProbe` from a field pointer is now wrapped too. `errors.Is` is what the docs have always said to use.
- The function a message names depends on the stack: a wrapper the application writes around an ant call is not named, as it is not ant's.

## Rejected alternatives

- Passing the function's name down explicitly: every one of the some 25 public callers, and the helpers between them and `fieldOf`, would carry a string on every call, happy path included, and a new caller that forgot it would name the wrong function.
- Guessing the field from the pointer's type or offset, for the reasons above.
- Changing the sentinels' texts to hold the fix: code and logs match them, and the fix depends on the call.
- Naming antvet in the error text: the error is for the moment the mistake is made, and how to catch it earlier belongs in the docs.
