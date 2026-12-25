---
id: 290
title: "go test can run antvet from a go.vet file"
area: tooling
status: active
tags: [antvet, ErrWrongModel, ErrNotProbe, go-test, vetfiles, analysis]
issues: [520]
related: [232]
changed_by: []
code: [tools/antvet/gotest/gotest.go]
tests: [tools/antvet/gotest/gotest_test.go]
---

# 290. go test can run antvet from a go.vet file

**In short:** Nothing in Go can make a column of another model a compile error while columns are written `&Users.Age`. From Go 1.28, behind an experiment, `go test` can refuse to run a package that antvet reports on, so antvet has a package for it. ant doesn't yet turn that on for the programs that import it.

## Decision

### Why the compiler can't do it

Decision 232 tried the ways around one by one. They fail for one reason: the type of `&x.f` is a pointer to the field's type, and it holds nothing of `x`. `&Users.Age` and `&Posts.Views` both have the type `*int`. Any call that compiles with one compiles with the other, whatever the function, its type parameters or its result.

So the model has to reach the call in another expression. Those that carry it are a closure, a type argument, a struct literal such as `User{Age: 18}`, a field type of its own, or generated code. Decision 232 rejected all but the literal, which can only say that a field equals a value, and can't tell `Age: 0` from no condition at all. Go 1.28 adds no other. golang/go#83801, a descriptor of a field that keeps its struct, would, and is open.

### What go test can do

Go 1.28 previews `go.vet` files behind `GOEXPERIMENT=vetfiles`, planned for Go 1.29 (golang/go#82464). A line in one names an analyzer, and `go test` runs it and fails a package that it reports on, before any test runs:

```text
store.go:33:31: condition on Post in a query of User
go.vet:1:1: from analyzer "antvet" (github.com/skudra-go/ant/tools/antvet/gotest.Analyzer), enabled here
FAIL	demo [build failed]
```

`go test` takes only analyzers with the types of the standard library's `go/analysis`, new in 1.28. golangci-lint and `unitchecker` take those of `golang.org/x/tools`. `tools/antvet/gotest` converts between the two, in files that need Go 1.28, so there is still one analyzer. A project turns it on with one line in the `go.vet` file at its root:

```text
enable ./... github.com/skudra-go/ant/tools/antvet/gotest.Analyzer
```

### What waits for Go

A `go.vet` file beside ant's own package could say `enable importers` instead. Every program that imports ant would then get the check from `go test` with nothing to set up. That worked in a prototype with Go 1.28rc1, and is what to do once the design is final. It isn't done now because:

- The design is not accepted yet. A release of ant can't be changed after the fact if the file's syntax is.
- A program's `go.mod` has to list antvet's module. With the experiment on, `go test` in a program that hasn't run `go mod tidy` stopped with `no required module provides package`, or with `updates to go.mod needed` when ant's `go.mod` required antvet. Everyone who uses ant would meet that on the day they move to the Go version that turns it on, so it needs a release note, and ant's `go.mod` has to require antvet first.
- Every report would fail someone's tests. Only the two that are always an error when the query runs, a column of another model and a pointer that is not from a probe, should be on for everyone.

## Alternatives

- **A test helper that runs antvet**, called from a test in each project. It needs a line in each project as well, and runs the analyzer outside `go test`'s cache.
- **Moving antvet to `go/analysis` altogether.** It would need Go 1.28, and golangci-lint's plugins take the other types.
