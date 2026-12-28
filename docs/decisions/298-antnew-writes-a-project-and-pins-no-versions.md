---
id: 298
title: "antnew writes a project and pins no versions"
area: tooling
status: amended
tags: [antnew, templates, scaffolding, setup, routers, go-mod-tidy]
issues: []
related: [71]
changed_by: [315]
code: [tools/antnew/main.go, tools/antnew/project.go, tools/antnew/add.go, .github/workflows/antnew.yml]
tests: [tools/antnew/main_test.go]
---

# 298. antnew writes a project and pins no versions

**In short:** `tools/antnew` asks for a router, a database and a few extras, writes an ordinary project whose tests pass, and can add ant to a project that exists without editing its code.

## Decision

A new user had to put a project together from several pages: the driver, the migration command, the server, the tests. `antnew` writes one that runs, from choices given as answers or as flags. It is a module of its own with next to no dependencies (decision 315), so `go run github.com/skudra-go/ant/tools/antnew@latest` has little to fetch, and ant's own module stays as it is.

The templates name no versions. `antnew` runs `go mod tidy` in the new project, which takes the latest release of ant, the router and the driver. The migration is not a template either: `antnew` runs the project's own `migrate diff init`, so its SQL is what ant writes for that database. What this costs is that a release of any of them can break a template with no change here. The *antnew* workflow therefore builds the projects and runs their tests each week, and on every change to the tool, on all five databases.

`-add` writes the models, the migration command and a first migration into a module that exists, and adds ant to its `go.mod`. It finds the router and the driver there, stops if a file it would write exists already, and prints the lines to add by hand. It does not edit the project's code.

The project does not refer to `antnew`, so there is nothing to upgrade or remove later.

## Alternatives

- **Pinned versions in the templates.** A project would then start out of date, and each release of ant would need a change here before new projects used it.
- **A repository to clone for each combination.** There are 800 of them, and people would have to rename the module by hand.
- **Editing the router's setup in an existing project.** Where the server is built differs in every project, and a wrong guess changes code the user did not ask to have changed.
