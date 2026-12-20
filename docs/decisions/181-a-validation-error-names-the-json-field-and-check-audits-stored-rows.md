---
id: 181
title: "A ValidationError names the JSON field, and Check audits stored rows"
area: models
status: active
tags: [ValidationError, Field, json, Query.Check, Check, b.Validate, client, 422, breaking]
issues: [340]
related: [143, 157, 176]
changed_by: []
code: [errors.go, lifecycle_hooks.go, query.go, internal/meta/meta.go]
tests: [internal/meta/json_path_test.go, tests/features/lifecycle/check_test.go, tests/features/lifecycle/validate_test.go]
---

# 181. A ValidationError names the JSON field, and Check audits stored rows

**In short:** `ValidationError.Field` is the field's JSON name, including the nested path through embedded structs, and `q.Check(ctx)` runs the model's rules over the rows a query reads. This answers issue #340's first point; the issue's entity-level `Validate[E]` for a request not yet written (point 2) stays a separate follow-up, because `Check` reads rows that are already stored.

## Decision

A client knows the JSON key it sent, `email`, never the Go field, `Email`. The handler that answered with `invalid.Field` had to map one to the other with reflection over the model's tags, in every app. `Field` is now the field's json tag name, and the Go name where there is no tag or it is `-`. This changes the value of `Field` and the `Error()` text (`ant: User.Email: ...` becomes `ant: User.email: ...`) for every existing caller, so the change is marked `fix!:`; callers that match on the old Go-name text must update. The column name was a second candidate and is wrong more often: it is ant's naming, which a client does not see. `meta.Field` keeps the JSON path as `JSON`, so nothing has to hold the struct type to find the tag.

The JSON path is the one `encoding/json` writes. The walk accumulates the json prefix through every nesting level instead of replacing it: a tagged anonymous struct nests its children under its tag (`profile.city`); an untagged anonymous embedding promotes its fields, so the three-level shape `Deep{ Addr `json:"addr"` }` where `Addr` embeds untagged `Geo{ Zip string `json:"zip"` }` gives `addr.zip`; and an explicit `ant:"embedded"` named field still nests under its json name (`Home Home `json:"home" ant:"embedded"`` encodes `{"home":{"street":..}}`) even though ant promotes its columns into the parent table, so the path is `home.street`.

Rules ran only inside a write, so a form could not be answered before anything was written. Issue #340 proposed an entity-level `Validate[E](entity)` that runs a model's rules with no database or context. This decision adds `Query.Check` instead: it reads the matching stored rows and runs their rules, returning the `ValidationError` of each failing row, joined. `Check` is a batch audit or recheck of what is stored — after a bulk import, a write done without hooks, or a periodic sweep — not a pre-write check of a request entity. The entity-level function remains the follow-up for #340 point 2, which is why the change is linked `Part of #340` rather than closing it.

`Check` streams rows through `Each`, so every row arrives as a copy; the check writes nothing and cannot change the entities it reads. It covers the rows the query selects: `Where` and `Limit` narrow the set, and with neither it reads every row. Rules name only the model's own fields, so `Include` and `IncludeJoined` cannot affect a check. `Check` therefore reads a copy of the query with those includes dropped, instead of hitting `Each`'s `ErrIncludeInEach` guard and checking nothing; dropping the joined statement as well keeps a joined include from multiplying parent rows. A failure while reading the rows is returned on its own, not joined with the failures found so far: joining them would make `errors.As(err, &invalid)` true after a failing row even when the read itself failed, and a handler would answer 422 for a dropped connection.

Rejected: naming the column, since it is not what the client sent; keeping `Field` as the Go name and adding a separate JSON field beside it, the additive form #340 proposed, because the JSON key is the name a client-facing error needs and the break is small and signalled with `fix!:`; refusing `Include` in `Check` and documenting the limitation, since rules cannot reference relation fields and dropping the includes is the useful behavior; joining a mid-stream read error with accumulated validation failures, which classifies connection failures as client errors.
