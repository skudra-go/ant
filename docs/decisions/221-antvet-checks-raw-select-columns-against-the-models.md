---
id: 221
title: "antvet checks the columns of a raw SELECT against the models"
area: tooling
status: active
tags: [antvet, analyzer, Raw, FromRaw, RawFile, raw-sql, PostgreSQL, antvet-ignore, WithNaming, WithConvention, rawsql-flag]
issues: [522]
related: [71, 83]
changed_by: []
code: [tools/antvet/analyzer/rawsql.go, tools/antvet/analyzer/analyzer.go, tools/antvet/internal/pgselect]
tests: [tools/antvet/analyzer/testdata/src/rawsql, tools/antvet/analyzer/testdata/src/renamed, tools/antvet/internal/pgselect/check_test.go]
---

# 221. antvet checks the columns of a raw SELECT against the models

**In short:** antvet reads a constant SELECT given to `ant.Raw` or `ant.FromRaw` with a PostgreSQL grammar of its own and reports a column that no model mapped to the table it names has, and stays silent on everything it cannot resolve for sure.

## Decision

Raw SQL was the one place where a renamed field or table broke a query unseen until the database refused it (#522). antvet now reads the SQL of `ant.Raw[T]` and `ant.FromRaw[T]` when the statement is a Go constant, a literal or constants joined with `+`, and reports each column that a model's table lacks, at the statement, with the table, the models mapped to it, and the field that was probably meant:

```
column emial is not in customers (Customer); did you mean Customer.Email (email)?
```

A field renamed with a tag is suggested by its own name too, so `mail` points to `Customer.Mail (e_mail)`. Otherwise the hint is the nearest column within one edit for a name under five letters and a third of its length for a longer one, where two letters swapped count as one edit, so a short name gets no hint rather than a wrong one.

**What a model maps.** A model is a type the package, or a package it imports, names as the type argument of `ant.Table`, or that has a `Configure(*ant.ModelBuilder[T])` method. A type only `ant.Fields` probes is not one: a probe is taken of any struct, such as a row a raw query fills, and a row named `Stat` would otherwise claim a table `stats` it has nothing to do with. Its table is the convention's, `internal/meta`'s `TableName`, or what its `Configure` sets with `Table` and `Schema`, read under the rules decision 83 set for `Key`: one call that always runs, with a constant. A `Configure` that may set another, in a branch, twice, after a `return`, or through a builder it hands on, makes the model's table unknown, and the model is left out. So does one that calls `View` or `ExcludeFromMigrations`: ant did not make that view or table, and the model may read only part of it. Its columns are walked as `internal/meta` walks them: `column=` tags, `-`, embedded structs with `prefix=`, and relations, which are no columns. Models mapped to one table unite their columns, and a column tagged in mixed case, such as `UserName`, is found in lower case too, as MySQL, SQLite and SQL Server match names in any case. Each package exports its models as a fact, so a query in another package is checked against them.

**The one false report left.** The models are taken as the whole table. That holds where ant's migrations made the table from them, which they now do on all five databases, but not where a project adopted a database that was there first and maps only some of a table's columns. A raw query there that reads a column no model maps is reported, though it is right. That is the case left, and the way out is the analyzer's `-rawsql=false` flag (`go vet -vettool=$(which antvet) -rawsql=false ./...`), which turns the raw SQL check off and leaves antvet's other checks on, or `//antvet:ignore` with the reason on one query.

**What stays silent.** A wrong report teaches users to ignore the tool, so where antvet cannot be sure it says nothing, as decision 83 asks:

- a statement that is not a constant, not one SELECT (or `WITH ... SELECT`, `VALUES`, a `UNION`), or not in the subset of PostgreSQL's grammar the reader knows. MySQL's backticks and `LIMIT a, b`, SQL Server's `TOP` and brackets, and SQLite's `?1` and `:name` all fall here;
- a table no model maps, which may be a view, a join table or a table of another program, even when it looks like a model's table misspelled. A table is looked up as PostgreSQL's default search path finds it: a model with no schema is in `public`;
- a column that could come from a source whose columns are unknown: a subquery, a function such as `generate_series`, a CTE, which hides a table of its name, or an unknown table in the same FROM list;
- a quoted name in mixed case, which only a naming the analyzer cannot see would give, and a quoted name with no table before it, which MySQL and SQLite may read as a string, as in `name = "bob"`;
- PostgreSQL's system columns, `ctid`, `xmin`, `xmax`, `cmin`, `cmax` and `tableoid`, which every table has;
- any name in `ORDER BY` or `GROUP BY` when the select list has an expression with no alias, which PostgreSQL names after its function, as `count` for `count(*)`;
- an output name in `WHERE` or `HAVING`, which PostgreSQL refuses but MySQL, MariaDB and SQLite take. antvet cannot tell which database a `Handle` is for, so the check holds only what all of them hold;
- a normalization form, `NFC`, `NFD`, `NFKC` or `NFKD`, in `normalize(...)` and `IS ... NORMALIZED`;
- every raw query of a package that calls `ant.WithNaming` or `ant.WithConvention` or imports one that does, since a naming function changes every name and a convention may rename any table, and of a module whose code calls either anywhere, as `main` usually does, which the package of a query does not import. That is found by reading the module's Go files as text, tests, `testdata`, `vendor` and nested modules left out, once a run, so a name in a comment counts too, which only errs toward silence. Those files are no input of the analysis, so `go vet`'s cache may keep a package's result after a `WithNaming` call is added elsewhere in the module, until the package itself changes or the cache is cleaned (`go clean -cache`).

Columns are resolved as PostgreSQL resolves them: in the innermost FROM list that has them, then outwards, so a subquery may use its outer query's columns, and `ORDER BY` and `GROUP BY` may use output names, as `WHERE` and `HAVING` may on the other databases.

**No parser dependency.** The reader is `tools/antvet/internal/pgselect`, about two thousand lines written for this. A full PostgreSQL parser for Go, `pg_query_go`, needs cgo and libpg_query, which would make antvet fail to install on machines without a C compiler; the pure-Go SQL parsers read MySQL or a generic dialect and accept or refuse PostgreSQL's casts, dollar quotes, `FILTER`, `WITHIN GROUP` and `LATERAL` in ways that would turn into wrong reports. The reader only has to name the columns a statement refers to, and give up on anything else, which is far less than a parser has to do. It lives in the nested `tools/antvet` module, so the root module gains nothing, as decision 71 requires.

**Left for later**, each a step of #522:

- `RawFile`: its SQL is in an embedded file, and an analysis pass may only read the files the driver lists, which embedded files are not.
- Whether the columns fill `T`. ant fills a struct by column name and leaves a column with no field out on purpose, as its documentation says, so an extra column is not a mistake antvet can tell from a choice.
- Other statements, other dialects, and a table a model does not map.
