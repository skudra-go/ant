---
id: 315
title: "antnew asks with arrow keys and lays projects out by layer"
area: tooling
status: active
tags: [antnew, prompts, arrow-keys, terminal, raw-mode, templates, layout, folders]
issues: []
related: [298]
changed_by: []
code: [tools/antnew/prompt.go, tools/antnew/console_windows.go, tools/antnew/console_other.go, tools/antnew/project.go]
tests: [tools/antnew/prompt_test.go, tools/antnew/main_test.go]
---

# 315. antnew asks with arrow keys and lays projects out by layer

**In short:** `antnew` lists its choices and moves through them with the arrow keys, at the cost of the `golang.org/x/term` module, and the project it writes has users and posts in `models`, `services` and `router` folders.

## Decision

The questions of decision 298 were answered by typing a number. The up arrow, which people press in a list, then did what the terminal does with it, and put the last shell command into the answer. `antnew` now reads keys itself: arrows or `j` and `k` move, space marks, enter takes, a digit jumps to its choice, and Ctrl+C stops with exit code 130.

Reading keys needs the terminal in raw mode, which the standard library cannot set. `golang.org/x/term` can, and brings only `golang.org/x/sys`. Where the terminal cannot do it (`TERM=dumb`, input that is piped), the numbered questions are still there. A lone Escape is ignored, because an arrow key starts with the same byte and can arrive in two reads.

A project had one model and its handlers in one package, which showed neither a relation nor where the next file goes. It now has two models, users and their posts, and a folder for each layer: `models` has the tables, `services` the queries and rules, `router` the HTTP side. `app.go`, `config.go` and `services.go` in the root connect them. The migration command imports `models` alone, so a service that no longer compiles after a model changed does not stop `migrate diff`.

`-models` names the folder of the models. It was `-store`, which still works.

## Alternatives

- **A prompt library, such as huh.** It would bring a few dozen modules to a program that people run once with `go run`.
- **A folder for each feature (`users`, `posts`).** Models that refer to each other would then import each other, which Go refuses.
- **UUID keys.** They are a fair choice for a service, and they make the first `curl` in the README harder to type. The key is declared once, in `models/base.go`.
