---
id: 215
title: "antvet reaches golangci-lint, the editor and CI as one analyzer"
area: tooling
status: active
tags: [antvet, golangci-lint, module-plugin, editor, gopls, vscode, github-actions, ci]
issues: [518]
related: [83, 191]
changed_by: []
code: [tools/antvet/plugin/plugin.go, tools/antvet/action.yml, .github/workflows/pr-ci.yml]
tests: [tools/antvet/plugin/plugin_test.go, tools/antvet/plugin/testdata]
---

# 215. antvet reaches golangci-lint, the editor and CI as one analyzer

**In short:** `tools/antvet/plugin` registers antvet's one analyzer as a golangci-lint module plugin that takes no settings and refuses any; editors get its reports through golangci-lint, since gopls cannot load it; and `tools/antvet/action.yml` builds antvet from the action's own ref and runs it through `go vet`, marking each report on its line.

## Decision

antvet ran only as `go vet -vettool`, a step most teams never add, so its reports reached nobody who did not go looking (#518). Each new place runs the same `analyzer.Analyzer`, so a report means the same thing everywhere and nothing has to be kept in step.

**golangci-lint.** The plugin registers under `antvet`, which golangci-lint looks up by the name of the block under `linters.settings.custom`, and asks for types, since antvet compares models and keys as types. antvet has no options, so the plugin decodes its settings into an empty struct with unknown fields refused: a `settings:` key, misspelled or invented, stops the run with an error rather than doing nothing. An option added later becomes a field of that struct, and older configurations, which have none, keep loading. golangci-lint computes analysis facts for module plugins too, so probes and keys declared in another package reach antvet as they do under `go vet`; the sample module in `plugin/testdata` declares them in one package and uses them in another to pin that.

**The editor.** gopls runs only the analyzers compiled into it and loads no others, and the VS Code extension runs `go vet` only with gopls off. So the documented route is golangci-lint's: the extension's `go.lintTool: golangci-lint-v2` with `go.alternateTools` pointing at the `custom-gcl` that `golangci-lint custom` builds, and the same binary in GoLand or golangci-lint-langserver. No language server of ant's own: it would duplicate what golangci-lint's integrations already do in every editor.

**CI.** The action builds antvet from `github.action_path`, which holds `tools/antvet` at the ref the caller pinned, rather than installing a version given as an input. The analyzer then always matches the action, a commit SHA works as well as a tag, and ant's own CI tests the action's current code with `uses: ./tools/antvet`. It runs `go vet` rather than golangci-lint, so a project needs no `.custom-gcl.yml` to use it, and it turns each `file:line:col: message` into an error annotation with the file made relative to the repository, which go vet's paths, relative to the working directory, are not. A project that already builds `custom-gcl` runs that in CI instead.

**ant's own CI.** The `antvet-plugin` job builds `custom-gcl` from this checkout with the golangci-lint version the `golangci` job installs, passed as `--version`, lints the sample, and fails unless the reports are exactly the lines marked with a `want` comment. It also runs the action on the sample's package that has no reports, so its build and run steps are exercised without putting annotations on every pull request. It is not required: `golangci-lint custom` clones golangci-lint from GitHub, and an outage there should not block a merge. `make vet` still runs antvet on ant through `go vet`, as decision 83 has it.
