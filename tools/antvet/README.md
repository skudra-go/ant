# antvet

antvet finds ant mistakes that compile but fail when the query runs: a field pointer that is not from a probe, a condition on the wrong model, a `Find` key of the wrong type, a `DeletedAt` field whose type is not `ant.DeletedAt`, so deletes remove rows for good, and changes saved through a context that did not load them. [antorm.dev/tooling/antvet](https://antorm.dev/tooling/antvet) says what it reports and how to silence a report.

It is one analyzer, and it runs in four places:

- [go vet](#go-vet), in a terminal or a script.
- [golangci-lint](#golangci-lint), as a module plugin, so its reports come with your other linters', and through golangci-lint [in the editor](#in-the-editor).
- [A GitHub Action](#in-ci) that marks each report on the pull request.
- [go test](#go-test), from Go 1.28 and behind an experiment.

## Set it up

With Go 1.24 or later, one step adds antvet to your module as a tool, and one runs it:

```sh
go get -tool github.com/skudra-go/ant/tools/antvet/cmd/antvet@latest
go vet -vettool="$(go tool -n antvet)" ./...
```

In PowerShell, quote the whole flag:

```powershell
go vet "-vettool=$(go tool -n antvet)" ./...
```

The `tool` line in your `go.mod` pins the version, so everyone who builds the module runs the same antvet, and `go get -tool ...@<version>` upgrades it.

To see reports with your other linters', build [antvet into golangci-lint](#golangci-lint). To fail a pull request on them, use [the GitHub Action](#in-ci).

When a field pointer comes from an ordinary variable and exactly one probe of its model is in sight, in the same package or in a package the file already imports, the report carries a fix that swaps the variable for the probe: `&u.Age` becomes `&Users.Age`. antvet adds no import, and offers no fix when no probe or several are in sight. `go vet` prints the fix, `golangci-lint run --fix` applies it, and editors that run golangci-lint offer it as a quick fix. A variable the fix leaves unused is yours to delete.

antvet also reports names that ant has renamed, such as `Unfiltered`, now `AllRows`. It leaves out a function that is marked `Deprecated:` itself. After an upgrade, one command rewrites them all:

```sh
go fix -fixtool=$(which antvet) ./...
```

## go vet

Without the tool directive, install the binary:

```sh
go install github.com/skudra-go/ant/tools/antvet/cmd/antvet@latest
go vet -vettool=$(which antvet) ./...
```

```text
main.go:32:31: condition on User in a query of Post
main.go:33:28: Find key is string, and User has a key of type int64
```

go vet exits with 1 when antvet reports, so the line fails a build.

## go test

Go 1.28 can run analyzers in `go test`, behind `GOEXPERIMENT=vetfiles`. A package that antvet reports on then fails before any of its tests runs, as if it did not compile. Add a file named `go.vet` next to your `go.mod`:

```text
enable ./... github.com/skudra-go/ant/tools/antvet/gotest.Analyzer
```

Then add antvet to the module, and run the tests:

```sh
go get github.com/skudra-go/ant/tools/antvet/gotest@latest
GOEXPERIMENT=vetfiles go test ./...
```

```text
store.go:33:31: condition on Post in a query of User
go.vet:1:1: from analyzer "antvet" (github.com/skudra-go/ant/tools/antvet/gotest.Analyzer), enabled here
FAIL	example.com/shop [build failed]
```

Without the experiment, and before Go 1.28, `go test` ignores the file. Go plans to turn it on for everyone in 1.29, and the format can still change until then.

## golangci-lint

golangci-lint loads a module plugin only into a golangci-lint built with it. Add `.custom-gcl.yml` next to your `go.mod`, with the version of golangci-lint you use and the antvet release to build in:

```yaml
version: v2.15.0
plugins:
  - module: github.com/skudra-go/ant/tools/antvet
    import: github.com/skudra-go/ant/tools/antvet/plugin
    version: latest # or a version, to pin it
```

Then build it. `golangci-lint custom` writes the binary `./custom-gcl`, which runs everything golangci-lint does, plus antvet:

```sh
golangci-lint custom
```

Enable antvet in `.golangci.yml`. The block's name must be `antvet`, the name the plugin registers:

```yaml
version: "2"
linters:
  enable:
    - antvet
  settings:
    custom:
      antvet:
        type: module
        description: checks ant code for what the compiler cannot see
```

```sh
./custom-gcl run ./...
```

```text
main.go:32:31: condition on User in a query of Post (antvet)
main.go:33:28: Find key is string, and User has a key of type int64 (antvet)
```

antvet has no settings. A `settings:` block under `antvet` must be empty: any key in it stops the run with `antvet has no settings: ... unknown field`, so a misspelled option does not pass silently. `//nolint:antvet` works as for any linter, beside antvet's own `//antvet:ignore`.

Add `custom-gcl` to `.gitignore`, and rebuild it when you change either version in `.custom-gcl.yml`.

## In the editor

gopls runs only the analyzers built into it, and cannot load antvet. Editors show antvet's reports through golangci-lint instead, with the `custom-gcl` built above.

**VS Code**, with the Go extension (tested with v0.58). In `.vscode/settings.json`:

```json
{
  "go.lintTool": "golangci-lint-v2",
  "go.alternateTools": {
    "golangci-lint-v2": "/absolute/path/to/your/project/custom-gcl"
  }
}
```

`go.alternateTools` takes an absolute path, or the name of a binary in `GOBIN`, `GOPATH/bin` or `PATH`; it does not expand `${workspaceFolder}`. The extension lints the package on each save (`go.lintOnSave`, `package` by default) and shows the reports as warnings in the file and the Problems panel. `go.vetFlags` with `-vettool` does not help: the extension runs `go vet` only when gopls is off.

**GoLand** has golangci-lint built in: in *Settings > Tools > Golangci-lint*, set the executable to `custom-gcl`.

**Neovim, Helix, Zed and other LSP editors** can run golangci-lint through [golangci-lint-langserver](https://github.com/nametake/golangci-lint-langserver). Give it `custom-gcl` in place of `golangci-lint` in its `command` setting.

## In CI

### The antvet action

`tools/antvet` is a composite GitHub Action. It builds antvet from the ref you use it at, runs it through `go vet`, and marks each report on its line in the pull request. It needs Go set up first:

```yaml
name: antvet
on: pull_request

permissions:
  contents: read

jobs:
  antvet:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version-file: go.mod
      - uses: skudra-go/ant/tools/antvet@main # or a commit SHA, or a tools/antvet/vX.Y.Z tag
```

| Input | Default | What it does |
| --- | --- | --- |
| `packages` | `./...` | the packages to check, as `go vet` takes them, separated by spaces |
| `working-directory` | `.` | the directory of the module to check, for a module that is not at the repository's root |

The step fails when antvet reports, and the run's summary counts the reports. Pin a commit SHA or a `tools/antvet/vX.Y.Z` tag rather than `main`: the ref fixes the antvet you get, so a change to antvet cannot fail your build on its own.

### golangci-lint in CI

With the plugin, CI runs the same `custom-gcl` the editor does:

```yaml
      - uses: golangci/golangci-lint-action@v9
        with:
          version: v2.15
          install-only: true
      - run: golangci-lint custom --version "v$(golangci-lint version --short)"
      - run: ./custom-gcl run ./...
```

`--version` builds the plugin into the golangci-lint the action installed, whatever `.custom-gcl.yml` says.

## Developing antvet

- `analyzer` is the analyzer, tested with `analysistest` against `analyzer/testdata`.
- `cmd/antvet` is the `go vet` tool.
- `plugin` registers the analyzer with golangci-lint. `plugin/testdata` is a small module with one report of each kind, the sample that `go test ./plugin` checks through the registered plugin, and that CI's `antvet-plugin` job lints with a golangci-lint built by `golangci-lint custom`. To do the same by hand:

  ```sh
  cd tools/antvet/plugin/testdata
  golangci-lint custom --destination /tmp/antvet-gcl
  /tmp/antvet-gcl/custom-gcl run ./...   # three reports in shop/shop.go
  ```

- `action.yml` is the GitHub Action.
