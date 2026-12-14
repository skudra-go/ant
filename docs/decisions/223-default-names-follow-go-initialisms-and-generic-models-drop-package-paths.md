---
id: 223
title: "Default names follow Go initialisms, and generic models drop package paths"
area: models
status: active
tags: [naming, ColumnName, TableName, generics, initialism, breaking]
issues: [207]
related: [67]
changed_by: []
code: [internal/meta/meta.go]
tests: [internal/meta/meta_test.go, tests/features/model_definition/table_name_test.go]
---

# 223. Default names follow Go initialisms, and generic models drop package paths

**In short:** `IDs` maps to `ids`, `MediaIDs` to `media_ids`, `IPv4Address` to `ipv4_address` and `OAuth2Token` to `oauth2_token`. A name that already ends in a plural s is not pluralised again. A generic model is named by its type and its type arguments without their packages: `Wrap[models.User]` maps to `wrap_users`.

## Decision

The snake-case rule split a name where an uppercase letter followed another and came before a lowercase one. That handles `HTTPPort`, but Go style writes plural initialisms as `IDs` and `URLs` and versions as `IPv4`, and those became `i_ds`, `ur_ls` and `i_pv4`. `Raw` matches columns to fields by these names and skips a column with no field, so `SELECT ... AS media_ids` left `MediaIDs` empty with no error. A generic model took its table from `reflect.Type.Name()`, which spells the type arguments with their import paths: `wrap[example.com/app/models.user]s`, past PostgreSQL's 63 bytes (#207).

The rules now:

- **A plural s stays with its initialism.** An uppercase run followed by one `s` that ends the run (the next character is the end, an uppercase letter or a digit) is one word: `IDs` is `ids`, `URLsByName` is `urls_by_name`.
- **A version letter stays too.** An initialism followed by one lowercase letter and a digit is one word: `IPv4Address` is `ipv4_address`.
- **OAuth is one word:** `oauth_token`, `oauth2_token`. It is the one initialism Go writes in mixed case that the rules above would split.
- **A digit followed by an uppercase letter starts a word:** `S3Bucket` is `s3_bucket`, `Base64URL` is `base64_url`.
- **A table name already plural is kept.** A name ending in an s after a consonant is taken as plural (`json_tags`, `settings`, `user_stats`, `news`). One ending in ss, us, is, as or os is singular and gets es (`addresses`, `statuses`, `aliases`). The x, ch, sh and y rules are unchanged.
- **A generic model** is named by its type name followed by each type argument's name, capitalised, with package paths and the keywords map, chan, func, struct and interface left out: `Pair[string, models.User]` is `PairStringUser`, so `pair_string_users`. The same name gives the default many-to-many pivot columns and the `<Owner>ID` field a has-one or has-many relation looks for.

`WithNaming`'s table function still receives `reflect.Type.Name()`, as it always has, so a function written against it keeps working.

## Consequences

This is a breaking change for a database created with the old names. Columns and tables whose names change: fields with a plural or versioned initialism (`i_ds`, `media_i_ds`, `i_pv4_address`, `o_auth_token`), a digit before an uppercase letter (`base64url`), models whose name ends in a plural (`json_tagses`, `settingses`), and generic models. An upgrade either renames them in a migration, or keeps the old name with an `ant:"column=..."` tag or `b.Table`. `ant migrate` with `drift` shows which.

One name splits worse than before: an initialism followed by a word that starts with `s` and a capital, as `URLIsValid`, is now `urlis_valid`. Such a field needs an `ant:"column=..."` tag.

## Alternatives considered

- **A list of known initialisms**, as golint keeps. It still needs the plural and version rules, and any list misses a project's own (`SKU`, `VAT`); the rules above need no list.
- **Refusing a generic model without `b.Table`.** Safe, but every generic model would need boilerplate for a name the convention can give.
- **Keeping the old rule behind an option.** The old names were wrong for the cases that changed; a tag or `b.Table` keeps an existing name without a second naming mode to maintain.
