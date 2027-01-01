# Decisions

Why ant works the way it does. Each decision has a file of its own, `NNN-short-title.md`, named by its number. Numbers never change: code comments, issues, and pull requests cite them as "decision 79".

## Find the ones that apply

- **Before changing a file**, look it up under [By file](#by-file) and read those decisions. A change that contradicts one needs a new decision, not a quiet edit.
- **By topic**, use [By tag](#by-tag), or search the headers: `rg -l '^tags: .*savepoint' docs/decisions`.
- **By area**, use [By area](#by-area).
- **What changed later**: `rg -l '^status: (amended|superseded)' docs/decisions`. Each file says what changed it.
- **What an issue led to**: `rg -l '^issues: .*\b224\b' docs/decisions`.

## How a file reads

```markdown
---
id: 79
title: "A tracking context serves one operation at a time"
area: tracking
status: amended
tags: [ErrConcurrentUse, claims, rollback, hooks, UseTx]
issues: [4]
related: [29, 31, 99]
changed_by: []
code: [ant.go, tx.go, internal/track/track.go]
tests: [tests/concurrency, tests/features/change_tracking/concurrent_use_test.go]
---

# 79. A tracking context serves one operation at a time

**In short:** one sentence on what ant does because of it.

> **Amended.** What no longer holds, and what changed it.

## Decision

The text as it was decided.
```

| Field | Meaning |
|---|---|
| `area` | The group in the index: `models`, `values`, `relations`, `queries`, `writes`, `tracking`, `transactions`, `hooks`, `errors`, `dialects`, `migrations`, `performance`, `observability`, `security`, `testing`, `tooling`, `process` |
| `status` | `active`: the code does this. `amended`: a later decision, or the note, changes part of it. `superseded`: replaced, and kept for its reasons. `historical`: a record of process or history, with no rule the code keeps. `pending`: copied here from a pull request that has not merged yet (`pr` names it) |
| `tags` | Words to search for: API names in their Go form, and the topic |
| `issues` | The GitHub issues the decision cites |
| `related` | Other decisions it builds on or that build on it |
| `changes` | For a pending decision, the decisions it will amend once merged |
| `changed_by` | Later decisions that amended or replaced it |
| `code`, `tests` | The files that carry it out and the tests that hold it, from the repository root |

The `## Decision` text stays as it was decided. When the code moves on, write a new decision, set the old one's `status` and `changed_by`, and add a note under its summary, rather than rewriting its reasons.

## Add a decision

1. Take the next number: `ls docs/decisions | tail -2`. Two branches may take the same one; whichever merges second renumbers.
2. Copy the header above, with `status: active`: the decision merges with the code it describes.
3. Write what was wrong, citing the issue, what ant does now, and each alternative that was rejected and why. Write it for someone who has not seen the issue.
4. Mark any decision it changes: `status: amended` or `superseded`, its number in their `changed_by`, and a note under their summary.
5. Run `go test ./tests/docs -update`, which checks every header and the paths it names, and rewrites the index below.

## History

The first decisions record where the implementation brief (`task.md`, removed from the repository after the first release and still in its history) was ambiguous or needed refining, and what was chosen. Where the brief left a choice open, the option closest to EF Core was taken. The signatures were compiled with Go 1.27.3 against a stub on 2026-10-31.

On 2026-11-20 the decisions moved from one file, `docs/DECISIONS.md`, to a file each, and each was checked against the code. The statuses and notes say what was found. The text of every decision is unchanged.

## Index

<!-- index: written by go test ./tests/docs -update -->

### By area

#### Models and mapping

| # | Decision | Status | Tags |
|---|---|---|---|
| [19](019-a-zero-generated-key-means-assign-one.md) | A zero generated key means "assign one" | active by [150](150-a-zero-key-nothing-fills-is-refused.md) | `generated-key` `NotGenerated` `zero-value` `primary-key` |
| [21](021-configuration-runs-when-a-context-opens.md) | Configuration runs when a context opens | active | `Configure` `Open` `Fields` `probes` `table-name` |
| [41](041-automatic-timestamps.md) | Automatic timestamps | active | `timestamps` `CreatedAt` `UpdatedAt` `utc` `NoTimestamps` `microseconds` |
| [66](066-several-models-can-share-a-table.md) | Several models can share a table | active by [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md) | `Discriminator` `table-splitting` `b.Table` `ErrBadSchema` `Open` `SchemaOf` `Configure` |
| [67](067-naming-and-conventions-are-global.md) | Naming and conventions are global | active | `WithNaming` `WithConvention` `naming` `global` `Open` `model-registry` |
| [87](087-an-embedded-field-must-be-a-struct-value.md) | An embedded field must be a struct value | active | `embedded` `pointer` `reflection` `meta` `model-error` |
| [100](100-probes-are-named-after-their-model-in-the-plural.md) | Probes are named after their model, in the plural | active | `probe` `naming` `Fields` `convention` `plural` `tests` |
| [101](101-probes-are-pinned.md) | Probes are pinned | active | `probe` `Pinner` `runtime.Pinner` `gc` `Resolve` `field-pointer` |
| [125](125-open-refuses-a-model-it-would-misread.md) | Open refuses a model it would misread | active | `Open` `tags` `ErrBadSchema` `relations` `embedded` `ManyToMany` `PivotColumns` `netip` |
| [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) | A field can't ask for two things ant can't both do | active | `Open` `tags` `ErrBadSchema` `readonly` `writeonly` `immutable` `computed` `version` `token` `embedded` `DeletedAt` `Generated` |
| [150](150-a-zero-key-nothing-fills-is-refused.md) | A zero key that nothing fills is refused | amended by [178](178-a-zero-key-names-a-generator-of-its-own-type.md), [345](345-a-key-that-is-the-parents-is-not-generated.md) | `primary-key` `uuid` `zero-value` `GenerateKey` `default` `ErrZeroKey` |
| [151](151-deletedat-is-a-time-or-null-in-json.md) | DeletedAt is a time or null in JSON | active | `DeletedAt` `soft-delete` `JSON` `MarshalJSON` |
| [152](152-open-refuses-values-the-driver-cannot-take.md) | Open refuses values the driver can't take | active | `Open` `ErrNoColumnType` `driver` `slice` `map` `struct` `PlainValues` `Table` |
| [168](168-ids-uuidv7-makes-a-uuid-of-any-16-byte-type.md) | ids.UUIDv7 makes a UUID of any 16-byte type | amended by [179](179-time-ordered-ids-increase-within-a-millisecond.md) | `ids.UUIDv7` `ids.UUID` `GenerateKey` `uuid` `keys` `text` |
| [176](176-ants-structs-have-camelcase-json-keys.md) | ant's structs have camelCase JSON keys | active | `json` `Base` `Page` `CursorPage` `Point` `Partition` `metrics` `breaking` |
| [178](178-a-zero-key-names-a-generator-of-its-own-type.md) | A zero key names a generator of its own type | active | `ErrZeroKey` `GenerateKey` `ids.UUIDv7` `ids.UUID` `zero-value` |
| [179](179-time-ordered-ids-increase-within-a-millisecond.md) | Time-ordered IDs increase within a millisecond | active | `ids.UUIDv7` `ids.UUID` `ids.ULID` `monotonic` `uuid` `keys` |
| [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) | A ValidationError names the JSON field, and Check audits stored rows | active | `ValidationError` `Field` `json` `Query.Check` `Check` `b.Validate` `client` `422` `breaking` |
| [185](185-an-unexported-embedded-struct-promotes-its-exported-fields.md) | An unexported embedded struct promotes its exported fields | active | `embedded` `unexported` `reflection` `meta` `encoding/json` |
| [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md) | A base struct's Configure runs on every model that embeds it | active | `Configure` `ModelBuilder` `embedded` `Base` `GenerateKey` `Mixin` |
| [216](216-unix-milliseconds.md) | UnixMilli, and stamped Unix times held as stored | active | `UnixTime` `UnixMilli` `CreatedAt` `UpdatedAt` `timestamps` |
| [217](217-a-probe-reaches-inside-a-json-column.md) | A probe reaches inside a JSON column | active | `probe` `JSON` `ant.JSON` `json-path` `field-pointer` `Resolve` `Eq` `Pluck` `ErrJSONPath` |
| [223](223-default-names-follow-go-initialisms-and-generic-models-drop-package-paths.md) | Default names follow Go initialisms, and generic models drop package paths | active | `naming` `ColumnName` `TableName` `generics` `initialism` `breaking` |
| [228](228-naming-callbacks-receive-the-default-name.md) | Naming callbacks receive the default name | active | `WithNaming` `naming` |
| [282](282-validate-checks-an-entity-before-any-write.md) | Validate checks an entity before any write | active | `Validate` `ValidationError` `b.Validate` `rules` `handler` `422` `api` |
| [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) | An enum on a slice is an array of the enum on PostgreSQL | active | `postgres` `enum` `ColumnBuilder.Enum` `array` `Values` `InsertFrom` `"42846"` |
| [316](316-open-refuses-models-written-for-another-tool.md) | Open refuses models written for another tool | active | `Open` `Id` `NoKey` `TableName` `protobuf` `timestamppb` `oneof` `ErrBadSchema` `ErrNoKey` `breaking` |
| [345](345-a-key-that-is-the-parents-is-not-generated.md) | A key that is the parent's is not generated | active | `primary-key` `foreign-key` `shared-key` `one-to-one` `HasOne` `ErrZeroKey` `identity` `NotGenerated` |
| [363](363-a-base-structs-filter-is-moved-to-the-models-table.md) | A base struct's filter is moved to the model's table | active | `Filter` `Configure` `ModelBuilder` `embedded` `Base` `tenant` `qb` |

#### Values and types

| # | Decision | Status | Tags |
|---|---|---|---|
| [42](042-converters-are-scanner-and-valuer.md) | Converters are Scanner and Valuer | active | `Scanner` `valuer` `JSON` `Array` `converter` `custom-types` |
| [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) | Every time is bound in UTC where columns keep no zone | active by [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) | `utc` `time` `sql-null` `nulltime` `DeletedAt` `raw-query` `sqlserver` `sqlite` |
| [95](095-in-means-eq-and-other-value-rules.md) | In means Eq, and other value rules | amended by [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md), [146](146-ne-matches-null-as-go-does.md) | `In` `NotIn` `Eq` `null` `any-array` `secure.Value` `UnixTime` `utf8` |
| [109](109-numbers-inside-an-interface-read-as-json-number.md) | Numbers inside an interface read as json.Number | active | `json.Number` `UseNumber` `JSON` `secure.Value` `float64` `snowflake` |
| [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) | A type PostgreSQL has a column for maps to it, and reads back | active by [317](317-a-value-fits-the-column-ant-made-for-it.md) | `ColumnType` `interval` `inet` `cidr` `jsonb` `numeric` `arrays` `time.Duration` `net.IP` `netip` `json.RawMessage` `decimal` `IntervalStyle` `AvgOf` `ErrNoColumnType` |
| [138](138-a-uint64-column-on-postgresql-is-numeric.md) | A uint64 column on PostgreSQL is numeric(20,0), and a uint64 key keeps its value | active by [317](317-a-value-fits-the-column-ant-made-for-it.md) | `ColumnType` `uint64` `uint` `numeric` `bigint` `identity` `keys` `foreign keys` `KeyOf` `ManyToMany` |
| [160](160-sqlite-time-aggregates-read-text.md) | SQLite time aggregates read the text their destination can hold | active | `sqlite` `time` `MaxOf` `MinOf` `MaxRelated` `MinRelated` `scan` |
| [235](235-sqlite-stores-what-its-own-functions-read.md) | On SQLite, times are written as SQLite reads them, and a decimal it would round is refused | active by [268](268-date-predicates-use-a-clock-with-matching-precision.md) | `SQLite` `time` `decimal` `TimeLayout` `DecimalDigits` `RangeError` `Past` `Future` |
| [239](239-a-value-binds-as-what-its-column-holds.md) | JSON on MySQL and bytes on SQL Server bind as what their column holds | active | `JSON` `RawMessage` `varbinary` `nvarchar` `bind` `TypedBytes` `mysql` `sqlserver` |
| [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md) | netip values convert as text where the driver converts nothing | active | `netip` `inet` `cidr` `Scanner` `Valuer` `PlainValues` |
| [260](260-mysql-stores-the-zero-time-as-the-first-of-january-of-year-one.md) | MySQL stores the zero time as 1 January of year 1 | active | `time` `zero time` `mysql` `mariadb` `NO_ZERO_DATE` `sql_mode` `ZeroTime` |
| [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) | PostgreSQL binds times in UTC, and a date keeps its day | amended by [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) | `utc` `time` `timestamp` `timestamptz` `date` `postgres` `arrays` `raw-query` `Batch` |
| [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) | A date is the day a time shows, on every database | active | `utc` `time` `date` `timestamp` `time-zone` `Past` `Future` `Today` `Now` `postgres` `mysql` `mariadb` `sqlite` `sqlserver` |
| [317](317-a-value-fits-the-column-ant-made-for-it.md) | A value fits the column ant made for it | active | `ColumnType` `ulid` `"[16]byte"` `net.IP` `varbinary` `binary` `uint` `sql.Null` `NullUUID` `NullDecimal` `nil slice` `ErrNoColumnType` |
| [323](323-postgres-parameters-without-a-description.md) | PostgreSQL writes maps and UUID arrays without a statement description | active | `pgx` `jsonb` `arrays` `UUID` `bind` |
| [338](338-an-encrypted-column-is-looked-up-by-equal-ciphertext.md) | An encrypted column is looked up by equal ciphertext | active | `secure.Exact` `secure.Value` `EachKey` `encryption` `blind-index` `Eq` `unique` `rotation` `security` |

#### Relations

| # | Decision | Status | Tags |
|---|---|---|---|
| [33](033-include-shape-functions.md) | Include shape functions | active | `Include` `ROW_NUMBER` `ErrIncludeInEach` `ErrNoKey` `per-parent-limit` `many-to-many` |
| [34](034-self-joins.md) | Self-joins | active | `self-join` `alias` `Join` `probes` |
| [44](044-many-to-many.md) | Many-to-many | active | `ManyToMany` `join-table` `Toggle` `Include` `on-conflict` `holdlock` `for-update` `pivot` |
| [64](064-through-relations-are-read-only-pivots.md) | Through relations are read-only pivots | active | `HasManyThrough` `HasOneThrough` `read-only` `pivot` `many-to-many` |
| [65](065-scoped-relations-use-the-same-filter-path.md) | Scoped relations use the same filter path | amended by [156](156-scoped-relation-saves-apply-target-eq-values.md) | `Where` `Morph` `Latest` `Oldest` `ErrNoForeignKey` `polymorphic` `Include` `Has` |
| [156](156-scoped-relation-saves-apply-target-eq-values.md) | Scoped relation saves apply target Eq values | amended by [273](273-a-save-refuses-to-lose-a-childs-values.md) | `Where` `Eq` `SaveChanges` `scoped-relation` |
| [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) | A modelled join table gets the pair unique key and full column writes | active | `ManyToMany` `join-table` `pivot` `Link` `data-integrity` `EnsureCreated` `timestamps` |
| [269](269-relations-refuse-plain-integer-to-text-keys.md) | Relations refuse plain integer-to-text keys | active | `Open` `ErrBadSchema` `foreign-key` `Morph` `Include` |
| [272](272-relations-filter-the-join-model.md) | Relations filter the join model | active | `ManyToMany` `HasManyThrough` `HasOneThrough` `Include` `Has` `Link` `Unlink` `SyncLinks` `Toggle` `SaveChanges` `soft-delete` `Filter` `ErrConcurrency` `ErrReadOnly` |
| [302](302-an-ordered-include-past-one-batch-reads-by-parents.md) | An ordered Include past one batch reads by parents | active | `Include` `IncludeOne` `ManyToMany` `HasManyThrough` `HasOneThrough` `OrderBy` `loadBatch` |
| [307](307-include-attaches-what-the-database-matched-by-collation.md) | Include attaches what the database matched by collation | active | `Include` `IncludeOne` `Load` `LoadOne` `collation` `parentKeys` `case` |
| [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) | A relation's condition is built once its models are configured | amended by [326](326-a-relation-condition-can-query-its-own-model.md) | `Has` `HasOne` `HasNone` `CountRelated` `Where` `Configure` `scope` `qb.Deferred` `ErrBadSchema` |
| [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md) | Include splits its keys by the values a statement binds | active | `Include` `IncludeOne` `Load` `SaveChanges` `parameters` `MaxParameters` `loadBatch` |
| [326](326-a-relation-condition-can-query-its-own-model.md) | A relation's condition can query its own model | active | `Configure` `Where` `subquery` `InQuery` `Exists` `qb.Deferred` `ErrBadSchema` `deadlock` |
| [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md) | A many-to-many relation refuses the options of a foreign key | active | `ManyToMany` `HasManyThrough` `HasOneThrough` `join-table` `OnDelete` `OnUpdate` `ConstraintName` `NoForeignKey` `NoIndex` `ForeignKey` `References` `ErrBadSchema` `breaking` |

#### Queries

| # | Decision | Status | Tags |
|---|---|---|---|
| [1](001-ant-ordered-replaces-cmp-ordered.md) | `ant.Ordered` replaces `cmp.Ordered` | superseded by [145](145-helpers-take-a-field-of-any-type.md) | `Ordered` `time` `OrderBy` `Gt` `cmp-ordered` |
| [3](003-find-takes-a-generic-key.md) | `Find` takes a generic key | active | `Find` `generic-key` `comparable` `checkKey` |
| [4](004-conditions-are-not-tied-to-a-model.md) | Conditions are not tied to a model | active | `Cond` `ErrWrongModel` `antvet` `probes` `go-vet` |
| [5](005-select-closures-run-client-side.md) | `Select` closures run client-side | active | `Select` `Join2` `closure` `Project` `client-side` |
| [7](007-eq-with-a-nil-pointer.md) | `Eq` with a nil pointer | amended by [146](146-ne-matches-null-as-go-does.md) | `Eq` `Ne` `nil` `IS-NULL` `pointer` |
| [18](018-wrong-model-detection.md) | Wrong-model detection | active | `ErrWrongModel` `probes` `Where` `terminal-call` |
| [20](020-queries-are-immutable.md) | Queries are immutable | active | `immutable-query` `OrderBy` `ThenBy` `ErrThenWithoutOrder` |
| [24](024-raw-sql-arguments.md) | Raw SQL arguments | active | `Raw` `Bind` `placeholder` `slice-expansion` `In` `named-args` |
| [25](025-scanning.md) | Scanning | amended by [41](041-automatic-timestamps.md) | `scan` `Rows.Scan` `partial-select` `timestamps` `Base` |
| [35](035-typed-expressions.md) | Typed expressions | active | `Expr` `IntoExpr` `Project` `aggregate` `typed-expression` |
| [36](036-derived-tables-keep-the-models-name.md) | Derived tables keep the model's name | amended by [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) | `From` `FromCTE` `FromRaw` `Union` `Recursive` `derived-table` `CTE` |
| [37](037-references-to-outer-queries.md) | References to outer queries | active | `subquery` `outer-reference` `probes` `terminal-call` `Where` |
| [39](039-global-filters-are-lazy.md) | Global filters are lazy | amended by [203](203-wide-joins-filter-a-derived-table.md) | `global-filter` `qb.Lazy` `tenant` `Find` `identity-map` `join-on` |
| [81](081-a-set-operations-members-keep-their-own-paging.md) | A set operation's members keep their own paging | active | `Union` `set-operations` `derived-table` `limit` `offset` `Chunk` `ChunkByKey` `Page` `After` `ErrCursor` |
| [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) | A locking read puts the row into the tracked instance | active | `ForUpdate` `ForShare` `Reload` `identity-map` `refreshLocked` `ConcurrencyError` |
| [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md) | An outer join's side reads what only the driver converts | active | `IncludeJoined` `LeftJoin` `Select` `nullableColumn` `netip` `arrays` `Scanner` |
| [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) | A statement inside an Each loop on one connection is refused | active | `Each` `ErrQueryInEach` `transactions` `UseConn` `UseTx` `Begin` `RunsWhileStreaming` `streaming` |
| [143](143-paging-arguments-out-of-range-are-errpaging.md) | Paging arguments out of range are ErrPaging | active | `Page` `Chunk` `ChunkByKey` `After` `Limit` `Offset` `ErrPaging` `ErrCursor` `errors` |
| [145](145-helpers-take-a-field-of-any-type.md) | Helpers take a field of any type, and the database checks it | active | `Ordered` `Number` `OrderBy` `Gt` `Between` `Like` `Inc` `SumOf` `MaxOf` `Past` `nullable` `decimal` `uuid` |
| [146](146-ne-matches-null-as-go-does.md) | Ne, NotIn and Not of Eq match NULL, as Go's != does | active | `Ne` `NotIn` `Not` `Eq` `In` `null` `nullable` `De-Morgan` `Expr` `sensitive` |
| [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) | A projection reads NULL into a plain field as its zero value | active | `Project` `NULL` `zero-value` `LeftJoin` `Max` `aggregate` `Nullable` `sql.Null` |
| [163](163-includejoined-applies-the-relations-own-conditions.md) | IncludeJoined applies the relation's own conditions in its join | active | `IncludeJoined` `Morph` `Where` `Latest` `Oldest` `has-one` `scope` |
| [164](164-explain-reads-each-databases-plan-statement.md) | Explain reads each database's plan statement, and plans the statement All runs | active | `Explain` `sqlite` `mysql` `mariadb` `sqlserver` `IncludeJoined` `dialect` |
| [169](169-a-join-and-a-projection-count-and-show-their-sql.md) | A join and a projection count, test for rows, show their SQL and log it, as a query does | active | `joins` `projections` `Count` `Exists` `ToSQL` `Debug` `Distinct` `Offset` `GroupBy` |
| [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md) | After pages a column that can hold NULL once the order places its NULLs | active by [275](275-a-cursor-bounds-its-first-column.md) | `After` `keyset` `cursor` `ErrCursor` `NULL` `NullsFirst` `NullsLast` `paging` |
| [189](189-copies-of-a-grouped-expression-are-one-expression.md) | Copies of a grouped expression are one expression to the database | active | `GroupByExpr` `Having` `Order` `Project` `placeholders` `only_full_group_by` |
| [190](190-arithmetic-on-integers-stays-integer.md) | Arithmetic on an integer Expr stays integer arithmetic | active | `Div` `Plus` `Times` `Sum` `integer-division` `DECIMAL` `numeric` `Expr` |
| [203](203-wide-joins-filter-a-derived-table.md) | Wide joins filter a derived table | active | `global-filter` `join-on` `RightJoinOn` `FullJoinOn` `tenant` `derived-table` |
| [211](211-literal-matches-escape-with-their-own-character.md) | Literal matches escape with their own character on every database | active | `Like` `ILike` `Contains` `StartsWith` `EndsWith` `ESCAPE` `search` |
| [218](218-json-conditions-work-on-every-database.md) | JSON conditions work on every database | active | `JSON` `JSONContains` `JSONHasKey` `JSONHas` `JSONLength` `JSONText` `OPENJSON` `json_each` `dialect-helpers` |
| [225](225-relation-subqueries-alias-by-depth.md) | A relation subquery names its table by depth | amended by [243](243-a-filter-may-read-through-relations.md), [311](311-correlated-subqueries-follow-the-outer-alias.md) | `relations` `Has` `HasOne` `subquery` `alias` `postgres` |
| [230](230-the-core-query-api-changes-only-by-addition.md) | The core query API changes only by addition | amended by [242](242-the-core-holds-every-name-its-methods-need.md), [355](355-a-method-of-table-compiles-where-it-is-called.md) | `api` `compatibility` `stability` `deprecated` `semver` `api.txt` |
| [241](241-a-name-says-what-it-lifts-runs-and-closes.md) | AllRows, CountOf and Close do what their names say | active | `AllRows` `Unfiltered` `IgnoreFilters` `CountOf` `CountNonNull` `SumOf` `Close` `Session` `Begin` `breaking` |
| [242](242-the-core-holds-every-name-its-methods-need.md) | The core holds every name its methods need | active | `api` `compatibility` `core.txt` `api.txt` `Set` `OnConflict` `Tx` `KindOf` `Page` `CursorPage` |
| [243](243-a-filter-may-read-through-relations.md) | A filter may read through relations, its own model's too | active | `Filter` `HasOne` `Has` `HasNone` `SumRelated` `CountRelated` `Lazy` `Aliased` `alias` `recursion` `self-reference` |
| [268](268-date-predicates-use-a-clock-with-matching-precision.md) | Date predicates use a clock with matching precision | amended by [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md), [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) | `Past` `Future` `Now` `utc` `time-zone` `precision` |
| [270](270-date-predicates-refuse-unix-integer-columns.md) | Date predicates refuse Unix integer columns | active | `Past` `Future` `Today` `UnixTime` `UnixMilli` `ErrUnsupported` |
| [275](275-a-cursor-bounds-its-first-column.md) | A cursor bounds its first column, so an index finds the page | active | `After` `ChunkByKey` `keyset` `cursor` `index` `performance` `paging` |
| [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md) | Today is the UTC date on MySQL and MariaDB | amended by [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) | `Today` `UTC_DATE` `CURRENT_DATE` `time-zone` `utc` |
| [288](288-length-counts-every-character.md) | Length counts every character | active | `Length` `CHAR_LENGTH` `LEN` `REPLACE` `trailing-spaces` `characters` `Fixed` `padding` |
| [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) | A condition on a picked has-one is about the picked row | active | `HasOne` `Join` `LeftJoin` `Latest` `Oldest` `HasOneThrough` `Morph` `IgnoreFilters` `ErrNotImplemented` `has-one` |
| [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md) | A cursor holds a value in a form that gives it back | active | `After` `cursor` `paging` `keyset` `ErrCursor` `Valuer` `Scanner` `JSON` |
| [305](305-recursive-keeps-a-relations-own-conditions.md) | Recursive keeps a relation's own conditions | active | `Recursive` `RecursiveOne` `Where` `Morph` `Latest` `Oldest` `ManyToMany` `HasManyThrough` `ErrNotImplemented` `scope` |
| [311](311-correlated-subqueries-follow-the-outer-alias.md) | Correlated subqueries follow the outer alias | active | `Exists` `InSub` `Aliased` `correlation` `subquery` |
| [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) | Derived queries read computed columns, and Recursive its keys | active | `With` `Column` `Omit` `From` `FromCTE` `Union` `UnionAll` `Intersect` `Except` `Recursive` `RecursiveOne` `Morph` `computed` `ErrNotImplemented` |
| [320](320-a-cursor-names-the-ordering-it-is-from.md) | A cursor names the ordering it is from | active | `After` `cursor` `paging` `keyset` `ErrCursor` |
| [321](321-a-page-of-a-table-is-in-the-order-of-its-key.md) | A page of a table is in the order of its key | active | `api` `Page` `After` `Table` `paging` `ErrNoKey` |
| [335](335-the-last-page-tells-the-total.md) | The last page tells the total | active | `Page` `Count` `paging` `round-trips` `SkipLocked` |
| [353](353-a-required-column-is-read-as-a-nullable-one.md) | A required column is read as a nullable one | active | `Nullable` `NullablePtr` `EqCol` `EqColNullable` `InSub` `pointers` `sql.Null` |
| [356](356-a-row-lock-that-would-hold-nothing-is-refused.md) | A row lock that would hold nothing is refused | active | `ForUpdate` `ForShare` `NoWait` `SkipLocked` `Recursive` `FromCTE` `From` `Union` `LocksDerived` `ErrUnsupported` |

#### Writes

| # | Decision | Status | Tags |
|---|---|---|---|
| [22](022-inserts-run-one-statement-per-row.md) | Inserts run one statement per row | amended by [63](063-savechanges-batches-inserts.md) | `Insert` `transaction` `generated-key` `Batch` `InsertMany` |
| [23](023-guarding-bulk-writes.md) | Guarding bulk writes | amended by [241](241-a-name-says-what-it-lifts-runs-and-closes.md), [254](254-merge-has-the-guards-of-other-bulk-writes.md) | `ErrNoCondition` `Unfiltered` `Update` `Delete` `bulk-write` `guard` |
| [38](038-bulk-writes.md) | Bulk writes | active | `bulk-write` `Update` `Delete` `subquery` `FromCTE` `InsertMany` `SQL-Server` `MySQL-1093` |
| [63](063-savechanges-batches-inserts.md) | SaveChanges batches inserts | active by [265](265-changed-rows-of-one-model-share-an-update.md) | `SaveChanges` `batch-insert` `insertBatchLimit` `hooks` `Touch` `WithoutAutoTx` |
| [75](075-generated-values-without-returning.md) | Generated values without RETURNING | active by [306](306-mysql-batches-rows-with-generated-keys.md) | `LastInsertId` `mysql` `mariadb` `Upsert` `on-duplicate-key` `generated-keys` |
| [80](080-every-write-moves-the-version-on.md) | Every write moves the version on | amended by [89](089-one-column-one-value.md), [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md), [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) | `version` `optimistic-concurrency` `Upsert` `Merge` `DoUpdate` `ConcurrencyError` `soft-delete` `Restore` `UpdatedAt` |
| [89](089-one-column-one-value.md) | One column, one value | active | `assigned-twice` `Upsert` `Merge` `UpdateMany` `InsertFrom` `DoUpdate` `duplicate-column` |
| [90](090-merge-keeps-what-other-writes-keep.md) | Merge keeps what other writes keep | active | `Merge` `created-at` `updated-at` `version` `Discriminator` `generated-key` |
| [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) | An upsert checks a copy's version on MySQL and MariaDB too | active | `Upsert` `version` `mysql` `mariadb` `on-duplicate-key` `ErrConcurrency` `optimistic-concurrency` |
| [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) | An explicit write refuses the columns ant keeps | active | `immutable` `readonly` `computed` `Update` `Set` `DoUpdate` `UpdateMany` `WhenMatched` |
| [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) | UpdateMany keeps what a bulk Update keeps | active | `UpdateMany` `version` `UpdatedAt` `global-filter` `soft-delete` `tenant-filter` |
| [103](103-an-upserts-update-stamps-updatedat.md) | An upsert's update stamps UpdatedAt | active | `Upsert` `InsertMany` `DoUpdate` `UpdatedAt` `on-conflict` `excluded` |
| [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) | An upsert's update writes the zero a default field holds | active | `upsert` `default` `InsertMany` `WithConflict` `drift` `zero-value` |
| [122](122-what-the-database-fills-is-read-back-by-key.md) | What the database fills is read back by the row's key | active | `readonly` `generated` `trigger` `token` `RETURNING` `LastInsertId` `NoKey` `mysql` |
| [124](124-a-conflict-target-repeats-a-partial-indexs-predicate.md) | A conflict target repeats a partial unique index's predicate | active | `Upsert` `OnConflict` `InsertMany` `WithConflict` `partial-index` `soft-delete` |
| [170](170-insertfrom-takes-a-conflict-clause.md) | InsertFrom takes a conflict clause, whose update overwrites only the mapped columns | amended by [193](193-insertfrom-fills-maintained-columns.md) | `InsertFrom` `WithConflict` `OnConflict` `DoUpdate` `DoNothing` `upsert` `INSERT SELECT` `sqlite` `mysql` |
| [186](186-insertmany-reads-back-what-the-database-fills.md) | InsertMany reads back what the database fills | active by [306](306-mysql-batches-rows-with-generated-keys.md) | `InsertMany` `RETURNING` `default` `readonly` `generated` `read-back` `MySQL` |
| [193](193-insertfrom-fills-maintained-columns.md) | InsertFrom fills maintained columns | active | `InsertFrom` `timestamps` `version` `Discriminator` `INSERT SELECT` |
| [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) | An upsert on a discriminated model updates only its own kind's rows | amended by [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) | `Upsert` `InsertMany` `InsertFrom` `WithConflict` `OnConflict` `Discriminator` `DoUpdate` `Set` `on-conflict` `on-duplicate-key` |
| [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) | Upsert and Merge keep soft deletes, and Merge keeps to its model's rows | active | `Upsert` `InsertMany` `WithConflict` `Merge` `DeletedAt` `soft-delete` `Discriminator` `filters` |
| [240](240-bulk-writes-validate-by-default.md) | Bulk writes validate by default | active | `Validate` `b.Validate` `WithoutValidation` `WithoutHooks` `Update` `UpdateMany` `InsertMany` `Set` `Conflict` `Merge` `ValidationError` `breaking` |
| [252](252-a-write-and-its-read-back-are-one-transaction.md) | A write and the SELECT that reads it back are one transaction | active | `transaction` `read-back` `RETURNING` `upsert` `readonly` `default` `mysql` `autotx` |
| [254](254-merge-has-the-guards-of-other-bulk-writes.md) | Merge has the guards of other bulk writes | active | `Merge` `ErrNoCondition` `ErrReadOnly` `bulk-write` `guard` |
| [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) | FirstOrCreate shares the lock InnoDB already took | active | `FirstOrCreate` `ForShare` `FOR UPDATE` `mysql` `mariadb` `deadlock` `LOCK IN SHARE MODE` |
| [271](271-upsert-reads-an-insert-back-by-its-primary-key.md) | An upsert can read an insert back by its primary key | active | `Upsert` `MySQL` `MariaDB` `NULL` `default` `read-back` |
| [291](291-an-upserts-conditions-are-read-before-its-update.md) | An upsert's conditions are about the row as it was, on MySQL and MariaDB too | active | `Upsert` `InsertMany` `InsertFrom` `WithConflict` `global-filter` `version` `mysql` `mariadb` `on-duplicate-key` `user-variable` |
| [306](306-mysql-batches-rows-with-generated-keys.md) | MySQL batches rows with generated keys | active | `LastInsertId` `auto_increment_increment` `InsertMany` `SaveChanges` `KeyStep` `generated-keys` `batch` `InnoDB` `trigger` `mysql` |
| [322](322-update-on-a-table-writes-a-whole-entity.md) | Update on a table writes a whole entity | active | `api` `Update` `Table` `whole-entity` `PUT` `ErrNotFound` `ErrZeroKey` `writeonly` `rules` |
| [337](337-one-merge-action-picks-by-case.md) | One MERGE action picks its values by CASE | active | `Merge` `WhenMatchedIf` `SQL-Server` `soft-delete` `CASE` |
| [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md) | A bulk write of one statement opens no transaction | amended by [347](347-with-pgxext-begin-goes-with-the-first-statement.md), [348](348-only-postgresql-writes-many-rows-with-no-transaction.md) | `InsertMany` `UpdateMany` `transaction` `round-trips` `savepoint` `WithConflict` `autocommit` |
| [348](348-only-postgresql-writes-many-rows-with-no-transaction.md) | Only PostgreSQL writes many rows with no transaction | active | `InsertMany` `UpdateMany` `transaction` `round-trips` `trigger` `WholeStatements` |

#### Change tracking

| # | Decision | Status | Tags |
|---|---|---|---|
| [6](006-return-shapes-and-tracking.md) | Return shapes and tracking | superseded by [27](027-all-returns-t.md) | `Find` `First` `Each` `All` `tracking` `return-shape` |
| [27](027-all-returns-t.md) | `All` returns `[]*T` | active | `All` `[]*T` `identity-map` `Each` `Raw` |
| [28](028-identity-and-relation-slices.md) | Identity and relation slices | amended by [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) | `identity-map` `relation-slice` `SaveChanges` `Find` `Snapshot` |
| [29](029-sessions.md) | Sessions | amended by [61](061-sessions-take-options.md), [79](079-a-tracking-context-serves-one-operation-at-a-time.md), [120](120-the-root-does-not-track-and-a-session-does.md) | `Session` `WithTracking` `tracker` `unit-of-work` `DbContext` |
| [30](030-tracking-follows-keys-not-addresses.md) | Tracking follows keys, not addresses | active | `SaveChanges` `relation-reconcile` `unlink` `orphan` `foreign-key` `null` |
| [32](032-navigation-and-foreign-key-changes.md) | Navigation and foreign key changes | amended by [156](156-scoped-relation-saves-apply-target-eq-values.md), [342](342-a-new-key-beats-an-emptied-pointer.md) | `foreign-key` `navigation` `move-child` `unlink` `SaveChanges` |
| [61](061-sessions-take-options.md) | Sessions take options | amended by [120](120-the-root-does-not-track-and-a-session-does.md) | `Session` `WithTracking` `SaveChanges` `WithReplicas` `WithLogger` `savepoint` `unit-of-work` |
| [79](079-a-tracking-context-serves-one-operation-at-a-time.md) | A tracking context serves one operation at a time | amended by [120](120-the-root-does-not-track-and-a-session-does.md), [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) | `ErrConcurrentUse` `tracker-claim` `SaveChanges` `WithTracking` `rollback-reversal` `UseTx` `UseConn` `hooks` `concurrency` |
| [92](092-tracked-values-compare-as-stored.md) | Tracked values compare as stored | active | `change-tracking` `Snapshot` `nan` `time` `deepequal` `valuer` `UnixTime` `SaveChanges` |
| [93](093-tracking-follows-what-a-save-wrote.md) | Tracking follows what a save wrote | active | `change-tracking` `relations` `many-to-many` `Include` `SaveChanges` `InsertOnly` `Remove` `version` |
| [96](096-a-forced-update-stamps-updatedat.md) | A forced update stamps UpdatedAt | active | `MarkModified` `TrackGraph` `UpdatedAt` `forced-update` `SaveChanges` |
| [110](110-a-version-the-application-sets-is-the-one-checked.md) | A version the application sets is the one checked | active | `version` `optimistic-concurrency` `ErrConcurrency` `SaveChanges` `ConcurrencyError` `Attach` |
| [111](111-a-replaced-entity-keeps-what-the-body-could-not-give.md) | A replaced entity keeps what the body could not give | active | `UpdatedAt` `foreign-key` `SaveChanges` `PUT` `relation` `replaced-entity` |
| [120](120-the-root-does-not-track-and-a-session-does.md) | The root does not track, and a session does | active | `WithTracking` `Session` `ErrNoTracking` `root-context` `unit-of-work` |
| [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) | On MySQL, an update that changed nothing is checked against the row | active | `SaveChanges` `ConcurrencyError` `MySQL` `MariaDB` `RowsAffected` `clientFoundRows` `ChangedRowsOnly` `token` `version` `Update` `UpdateMany` |
| [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) | Chunk lets go of a group that has nothing to save | active | `Chunk` `ChunkByKey` `tracking` `memory` `Session` `SaveChanges` `ForgetAlone` |
| [148](148-a-query-with-computed-fields-stays-tracked.md) | A query that fills computed fields stays tracked | active | `With` `computed` `tracking` `identity-map` `Session` `SaveChanges` |
| [149](149-a-has-one-pointer-is-the-truth-about-its-row.md) | A has-one pointer is the truth about its row | active | `HasOne` `SaveChanges` `orphan` `unlink` `relation-reconcile` `unique` |
| [153](153-changes-saved-through-another-context-are-reported-by-antvet.md) | Changes saved through another context are reported by antvet | active | `SaveChanges` `Session` `Attach` `tracker` `antvet` `HasChanges` |
| [166](166-find-reads-the-row-after-a-bulk-delete.md) | Find reads the row of an instance tracked before a bulk delete | active | `Find` `Delete` `ForceDelete` `DeleteReturning` `Prune` `Merge` `identity map` `tracking` |
| [208](208-writes-by-key-carry-the-models-filters.md) | Writes by key carry the model's filters | active | `global-filter` `tenant` `SaveChanges` `Upsert` `InsertMany` `ErrConcurrency` `security` |
| [265](265-changed-rows-of-one-model-share-an-update.md) | Changed rows of one model share an UPDATE | amended by [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md), [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) | `SaveChanges` `UpdateMany` `batch` `UPDATE FROM` `VALUES` `UpdateFrom` `unique` `ConcurrencyError` `postgres` `sqlite` |
| [273](273-a-save-refuses-to-lose-a-childs-values.md) | A save refuses to lose the values of a child that was not loaded | active | `SaveChanges` `Insert` `relations` `ErrNotTracked` `Include` `TrackGraph` `request-body` |
| [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md) | A table named like a type is read for its columns' types | active | `SaveChanges` `UpdateMany` `batch` `UPDATE FROM` `VALUES` `postgres` `pg_catalog` |
| [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) | A save that missed a row runs again row by row | active | `SaveChanges` `ConcurrencyError` `batch` `UPDATE FROM` `filters` `savepoint` `postgres` `sqlite` |
| [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) | A mark belongs to the row, not to its address | amended by [332](332-an-address-means-the-row-it-holds.md) | `Remove` `MarkModified` `Detach` `Entry` `SaveChanges` `slices.Delete` `relation-slice` `relocate` `address` |
| [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md) | A save loses no edit of a row without a key, and blanks no linked row | active | `SaveChanges` `NoKey` `ErrNoKey` `many-to-many` `stub` `Include` `HasChanges` `data loss` |
| [327](327-values-with-hidden-state-are-copied-through-value-and-scan.md) | Values with hidden state are copied through Value and Scan | active | `SaveChanges` `snapshot` `driver.Valuer` `sql.Scanner` `decimal` `big.Int` `secure.Value` `Gob` |
| [328](328-an-element-given-to-add-is-not-inserted-twice.md) | An element given to Add is not inserted twice | active | `Add` `SaveChanges` `relations` `slices` `append` `ErrAddedTwice` |
| [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) | A rollback puts back what the save wrote to memory | active | `SaveChanges` `InTx` `rollback` `foreign-key` `UpdatedAt` `version` `relation-slice` |
| [332](332-an-address-means-the-row-it-holds.md) | An address means the row it holds | active | `Remove` `MarkModified` `Entry` `sort` `slices.Delete` `relation-slice` `address` |
| [341](341-a-save-goes-from-a-parent-to-what-it-holds.md) | A save goes from a parent to what it holds | active | `SaveChanges` `slice` `element` `append` `slices.Delete` `orphan` `composite-key` `shared-key` `HasOne` `replaced-entity` `TrackGraph` |
| [342](342-a-new-key-beats-an-emptied-pointer.md) | A new key beats an emptied pointer, and a slice beats a copy's pointer | active | `foreign-key` `navigation` `move-child` `unlink` `PUT` `SaveChanges` `untracked` |
| [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md) | A partly loaded relation loses rows as a whole one does | active | `Include` `Omit` `Column` `NoTracking` `SaveChanges` `relations` `orphan` `unlink` `tracking` |
| [364](364-a-touch-moves-the-parents-version.md) | A touch moves the parent's version | active | `Touch` `version` `optimistic-concurrency` `ETag` `ErrConcurrency` `UpdatedAt` `relations` `SaveChanges` |

#### Transactions

| # | Decision | Status | Tags |
|---|---|---|---|
| [2](002-tx-is-a-generic-method-on-context.md) | `Tx` is a generic method on `Context` | active | `Tx` `generic-method` `Context` `ErrTxType` |
| [31](031-failed-saves.md) | Failed saves | amended by [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) | `SaveChanges` `savepoint` `ErrTxDone` `ErrConcurrency` `ErrKeyChanged` `WithoutAutoTx` `WithRetry` `RetryEndsTx` |
| [48](048-replicas.md) | Replicas | active by [187](187-reads-that-serve-a-write-use-the-primary.md) | `WithReplicas` `replica` `OnPrimary` `WithStickyWrites` `read-write-split` |
| [70](070-dryrun-really-runs.md) | DryRun really runs | active | `DryRun` `Rollback` `diagnostics` `Statement` `sequences` |
| [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) | A retried attempt leaves nothing in the tracker | amended by [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md), [233](233-a-retry-puts-back-what-was-tracked-before.md) | `Attempts` `retry` `deadlock` `tracker` `Rollback` `serialization-failure` |
| [106](106-begin-inside-a-transaction-opens-a-savepoint.md) | Begin inside a transaction opens a savepoint | active | `Begin` `savepoint` `Commit` `Rollback` `nested-tx` `Tx` |
| [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) | A rollback forgets what its transaction began tracking | active | `rollback` `tracker` `savepoint` `Attempts` `anttest-isolate` `claims` |
| [154](154-the-ctx-carries-the-transaction.md) | The ctx carries the transaction | active | `InTx` `Tx` `hooks` `ctx` `savepoint` `root` `Session` |
| [155](155-a-bound-transaction-settles-what-its-contexts-did.md) | A bound transaction settles what its contexts did | active | `InTx` `tracker` `rollback` `settle` `goroutines` `ErrTxDone` |
| [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) | SQLite takes row locks as held in a transaction that holds the write lock | active | `sqlite` `ForUpdate` `ForShare` `row locks` `_txlock` `transactions` `dialect` |
| [187](187-reads-that-serve-a-write-use-the-primary.md) | Reads that serve a write use the primary | active | `WithReplicas` `replica` `OnPrimary` `FirstOrCreate` `FirstOrNew` `Reload` `read-write-split` |
| [233](233-a-retry-puts-back-what-was-tracked-before.md) | A retry puts back the values of entities tracked before the transaction | active | `Attempts` `retry` `tracker` `serialization-failure` |
| [255](255-useexecutor-joins-a-transaction-through-any-handle.md) | UseExecutor joins a transaction through any handle | active | `UseTx` `UseExecutor` `external` `transaction` `framework` |
| [287](287-a-canceled-write-is-rolled-back-on-request.md) | A canceled write is rolled back on request | active | `WithRollbackOnCancel` `context` `deadline` `cancel` `MySQL` `MariaDB` `KILL` |
| [310](310-a-panic-inside-a-savepoint-is-rolled-back.md) | A panic inside a savepoint is rolled back | active | `savepoint` `panic` `recover` `SaveChanges` `Tx` `interceptor` `generated-key` `ErrTxDone` |
| [334](334-a-transaction-can-be-all-or-nothing.md) | A transaction can be all or nothing | active | `AllOrNothing` `Tx` `savepoint` `SaveChanges` `ErrTxDone` `ConcurrencyError` `round-trips` |
| [336](336-a-transaction-carries-settings-from-the-context.md) | A transaction carries settings from the context | active | `WithTxSetting` `row-level-security` `tenant` `set_config` `UseTx` `UseConn` `security` |
| [343](343-a-goroutine-that-ends-rolls-back.md) | A goroutine that ends in a transaction rolls it back | active | `Tx` `Goexit` `FailNow` `testing` `panic` `savepoint` `rollback` |

#### Hooks and events

| # | Decision | Status | Tags |
|---|---|---|---|
| [40](040-soft-deletes-are-a-filter.md) | Soft deletes are a filter | active | `soft-delete` `DeletedAt` `ForceDelete` `Remove` `DeleteByID` |
| [47](047-hooks-run-inside-the-write.md) | Hooks run inside the write | amended by [240](240-bulk-writes-validate-by-default.md) | `hooks` `BeforeInsert` `AfterInsert` `Validate` `Upsert` `Observer` `transaction` `bulk` |
| [123](123-an-after-hooks-edit-is-a-change-to-save.md) | An After hook's edit is a change still to save | active | `hooks` `AfterInsert` `AfterUpdate` `snapshot` `SaveChanges` `Upsert` |
| [157](157-insert-validation-leaves-zero-default-fields-to-the-database.md) | Insert validation leaves zero default fields to the database | active | `Validate` `default` `Insert` `Upsert` `Required` `zero-value` |
| [274](274-a-hook-with-another-signature-is-refused.md) | A hook with another signature is refused | active | `hooks` `BeforeInsert` `AfterLoad` `Validate` `signature` `Open` `GORM` `Bun` |
| [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md) | A hook that changes a relation mid-save is refused | active | `hooks` `BeforeInsert` `AfterInsert` `SaveInterceptor` `Saving` `relations` `SaveChanges` `Insert` `unit of work` |
| [361](361-hooks-of-several-embedded-structs-each-run.md) | Hooks of several embedded structs each run | active | `hooks` `BeforeInsert` `Validate` `AfterLoad` `ConfigureMixin` `Mixin` `embedded` `tenant` |

#### Errors

| # | Decision | Status | Tags |
|---|---|---|---|
| [45](045-errors-are-classified-not-wrapped.md) | Errors are classified, not wrapped | active by [180](180-one-kind-tells-a-handler-what-an-error-is.md) | `IsUniqueViolation` `SQLState` `IsForeignKeyViolation` `error-classification` |
| [69](069-errors-carry-their-sql.md) | Errors carry their SQL | active | `FailedSQL` `WithDetailedErrors` `exec.Error` `error-message` `placeholders` |
| [180](180-one-kind-tells-a-handler-what-an-error-is.md) | One kind tells a handler what an error is | amended by [209](209-mysql-data-errors-and-lock-wait-timeouts.md) | `KindOf` `ErrorKind` `KindNotFound` `KindInvalid` `KindConflict` `KindRetry` `KindUnavailable` `KindCanceled` `handler` `http` `status` |
| [209](209-mysql-data-errors-and-lock-wait-timeouts.md) | MySQL data errors and lock wait timeouts | active | `KindOf` `SQLState` `mysql` `mariadb` `IsRetryable` |
| [280](280-a-statement-a-migration-made-stale-runs-again.md) | A statement a migration made stale runs again | active | `KindOf` `IsRetryable` `Attempts` `WithRetry` `SQLState` `postgres` `pgx` `prepared-statements` `migrations` |
| [349](349-a-drivers-error-is-read-in-one-place.md) | A driver's error is read in one place, and never guessed | active | `KindOf` `SQLState` `RegisterErrors` `RegisterViolations` `ncruces` `lib/pq` `net.Error` `IsRetryable` `IsMissingTable` |
| [357](357-a-null-managed-timestamp-needs-a-backfill.md) | A NULL managed timestamp needs a backfill | active | `NULL` `timestamps` `CreatedAt` `UpdatedAt` `NoTimestamps` `scan` |

#### Databases and dialects

| # | Decision | Status | Tags |
|---|---|---|---|
| [12](012-additions-to-the-dialect-contract.md) | Additions to the `Dialect` contract | active | `Dialect` `DriverName` `Open` `database-sql` |
| [13](013-mariadb-shares-the-mysql-package.md) | MariaDB shares the `mysql` package | active | `mariadb` `mysql` `SupportsReturning` `RETURNING` |
| [14](014-the-dialect-interface-exposes-an-internal-type.md) | The `Dialect` interface exposes an internal type | superseded by [62](062-the-statement-ast-is-public.md) | `qb` `Dialect` `Render` `public-ast` `third-party-dialect` |
| [43](043-database-specific-helpers.md) | Database-specific helpers | active | `postgres` `SQL` `SQLCond` `dialect-helpers` `neutral-core` |
| [49](049-postgresql-first.md) | PostgreSQL first | amended by [195](195-migrations-run-on-every-database.md) | `postgres` `Dialect` `renderer` `migrations` `feature-suite` |
| [74](074-dialects-state-their-differences.md) | Dialects state their differences | active | `Syntax` `ErrUnsupported` `RegisterErrors` `NoFilter` `NoILike` `FULL-JOIN` `emulation` `UTCTimes` |
| [76](076-one-clock-for-times-without-a-zone.md) | One clock for times without a zone | active | `utc` `UTCTimes` `sqlite` `sqlserver` `datetime2` `time-zone` |
| [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) | MySQL reads the table it writes through a derived table | amended by [333](333-a-write-reads-the-rows-as-they-were.md) | `mysql` `error-1093` `derived-table` `no-merge` `self-read` `Upsert` `on-duplicate-key` `lazy` |
| [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) | SQL Server recurses with UNION ALL and a path of keys | active | `sqlserver` `Recursive` `CTE` `union-all` `maxrecursion` `count` `exists` |
| [118](118-a-sqlite-dsn-says-whether-foreign-keys-are-on.md) | A SQLite DSN says whether foreign keys are on | amended by [159](159-a-sqlite-dsn-names-its-lock-behavior.md) | `sqlite` `foreign-keys` `dsn` `CheckDSN` |
| [137](137-stored-tsvector-columns-have-a-separate-match-helper.md) | Stored tsvector columns have a separate Match helper, and Match writes its configuration | active | `postgres` `Match` `MatchVector` `tsvector` `full-text` `regconfig` `indexes` |
| [159](159-a-sqlite-dsn-names-its-lock-behavior.md) | A SQLite DSN names its lock behavior | active | `sqlite` `dsn` `CheckDSN` `busy_timeout` `_txlock` `SQLITE_BUSY` |
| [165](165-sql-server-orders-only-where-it-counts.md) | SQL Server gets an ORDER BY only where it counts, and only from the select list under DISTINCT | active | `sqlserver` `order` `subquery` `derived table` `CTE` `DISTINCT` `NULLS FIRST` `NULLS LAST` `paging` |
| [192](192-mysql-data-source-locations-use-a-fixed-utc-clock.md) | MySQL data source locations use a fixed UTC clock | active | `mysql` `mariadb` `dsn` `CheckDSN` `utc` |
| [200](200-an-enum-is-cast-only-where-it-is-a-type.md) | A value is cast to an enum only where the enum is a type of its own | active | `Syntax.NoEnumTypes` `Syntax.UntypedValues` `qb.Cast` `Case` `SetExpr` `InsertFrom` `Values` `enum` |
| [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) | A decimal compared with an expression is cast to NUMERIC on SQLite | active | `Syntax.CastNumeric` `qb.Compare` `Decimal` `decimal` `SQLite` `HAVING` `Sum` |
| [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) | A CASE of bound values is cast on PostgreSQL | active | `CASE` `parameters` `casts` `ValueType` `pgx` |
| [333](333-a-write-reads-the-rows-as-they-were.md) | A write reads the rows as they were | active | `mysql` `mariadb` `sqlite` `Update` `Delete` `Upsert` `SetExpr` `SumRelated` `self-read` `error-1093` `derived-table` |

#### Migrations and schema

| # | Decision | Status | Tags |
|---|---|---|---|
| [11](011-migration-model.md) | Migration model | amended by [55](055-renames.md), [309](309-migrations-in-folders-run-in-place.md) | `migrate` `Snapshot` `diff` `versions` `repeatable` `no-down` `Main` `fs.FS` |
| [50](050-three-layers-for-migrations.md) | Three layers for migrations | amended by [194](194-migration-support-is-made-of-replaceable-parts.md) | `schema` `migrate` `Config.Render` `schema.Dialect` `ErrUnsupported` `layers` `postgres` |
| [51](051-modeling-added-for-migrations.md) | Modeling added for migrations | active | `b.Column` `b.Index` `b.IndexExpr` `b.Check` `default` `nullable` `schema.Typed` `sql.Null` |
| [52](052-new-not-null-columns-fill-existing-rows.md) | New NOT NULL columns fill existing rows | amended by [131](131-a-foreign-key-column-follows-its-target.md), [183](183-unique-not-null-column-defers-not-null-until-filled.md) | `not-null` `add-column` `default` `zero-value` `gen_random_uuid` `now` `warning` |
| [53](053-names-follow-postgresqls-defaults.md) | Names follow PostgreSQL's defaults | active | `naming` `pkey` `fkey` `index-name` `identifier-limit` `hash` |
| [54](054-foreign-keys.md) | Foreign keys | active | `foreign-key` `OnDelete` `NoAction` `NoIndex` `index` `relations` |
| [55](055-renames.md) | Renames | active | `rename` `--rename` `prompt` `drift` `warning` |
| [56](056-failure.md) | Failure | active | `transaction` `ant:no-transaction` `repair` `RESET ALL` `history` `CONCURRENTLY` |
| [57](057-drift-compares-what-the-server-stored.md) | Drift compares what the server stored | active | `drift` `temp-table` `SameExpression` `pg_get_expr` `Snapshot` `Rollback` |
| [58](058-squashing-needs-no-coordination.md) | Squashing needs no coordination | amended by [309](309-migrations-in-folders-run-in-place.md) | `squash` `ant:replaces` `baseline` `--keep` `migrations` |
| [59](059-adopting-an-existing-database.md) | Adopting an existing database | active | `adopt` `baseline` `drift` `pg_dump` `reverse-engineering` `scaffold` |
| [60](060-one-program-two-jobs.md) | One program, two jobs | active | `Config.Embedded` `embed` `migrate` `Dir` `go-run` |
| [72](072-partitions-are-not-migrations.md) | Partitions are not migrations | amended by [130](130-partitioning-is-part-of-the-table.md) | `partitions` `MonthlyPartitions` `drift` `postgres` `partitioned-table` |
| [73](073-drift-compares-what-models-declare.md) | Drift compares what models declare | active | `drift` `enum` `sequence` `tables` `extension` |
| [78](078-a-replaced-column-takes-its-dependents-along-and-they.md) | A replaced column takes its dependents along, and they come back | active | `generated-column` `DropColumn` `Again` `Replaces` `CONCURRENTLY` `DROP-EXPRESSION` `foreign-key` |
| [82](082-a-rename-must-land-on-a-name-the-models-have.md) | A rename must land on a name the models have | active | `rename` `diff` `schema-diff` `migrations` `Snapshot` `typo` `data-loss` |
| [94](094-migrations-keep-a-columns-dependents-working-while-it.md) | Migrations keep a column's dependents working while it changes | active | `postgres` `migrations` `generated-column` `enum` `rename` `foreign-key` `identity` `NullsFirst` `NullsLast` `IndexBuilder` |
| [113](113-a-missing-versions-folder-is-an-error.md) | A missing versions folder is an error | active | `migrate` `fs.ErrNotExist` `versions-folder` `Config.FS` `embed` `history-table` |
| [114](114-an-identity-columns-default-is-not-ants-to-change.md) | An identity column's default is not ant's to change | active | `identity` `serial` `nextval` `diff` `DROP-DEFAULT` `drift` `postgres` |
| [115](115-a-file-outside-a-transaction-is-recorded-before-it-runs.md) | A file outside a transaction is recorded before it runs | active | `no-transaction` `migrate-up` `history` `crash` `ErrFailed` |
| [116](116-code-files-rerun-after-versioned-migrations.md) | Code files rerun after versioned migrations | active | `repeatable` `code-files` `views` `migrate-up` `outdated` |
| [117](117-the-migrate-program-takes-the-applications-options.md) | The migrate program takes the application's options | active | `WithNaming` `WithConvention` `migrate-config` `SchemaOf` `naming` |
| [126](126-a-migration-runs-as-it-says-or-not-at-all.md) | A migration runs as it says, or not at all | active | `no-transaction` `directives` `BEGIN` `COMMIT` `up` `Render` |
| [127](127-commands-refuse-to-guess-which-migration-is-meant.md) | Commands refuse to guess which migration is meant | amended by [281](281-a-history-of-another-program-is-not-repaired.md) | `baseline` `repair` `diff` `check` `snapshot` `renumber` `ErrChecksum` `ErrStaleSnapshot` |
| [128](128-adopt-leaves-out-roles.md) | adopt leaves out what names a role | active | `adopt` `pg_dump` `OWNER TO` `GRANT` `REVOKE` `baseline` |
| [129](129-status-check-fails-a-deploy-gate.md) | status --check fails while anything waits | active | `status` `ErrPending` `ErrChecksum` `CI` `deploy` |
| [130](130-partitioning-is-part-of-the-table.md) | How a table is partitioned is part of the table | active | `partitions` `PartitionByRange` `diff` `drift` `check` `Repartition` |
| [131](131-a-foreign-key-column-follows-its-target.md) | A new foreign key column follows its target | active | `foreign-keys` `uuid` `Type` `backfill` `NOT NULL` `SET NOT NULL` |
| [132](132-default-names-are-valid-and-distinct.md) | Names ant writes are valid, quoted, and distinct | active | `naming` `IndexName` `UTF-8` `Enum` `Sequence` `quoting` `ErrBadSchema` |
| [133](133-a-concurrent-build-clears-its-leftover.md) | A concurrent index build clears its own leftover | active | `Concurrently` `CREATE INDEX CONCURRENTLY` `invalid index` `drift` `Inspect` |
| [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md) | A column ant made for an earlier default is converted as ant stored it | active | `AlterColumn` `USING` `interval` `inet` `jsonb` `bigint` `bytea` `Type` `upgrade` |
| [144](144-script-stops-before-a-go-migration.md) | script stops before a Go migration, and starts from a version | active | `script` `Go-migrations` `no-transaction` `from` `guarded` `OutOfOrder` |
| [158](158-drift-compares-two-explicit-serial-defaults.md) | Drift compares two explicit serial defaults | active | `drift` `identity` `serial` `nextval` `sequence` `postgres` |
| [161](161-a-month-is-read-from-its-bounds.md) | A month of a partitioned table is read from its bounds, not its name | active | `partitions` `MonthlyPartitions` `DropBefore` `Ensure` `List` `postgres` `bounds` |
| [162](162-a-failed-migration-names-its-statement.md) | A failed migration names its statement even when the driver sends no position | active | `migration` `failure` `error` `line` `statement` `Explain` `Split` `DDL` |
| [172](172-an-enum-value-renames-in-place.md) | An enum value renames in place | active | `enum` `rename` `RENAME VALUE` `Hint` `diff` `schema-diff` `migrations` |
| [173](173-drift-names-the-types-the-models-use-and-do-not-create.md) | drift names the types the models use and do not create | active | `drift` `adopt` `domain` `extension` `types` `migrations` |
| [174](174-drift-checks-the-views-that-view-models-read.md) | drift checks the views that view models read | active | `drift` `view` `materialized-view` `db-show` `migrations` |
| [177](177-drift-names-what-it-compared.md) | Drift names what it compared, not always migrations | active | `drift` `ErrDrift` `adopt` `error` `models` `snapshot` |
| [183](183-unique-not-null-column-defers-not-null-until-filled.md) | A new unique NOT NULL column is added NULL and filled before NOT NULL | active | `unique` `not-null` `backfill` `zero-value` `SET NOT NULL` `add-column` |
| [184](184-the-migrate-commands-name-their-database.md) | The migrate commands name their database | active | `migrate` `dsn` `DATABASE_URL` `output` |
| [194](194-migration-support-is-made-of-replaceable-parts.md) | Migration support is made of replaceable parts | active | `schema.Dialect` `Names` `Types` `DDL` `Inspector` `Runner` `Need` `WithMigrations` `MigrationsOf` `schematest` `custom-dialect` |
| [195](195-migrations-run-on-every-database.md) | Migrations run on every database, and each says what it refuses | active | `migrations` `mysql` `mariadb` `sqlite` `sqlserver` `EnsureCreated` `drift` `script` `ErrUnsupported` `Lacks` |
| [196](196-column-types-per-database.md) | Which column type each database gives a Go type | active by [317](317-a-value-fits-the-column-ant-made-for-it.md) | `Types` `ColumnType` `Facets` `Facets.Long` `varchar` `nvarchar` `uuid` `decimal` `time` `bool` `json` |
| [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) | SQLite rebuilds a table for what ALTER TABLE cannot change | active | `sqlite` `RebuildTable` `defer-foreign-keys` `DeferForeignKeys` `foreign_key_check` `legacy_alter_table` `Lock` `lease` `constraint-names` `drift` |
| [198](198-mysql-ddl-files-run-without-a-transaction.md) | On MySQL and MariaDB a file that changes a table runs without a transaction | active | `mysql` `mariadb` `ImplicitCommit` `no-transaction` `repair` `GET_LOCK` `FOREIGN_KEY_CHECKS` `script` `Guarded` `DeferForeignKeys` |
| [199](199-sql-server-defaults-dependents-and-identity.md) | SQL Server: defaults found by column, dependents remade around ALTER COLUMN, identity changes refused | active by [276](276-what-reads-a-renamed-column-is-made-again.md) | `sqlserver` `Prepare` `AlterColumn` `default_constraints` `dropDefault` `IDENTITY` `Guarded` `script` `sp_getapplock` `MS_Description` `SameExpression` |
| [201](201-diff-writes-no-file-when-there-is-nothing-to-run.md) | diff writes no file when the database has nothing to run | active | `diff` `snapshot` `comments` `sqlite` `generate` |
| [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) | EnsureDeleted drops children first, and Wipe runs on one connection | active | `EnsureDeleted` `Wipe` `Runner` `reset` `foreign-key` `FOREIGN_KEY_CHECKS` `Querier` |
| [236](236-adopt-leaves-out-what-drops-tables.md) | adopt leaves out what drops tables, views and databases | active | `adopt` `mysqldump` `mariadb-dump` `DROP` `baseline` `Split` `version-comment` |
| [237](237-go-lines-run-as-sql-servers-tools-run-them.md) | GO lines run as SQL Server's tools run them | active | `GO` `Split` `sqlserver` `batch` `statementError` |
| [238](238-sql-server-refuses-a-self-reference-that-cascades.md) | A self-reference that cascades is refused for SQL Server | active | `sqlserver` `foreign-key` `Cascade` `SetNull` `ErrBadSchema` `many-to-many` |
| [244](244-a-column-that-becomes-required-fills-null.md) | A column that becomes NOT NULL fills NULL with its default | active | `not-null` `alter-column` `default` `Fill` `COALESCE` `warning` |
| [245](245-changes-that-refuse-a-transaction-get-their-own-file.md) | Changes that refuse a transaction get a file of their own | active | `Concurrently` `CREATE INDEX CONCURRENTLY` `ADD VALUE` `ant:no-transaction` `diff` `Split` |
| [246](246-migrations-say-what-they-lock-and-do-not-queue.md) | Migrations say what they lock, and give up on a lock after 5 seconds | active | `lock_timeout` `lock-timeout` `ANT_LOCK_TIMEOUT` `LockTimeout` `LockWarner` `NOT VALID` `Concurrently` `warning` |
| [247](247-history-times-keep-the-order-migrations-ran-in.md) | History times keep the order migrations ran in | active | `applied_at` `clock` `repeatable` `outdated` `history` |
| [248](248-an-enum-that-loses-a-value-is-made-again.md) | An enum that loses a value, or changes its order, is made again | active | `enum` `RebuildEnum` `CREATE TYPE` `ALTER TYPE` `drift` `diff` |
| [249](249-mysql-expressions-are-read-back-from-the-server.md) | MySQL and MariaDB spell the model's expressions themselves for drift | active | `drift` `Canonical` `mysql` `mariadb` `generated` `check` `default` `temporary-table` `SHOW CREATE TABLE` |
| [250](250-mysql-numbers-a-column-only-while-it-has-a-key.md) | On MySQL, a column is AUTO_INCREMENT only while a key begins with it | active | `mysql` `mariadb` `AUTO_INCREMENT` `primary-key` `DropPrimaryKey` `AddPrimaryKey` |
| [251](251-a-migration-file-runs-one-statement-at-a-time.md) | A migration file always runs one statement at a time | active | `GO` `batch` `sqlserver` `Split` `transaction` `DELIMITER` |
| [253](253-reset-drops-by-what-is-bound-to-what.md) | Reset drops by what is bound to what, across every schema at once | active | `reset` `Wipe` `Runner` `schemabinding` `foreign-key` `FOREIGN_KEY_CHECKS` `synonym` `temporal` |
| [261](261-up-refuses-tables-it-has-no-record-of.md) | up refuses tables it has no record of | amended by [308](308-up-follows-search-path-and-failed-run-advice.md) | `adopt` `baseline` `up` `status` `ErrNotBaselined` `data loss` |
| [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md) | A key InnoDB cannot hold is refused by diff | active | `mysql` `mariadb` `index` `unique` `text` `varchar` `key length` `utf8mb4` `1071` `1170` |
| [276](276-what-reads-a-renamed-column-is-made-again.md) | What reads a renamed column is made again around the rename on MySQL and SQL Server | active | `mysql` `sqlserver` `rename` `--rename` `RenameColumn` `generated column` `computed column` `check` `expression index` `default` `Prepare` `"3959"` `"3108"` `"3837"` `"3766"` `"1846"` `"15336"` `"4928"` `"5074"` |
| [281](281-a-history-of-another-program-is-not-repaired.md) | A history of another program is not repaired | active | `HistoryTable` `repair` `up` `status` `renumber` `Go migrations` `ErrChecksum` `ErrMissing` |
| [295](295-a-rebuild-on-sqlite-stops-at-a-value-its-new-type-cannot-hold.md) | A rebuild on SQLite stops at a value its column's new type cannot hold | active | `sqlite` `RebuildTable` `AlterColumn` `type-affinity` `ant_values_guard` `CAST` |
| [308](308-up-follows-search-path-and-failed-run-advice.md) | up looks for a first migration's tables in the schema the file sets | active | `adopt` `baseline` `up` `ErrNotBaselined` `repair` `search_path` `schema` |
| [309](309-migrations-in-folders-run-in-place.md) | Migrations in folders run in place | active | `migrate` `versions` `folders` `subfolders` `order` `ErrOutOfOrder` `ErrDuplicateVersion` `"ant:replaces"` `squash` `diff` `Config.Name` `go:embed` |
| [312](312-a-type-change-rebuilds-what-compares-the-column.md) | A type change on PostgreSQL rebuilds the checks and predicates that compare the column | active | `postgres` `AlterColumn` `check` `partial index` `uuid` `enum` `"42883"` `diff` |
| [329](329-dropped-tables-and-columns-go-after-the-new-ones.md) | Dropped tables and columns go after the new ones | active | `diff` `DropColumn` `DropTable` `data-migration` `move-data` |
| [330](330-numbers-become-uuids-by-their-value.md) | Numbers become UUIDs by their value | active | `uuid` `primary-key` `foreign-key` `ALTER` `warning` |
| [340](340-a-unique-column-can-be-the-key.md) | drift takes a unique, NOT NULL column as the key | active | `drift` `primary-key` `unique` `NoKey` `adoption` |
| [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md) | A command that creates nothing needs no right to create | active | `HistorySchema` `HistoryTable` `privileges` `SchemaFinder` `baseline` `repair` |
| [351](351-what-a-program-does-with-migrations-is-a-function.md) | What a program does with migrations is a function | active | `baseline` `drift` `check` `ErrNotBaselined` `startup` `testing` |
| [352](352-the-migrate-commands-take-a-pool.md) | The migrate commands take a pool of the application's | active | `Connect` `DSN` `driver` `Wrap` `Open` `WithDriver` |

#### Performance

| # | Decision | Status | Tags |
|---|---|---|---|
| [105](105-read-mostly-registries-are-copy-on-write-snapshots.md) | Read-mostly registries are copy-on-write snapshots | active | `atomic.Pointer` `copy-on-write` `registry` `keyring` `Observe` `contention` `lock-free` |
| [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) | Hot paths allocate for the operation, not for each row | active | `allocations` `Configure` `dialect.Appender` `qb.ParamOf` `budget` `sync.Pool` `identity-map` |
| [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) | Kept SQL by shape, unboxed keys, compact snapshots, and moved elements followed | active by [264](264-tracked-rows-get-entries-when-something-asks-for-one.md), [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) | `shape-cache` `IntKey` `Snapshot` `reconcile` `adopt` `Static` `Include` `identity-map` |
| [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) | Include sends its keys as one array on PostgreSQL | active | `Include` `In` `ANY` `array` `plainArray` `postgres` `parentKeys` |
| [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) | Tracked rows get entries when something asks for one | active | `tracker` `Entry` `Snapshot` `batch` `wake` `Clean` `PostponeMin` `memory` `Include` `LoadRelated` |
| [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) | Writes of one row keep their SQL, and a comparison is one allocation | active | `shape-cache` `writeShape` `SaveChanges` `qb.CompareValue` `qb.CompareOf` `track.Entry` |
| [267](267-pgxext-runs-queries-on-pgx-itself.md) | With pgxext imported, queries run on pgx itself | amended by [347](347-with-pgxext-begin-goes-with-the-first-statement.md) | `pgxext` `pgx` `postgres` `exec.Reader` `scan` `Each` `allocations` |
| [283](283-a-method-is-looked-up-by-a-constant-name.md) | A method is looked up by a constant name | active | `binary-size` `linker` `reflect` `MethodByName` `hooks` |
| [344](344-the-work-is-not-generic.md) | The work behind a generic API is not generic | active | `binary-size` `generics` `untyped` `unsafe` `compile-time` |
| [347](347-with-pgxext-begin-goes-with-the-first-statement.md) | With pgxext, BEGIN goes with the first statement of a write | active | `pgxext` `pgx` `postgres` `transaction` `round-trips` `BEGIN` `batch` `SaveChanges` `InsertMany` `exec.LateTx` |
| [354](354-a-package-that-names-the-context-compiles-little.md) | A package that names the context compiles little for each model | amended by [355](355-a-method-of-table-compiles-where-it-is-called.md) | `compile-time` `build-time` `generics` `untyped` `state` `embedding` `wrappers` |
| [355](355-a-method-of-table-compiles-where-it-is-called.md) | A method of Table compiles where it is called | active | `compile-time` `build-time` `generics` `Lazy` `Table` `ModelBuilder` `type-parameters` `core.txt` `breaking` |

#### Logging and tracing

| # | Decision | Status | Tags |
|---|---|---|---|
| [46](046-interceptors.md) | Interceptors | amended by [226](226-transaction-controls-are-statements-to-interceptors.md) | `Interceptor` `WithLogger` `LogValues` `WithInterceptor` `executor` `otel` |
| [97](097-spans-name-the-database-the-dialect-talks-to.md) | Spans name the database the dialect talks to | active | `otel` `db.system` `WithDialect` `WithSystem` `tracing` `Interceptor` |
| [207](207-outcome-reported-when-rows-finish.md) | A statement's outcome is reported when its rows finish, not when QueryContext returns | active | `interceptor` `outcome` `rows` `error` `metrics` `tracing` `logging` `RETURNING` `OUTPUT` |
| [226](226-transaction-controls-are-statements-to-interceptors.md) | Transaction controls are statements to interceptors | amended by [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md) | `Interceptor` `transaction` `BEGIN` `COMMIT` `ROLLBACK` `metrics` `otel` |
| [227](227-statements-name-their-table-for-spans-and-metrics.md) | Statements name their table for spans and metrics | active | `Statement` `Table` `EXPLAIN` `TRUNCATE` `otel` `metrics` `db.collection.name` `db.namespace` `db.system.name` `pool` |
| [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md) | A rollback after its context ended is not a failed ROLLBACK | active | `Interceptor` `transaction` `ROLLBACK` `context` `rollback` `metrics` `otel` |
| [277](277-opentelemetry-metrics-use-the-conventions-names.md) | OpenTelemetry metrics use the conventions' names | active | `otel` `metrics` `NewMetrics` `ObservePool` `db.client.operation.duration` `db.client.connection.count` `error.type` `KindOf` `pool` |
| [300](300-development-logs-show-one-line-of-sql.md) | Development logs show one line of SQL per statement | active | `WithDevelopmentLogger` `logging` `slog` `LogValues` `SlowThreshold` `Sensitive` |

#### Security

| # | Decision | Status | Tags |
|---|---|---|---|
| [68](068-sensitive-values-are-wrapped-when-bound.md) | Sensitive values are wrapped when bound | amended by [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) | `Sensitive` `qb.Secret` `redacted` `readsSensitive` `logging` `LogValues` |
| [206](206-driver-error-text-is-value-free-by-default.md) | Driver error text is value-free in logs and spans by default | active | `Sensitive` `logging` `LogValues` `otel` `SQLState` `redacted` `errors` |
| [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) | Sensitive keys are hidden where they are bound | active | `Sensitive` `qb.Secret` `LogValues` `keys` `foreign-key` `Include` `Link` |
| [297](297-errors-print-a-sensitive-value-as-redacted.md) | Errors print a sensitive value as redacted | active | `Sensitive` `redacted` `errors` `ConcurrencyError` `NotFoundError` |

#### Testing

| # | Decision | Status | Tags |
|---|---|---|---|
| [16](016-test-schema-is-hand-written.md) | Test schema is hand-written | active | `testdb` `schema` `fixture` `hand-written-ddl` |
| [26](026-feature-examples-run-on-postgresql-only.md) | Feature examples run on PostgreSQL only | active | `features` `postgres` `fixture` `schema-per-test` `parallel` |
| [86](086-combinations-are-tested-against-an-oracle.md) | Combinations are tested against an oracle | active | `matrix` `oracle` `three-valued-logic` `conformance` `sql-snapshots` `known-failures` |
| [188](188-load-keeps-generated-keys-ahead.md) | Load keeps generated keys ahead of the rows it writes | active | `anttest` `Load` `fixtures` `sequence` `identity` `IDENTITY_INSERT` |
| [278](278-test-containers-are-a-module-of-their-own.md) | Test containers are a module of their own | active | `anttest` `containers` `testcontainers` `Docker` `TestMain` `Migrate` `Isolate` `short` `dependencies` |
| [296](296-ci-saves-only-the-cache-entries-a-job-used.md) | CI saves only the cache entries a job used | active | `CI` `GOCACHE` `cache` `benchmarks` `runner noise` |
| [299](299-test-databases-keep-their-data-in-memory.md) | Test databases keep their data in memory | active | `docker-compose` `tmpfs` `fsync` `CI` `test-speed` |

#### Tooling

| # | Decision | Status | Tags |
|---|---|---|---|
| [10](010-module-path.md) | Module path | active | `module-path` `go-mod` `import-path` |
| [15](015-integration-failures-do-not-fail-ci-yet.md) | Integration failures do not fail CI yet | historical | `ci` `github-actions` `continue-on-error` |
| [62](062-the-statement-ast-is-public.md) | The statement AST is public | active | `qb` `AST` `Dialect` `public-package` `stability` |
| [71](071-dependencies-stay-out-of-the-root-package.md) | Dependencies stay out of the root package | active | `dependencies` `pgxext` `ErrInTx` `contrib/otel` `antvet` `Copy` `Batch` |
| [77](077-layout-is-enforced-by-tools.md) | Layout is enforced by tools | active | `make-fmt` `golines` `wsl_v5` `nlreturn` `antfmt` `lint` `layout` |
| [83](083-antvet-judges-only-what-it-can-see.md) | antvet judges only what it can see | amended by [175](175-antvet-follows-a-query-built-up-in-a-variable.md), [358](358-antvet-judges-the-columns-a-write-names.md) | `antvet` `analyzer` `go-vet` `types-identical` `Find` `Configure` `subquery` `antvet-ignore` |
| [104](104-a-skill-for-coding-agents-ships-in-the-module.md) | A skill for coding agents ships in the module | active | `skill` `SKILL.md` `llms.txt` `claude-plugin` `agents` `doccheck` |
| [175](175-antvet-follows-a-query-built-up-in-a-variable.md) | antvet follows a query built up in a variable | active | `antvet` `analyzer` `subquery` `variable` |
| [191](191-ci-runs-vet-before-the-rest.md) | CI runs vet before the linters and the databases | active | `ci` `github-actions` `lint` `vet` `golangci-lint` `staticcheck` `wsl_v5` |
| [210](210-a-violation-names-its-constraint.md) | A violation names its constraint, or its columns where the database gives no name | active | `ConstraintName` `ConstraintColumns` `IsUniqueViolation` `errors` `RegisterViolations` `dialect` |
| [212](212-n-plus-one-warns-by-default-and-counts-reads.md) | The N+1 warning is on by default, and counts reads only | amended by [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) | `Diagnostics` `RepeatLimit` `N+1` `Watch` `Diagnose` |
| [213](213-anttest-fails-a-test-on-diagnostics.md) | anttest fails a test on an N+1 read or a cartesian join | active | `anttest` `Isolate` `Diagnose` `Diagnostics` `N+1` `testing` |
| [215](215-antvet-reaches-golangci-lint-the-editor-and-ci-as-one-analyzer.md) | antvet reaches golangci-lint, the editor and CI as one analyzer | active | `antvet` `golangci-lint` `module-plugin` `editor` `gopls` `vscode` `github-actions` `ci` |
| [221](221-antvet-checks-raw-select-columns-against-the-models.md) | antvet checks the columns of a raw SELECT against the models | superseded by [234](234-antvet-does-not-read-raw-sql.md) | `antvet` `analyzer` `Raw` `FromRaw` `RawFile` `raw-sql` `PostgreSQL` `antvet-ignore` `WithNaming` `WithConvention` `rawsql-flag` |
| [224](224-not-found-names-the-model-and-key.md) | Not found names the model and the key | active | `ErrNotFound` `NotFoundError` `errors` `Find` `First` `Single` `DeleteByID` `Reload` `Sensitive` |
| [231](231-probe-errors-name-the-call-and-the-fix.md) | Probe errors name the call and the fix | active | `ErrNotProbe` `ErrWrongModel` `ErrNotColumn` `ErrNotRelation` `ErrKeyType` `probes` `errors` `runtime.Callers` |
| [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md) | Probe mistakes are caught by antvet, not the compiler | active by [290](290-go-test-can-run-antvet-from-a-go-vet-file.md) | `ErrWrongModel` `ErrNotProbe` `antvet` `generics` `generic-methods` `closures` `golangci-lint` |
| [234](234-antvet-does-not-read-raw-sql.md) | antvet does not read raw SQL | active | `antvet` `analyzer` `Raw` `FromRaw` `RawFile` `raw-sql` |
| [256](256-a-session-is-a-diagnostics-scope-of-its-own.md) | A session is a diagnostics scope of its own | active | `Session` `Diagnose` `Diagnostics` `anttest` `Isolate` `N+1` `testing` |
| [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) | The N+1 warning leaves out ant's own reads | active | `Diagnostics` `RepeatLimit` `N+1` `Chunk` `ChunkByKey` `Include` `read-back` |
| [290](290-go-test-can-run-antvet-from-a-go-vet-file.md) | go test can run antvet from a go.vet file | active | `antvet` `ErrWrongModel` `ErrNotProbe` `go-test` `vetfiles` `analysis` |
| [298](298-antnew-writes-a-project-and-pins-no-versions.md) | antnew writes a project and pins no versions | amended by [315](315-antnew-projects-are-laid-out-by-layer.md) | `antnew` `templates` `scaffolding` `setup` `routers` `go-mod-tidy` |
| [315](315-antnew-projects-are-laid-out-by-layer.md) | antnew asks with arrow keys and lays projects out by layer | active | `antnew` `prompts` `arrow-keys` `terminal` `raw-mode` `templates` `layout` `folders` |
| [339](339-a-rename-is-rewritten-by-a-tool.md) | A rename is rewritten by a tool | active | `Deprecated` `go-fix` `antvet` `upgrade` `compatibility` `Unfiltered` |
| [358](358-antvet-judges-the-columns-a-write-names.md) | antvet judges the columns a write names | active | `antvet` `analyzer` `UpdateMany` `Upsert` `OnConflict` `Merge` `InTuples` |

#### Process and history

| # | Decision | Status | Tags |
|---|---|---|---|
| [8](008-step-1-file-count.md) | Step 1 file count | historical | `brief` `step-1` `history` |
| [9](009-owner-review-of-step-1.md) | Owner review of Step 1 | historical | `owner-review` `Select` `closure` `step-1` |
| [17](017-implemented-ahead-of-the-skeleton.md) | Implemented ahead of the skeleton | historical | `skeleton` `ErrNotImplemented` `history` |

### By file

Before changing a file, read the decisions about it.

| File | Decisions |
|---|---|
| `.claude-plugin` | [104](104-a-skill-for-coding-agents-ships-in-the-module.md) |
| `.github/actions/save-go/action.yml` | [296](296-ci-saves-only-the-cache-entries-a-job-used.md) |
| `.github/actions/setup-go/action.yml` | [296](296-ci-saves-only-the-cache-entries-a-job-used.md) |
| `.github/scripts/bench_compare.py` | [296](296-ci-saves-only-the-cache-entries-a-job-used.md) |
| `.github/workflows/antnew.yml` | [298](298-antnew-writes-a-project-and-pins-no-versions.md) |
| `.github/workflows/pr-ci.yml` | [15](015-integration-failures-do-not-fail-ci-yet.md) [191](191-ci-runs-vet-before-the-rest.md) [215](215-antvet-reaches-golangci-lint-the-editor-and-ci-as-one-analyzer.md) [296](296-ci-saves-only-the-cache-entries-a-job-used.md) [299](299-test-databases-keep-their-data-in-memory.md) |
| `.golangci.yml` | [77](077-layout-is-enforced-by-tools.md) |
| `Makefile` | [77](077-layout-is-enforced-by-tools.md) [83](083-antvet-judges-only-what-it-can-see.md) [191](191-ci-runs-vet-before-the-rest.md) |
| `ant.go` | [12](012-additions-to-the-dialect-contract.md) [21](021-configuration-runs-when-a-context-opens.md) [29](029-sessions.md) [40](040-soft-deletes-are-a-filter.md) [61](061-sessions-take-options.md) [66](066-several-models-can-share-a-table.md) [67](067-naming-and-conventions-are-global.md) [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [120](120-the-root-does-not-track-and-a-session-does.md) [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) [125](125-open-refuses-a-model-it-would-misread.md) [154](154-the-ctx-carries-the-transaction.md) [155](155-a-bound-transaction-settles-what-its-contexts-did.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [176](176-ants-structs-have-camelcase-json-keys.md) [216](216-unix-milliseconds.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md) [336](336-a-transaction-carries-settings-from-the-context.md) [352](352-the-migrate-commands-take-a-pool.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `anttest/anttest.go` | [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) [188](188-load-keeps-generated-keys-ahead.md) [213](213-anttest-fails-a-test-on-diagnostics.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) |
| `anttest/containers/containers.go` | [278](278-test-containers-are-a-module-of-their-own.md) |
| `anttest/containers/containers_internal_test.go` | [278](278-test-containers-are-a-module-of-their-own.md) |
| `anttest/containers/containers_test.go` | [278](278-test-containers-are-a-module-of-their-own.md) |
| `anttest/containers/databases.go` | [278](278-test-containers-are-a-module-of-their-own.md) |
| `contrib/otel` | [46](046-interceptors.md) [71](071-dependencies-stay-out-of-the-root-package.md) [226](226-transaction-controls-are-statements-to-interceptors.md) |
| `contrib/otel/attributes_test.go` | [227](227-statements-name-their-table-for-spans-and-metrics.md) |
| `contrib/otel/error_redact_test.go` | [206](206-driver-error-text-is-value-free-by-default.md) |
| `contrib/otel/metrics.go` | [277](277-opentelemetry-metrics-use-the-conventions-names.md) |
| `contrib/otel/metrics_test.go` | [277](277-opentelemetry-metrics-use-the-conventions-names.md) |
| `contrib/otel/otel.go` | [97](097-spans-name-the-database-the-dialect-talks-to.md) [206](206-driver-error-text-is-value-free-by-default.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) [277](277-opentelemetry-metrics-use-the-conventions-names.md) |
| `contrib/otel/otel_test.go` | [97](097-spans-name-the-database-the-dialect-talks-to.md) [226](226-transaction-controls-are-statements-to-interceptors.md) |
| `dialect/appender_test.go` | [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) |
| `dialect/bind.go` | [24](024-raw-sql-arguments.md) [76](076-one-clock-for-times-without-a-zone.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [239](239-a-value-binds-as-what-its-column-holds.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [317](317-a-value-fits-the-column-ant-made-for-it.md) |
| `dialect/bind_test.go` | [24](024-raw-sql-arguments.md) |
| `dialect/builtin_types.go` | [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md) |
| `dialect/case_values_test.go` | [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) |
| `dialect/decimal.go` | [235](235-sqlite-stores-what-its-own-functions-read.md) |
| `dialect/dialect.go` | [12](012-additions-to-the-dialect-contract.md) [14](014-the-dialect-interface-exposes-an-internal-type.md) [49](049-postgresql-first.md) [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) |
| `dialect/dialect_test.go` | [12](012-additions-to-the-dialect-contract.md) [74](074-dialects-state-their-differences.md) |
| `dialect/enum_cast_test.go` | [200](200-an-enum-is-cast-only-where-it-is-a-type.md) |
| `dialect/insert_select_test.go` | [170](170-insertfrom-takes-a-conflict-clause.md) |
| `dialect/json.go` | [217](217-a-probe-reaches-inside-a-json-column.md) [218](218-json-conditions-work-on-every-database.md) [239](239-a-value-binds-as-what-its-column-holds.md) |
| `dialect/json_test.go` | [217](217-a-probe-reaches-inside-a-json-column.md) [218](218-json-conditions-work-on-every-database.md) [239](239-a-value-binds-as-what-its-column-holds.md) |
| `dialect/lock_test.go` | [356](356-a-row-lock-that-would-hold-nothing-is-refused.md) |
| `dialect/mysql/canonical.go` | [249](249-mysql-expressions-are-read-back-from-the-server.md) |
| `dialect/mysql/ddl.go` | [183](183-unique-not-null-column-defers-not-null-until-filled.md) [198](198-mysql-ddl-files-run-without-a-transaction.md) [244](244-a-column-that-becomes-required-fills-null.md) [250](250-mysql-numbers-a-column-only-while-it-has-a-key.md) [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md) [330](330-numbers-become-uuids-by-their-value.md) |
| `dialect/mysql/inspect.go` | [198](198-mysql-ddl-files-run-without-a-transaction.md) [249](249-mysql-expressions-are-read-back-from-the-server.md) |
| `dialect/mysql/keys.go` | [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md) |
| `dialect/mysql/migrations.go` | [195](195-migrations-run-on-every-database.md) [196](196-column-types-per-database.md) [317](317-a-value-fits-the-column-ant-made-for-it.md) |
| `dialect/mysql/migrations_test.go` | [198](198-mysql-ddl-files-run-without-a-transaction.md) [236](236-adopt-leaves-out-what-drops-tables.md) [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md) [276](276-what-reads-a-renamed-column-is-made-again.md) |
| `dialect/mysql/mysql.go` | [13](013-mariadb-shares-the-mysql-package.md) [71](071-dependencies-stay-out-of-the-root-package.md) [74](074-dialects-state-their-differences.md) [75](075-generated-values-without-returning.md) [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [152](152-open-refuses-values-the-driver-cannot-take.md) [164](164-explain-reads-each-databases-plan-statement.md) [180](180-one-kind-tells-a-handler-what-an-error-is.md) [189](189-copies-of-a-grouped-expression-are-one-expression.md) [190](190-arithmetic-on-integers-stays-integer.md) [192](192-mysql-data-source-locations-use-a-fixed-utc-clock.md) [209](209-mysql-data-errors-and-lock-wait-timeouts.md) [210](210-a-violation-names-its-constraint.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) [260](260-mysql-stores-the-zero-time-as-the-first-of-january-of-year-one.md) [268](268-date-predicates-use-a-clock-with-matching-precision.md) [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md) [287](287-a-canceled-write-is-rolled-back-on-request.md) [288](288-length-counts-every-character.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [306](306-mysql-batches-rows-with-generated-keys.md) [349](349-a-drivers-error-is-read-in-one-place.md) |
| `dialect/mysql/mysql_test.go` | [13](013-mariadb-shares-the-mysql-package.md) [180](180-one-kind-tells-a-handler-what-an-error-is.md) [192](192-mysql-data-source-locations-use-a-fixed-utc-clock.md) [209](209-mysql-data-errors-and-lock-wait-timeouts.md) [210](210-a-violation-names-its-constraint.md) |
| `dialect/mysql/rename.go` | [276](276-what-reads-a-renamed-column-is-made-again.md) |
| `dialect/mysql/runner.go` | [198](198-mysql-ddl-files-run-without-a-transaction.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [246](246-migrations-say-what-they-lock-and-do-not-queue.md) [253](253-reset-drops-by-what-is-bound-to-what.md) [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md) |
| `dialect/mysql/split.go` | [198](198-mysql-ddl-files-run-without-a-transaction.md) [236](236-adopt-leaves-out-what-drops-tables.md) |
| `dialect/mysql/uuid_test.go` | [330](330-numbers-become-uuids-by-their-value.md) |
| `dialect/netip_test.go` | [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md) |
| `dialect/postgres/array_test.go` | [43](043-database-specific-helpers.md) |
| `dialect/postgres/ddl.go` | [50](050-three-layers-for-migrations.md) [52](052-new-not-null-columns-fill-existing-rows.md) [78](078-a-replaced-column-takes-its-dependents-along-and-they.md) [114](114-an-identity-columns-default-is-not-ants-to-change.md) [130](130-partitioning-is-part-of-the-table.md) [131](131-a-foreign-key-column-follows-its-target.md) [133](133-a-concurrent-build-clears-its-leftover.md) [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [172](172-an-enum-value-renames-in-place.md) [183](183-unique-not-null-column-defers-not-null-until-filled.md) [244](244-a-column-that-becomes-required-fills-null.md) [248](248-an-enum-that-loses-a-value-is-made-again.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) [317](317-a-value-fits-the-column-ant-made-for-it.md) [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) [330](330-numbers-become-uuids-by-their-value.md) |
| `dialect/postgres/ddl_test.go` | [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) [330](330-numbers-become-uuids-by-their-value.md) |
| `dialect/postgres/expression.go` | [57](057-drift-compares-what-the-server-stored.md) |
| `dialect/postgres/external.go` | [173](173-drift-names-the-types-the-models-use-and-do-not-create.md) |
| `dialect/postgres/functions.go` | [42](042-converters-are-scanner-and-valuer.md) [43](043-database-specific-helpers.md) [137](137-stored-tsvector-columns-have-a-separate-match-helper.md) [145](145-helpers-take-a-field-of-any-type.md) [176](176-ants-structs-have-camelcase-json-keys.md) [218](218-json-conditions-work-on-every-database.md) |
| `dialect/postgres/inspect.go` | [57](057-drift-compares-what-the-server-stored.md) [72](072-partitions-are-not-migrations.md) [73](073-drift-compares-what-models-declare.md) [114](114-an-identity-columns-default-is-not-ants-to-change.md) [133](133-a-concurrent-build-clears-its-leftover.md) [158](158-drift-compares-two-explicit-serial-defaults.md) [174](174-drift-checks-the-views-that-view-models-read.md) |
| `dialect/postgres/locks.go` | [246](246-migrations-say-what-they-lock-and-do-not-queue.md) |
| `dialect/postgres/locks_test.go` | [246](246-migrations-say-what-they-lock-and-do-not-queue.md) |
| `dialect/postgres/migrations.go` | [195](195-migrations-run-on-every-database.md) |
| `dialect/postgres/partitions.go` | [72](072-partitions-are-not-migrations.md) [161](161-a-month-is-read-from-its-bounds.md) [176](176-ants-structs-have-camelcase-json-keys.md) |
| `dialect/postgres/pgxext` | [71](071-dependencies-stay-out-of-the-root-package.md) |
| `dialect/postgres/pgxext/begin.go` | [347](347-with-pgxext-begin-goes-with-the-first-statement.md) |
| `dialect/postgres/pgxext/pgxext.go` | [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) |
| `dialect/postgres/pgxext/read.go` | [267](267-pgxext-runs-queries-on-pgx-itself.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) |
| `dialect/postgres/pgxext/read_ant_test.go` | [267](267-pgxext-runs-queries-on-pgx-itself.md) |
| `dialect/postgres/pgxext/read_test.go` | [267](267-pgxext-runs-queries-on-pgx-itself.md) |
| `dialect/postgres/postgres.go` | [43](043-database-specific-helpers.md) [49](049-postgresql-first.md) [190](190-arithmetic-on-integers-stays-integer.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) [336](336-a-transaction-carries-settings-from-the-context.md) [348](348-only-postgresql-writes-many-rows-with-no-transaction.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md) |
| `dialect/postgres/session.go` | [56](056-failure.md) [174](174-drift-checks-the-views-that-view-models-read.md) [184](184-the-migrate-commands-name-their-database.md) [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md) |
| `dialect/postgres/split_test.go` | [57](057-drift-compares-what-the-server-stored.md) |
| `dialect/postgres/state.go` | [349](349-a-drivers-error-is-read-in-one-place.md) |
| `dialect/postgres/violation.go` | [210](210-a-violation-names-its-constraint.md) [280](280-a-statement-a-migration-made-stale-runs-again.md) [349](349-a-drivers-error-is-read-in-one-place.md) |
| `dialect/postgres/violation_test.go` | [210](210-a-violation-names-its-constraint.md) [280](280-a-statement-a-migration-made-stale-runs-again.md) |
| `dialect/preview.go` | [300](300-development-logs-show-one-line-of-sql.md) |
| `dialect/preview_test.go` | [300](300-development-logs-show-one-line-of-sql.md) |
| `dialect/render.go` | [36](036-derived-tables-keep-the-models-name.md) [38](038-bulk-writes.md) [39](039-global-filters-are-lazy.md) [44](044-many-to-many.md) [49](049-postgresql-first.md) [74](074-dialects-state-their-differences.md) [81](081-a-set-operations-members-keep-their-own-paging.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [95](095-in-means-eq-and-other-value-rules.md) [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) [124](124-a-conflict-target-repeats-a-partial-indexs-predicate.md) [165](165-sql-server-orders-only-where-it-counts.md) [170](170-insertfrom-takes-a-conflict-clause.md) [189](189-copies-of-a-grouped-expression-are-one-expression.md) [190](190-arithmetic-on-integers-stays-integer.md) [200](200-an-enum-is-cast-only-where-it-is-a-type.md) [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) [211](211-literal-matches-escape-with-their-own-character.md) [217](217-a-probe-reaches-inside-a-json-column.md) [218](218-json-conditions-work-on-every-database.md) [235](235-sqlite-stores-what-its-own-functions-read.md) [243](243-a-filter-may-read-through-relations.md) [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) [260](260-mysql-stores-the-zero-time-as-the-first-of-january-of-year-one.md) [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) [265](265-changed-rows-of-one-model-share-an-update.md) [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) [268](268-date-predicates-use-a-clock-with-matching-precision.md) [272](272-relations-filter-the-join-model.md) [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md) [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [288](288-length-counts-every-character.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [311](311-correlated-subqueries-follow-the-outer-alias.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) [326](326-a-relation-condition-can-query-its-own-model.md) [333](333-a-write-reads-the-rows-as-they-were.md) [337](337-one-merge-action-picks-by-case.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md) |
| `dialect/render_test.go` | [49](049-postgresql-first.md) [74](074-dialects-state-their-differences.md) [272](272-relations-filter-the-join-model.md) |
| `dialect/rows_test.go` | [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) [265](265-changed-rows-of-one-model-share-an-update.md) [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) |
| `dialect/self_reads_test.go` | [38](038-bulk-writes.md) [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) |
| `dialect/sqlite/ddl.go` | [183](183-unique-not-null-column-defers-not-null-until-filled.md) [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) [295](295-a-rebuild-on-sqlite-stops-at-a-value-its-new-type-cannot-hold.md) |
| `dialect/sqlite/inspect.go` | [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) |
| `dialect/sqlite/migrations.go` | [195](195-migrations-run-on-every-database.md) [196](196-column-types-per-database.md) |
| `dialect/sqlite/migrations_test.go` | [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) |
| `dialect/sqlite/parse.go` | [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) |
| `dialect/sqlite/runner.go` | [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) |
| `dialect/sqlite/sqlite.go` | [74](074-dialects-state-their-differences.md) [76](076-one-clock-for-times-without-a-zone.md) [118](118-a-sqlite-dsn-says-whether-foreign-keys-are-on.md) [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [152](152-open-refuses-values-the-driver-cannot-take.md) [159](159-a-sqlite-dsn-names-its-lock-behavior.md) [164](164-explain-reads-each-databases-plan-statement.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) [210](210-a-violation-names-its-constraint.md) [235](235-sqlite-stores-what-its-own-functions-read.md) [268](268-date-predicates-use-a-clock-with-matching-precision.md) [349](349-a-drivers-error-is-read-in-one-place.md) |
| `dialect/sqlite/sqlite_test.go` | [118](118-a-sqlite-dsn-says-whether-foreign-keys-are-on.md) [159](159-a-sqlite-dsn-names-its-lock-behavior.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) [210](210-a-violation-names-its-constraint.md) [235](235-sqlite-stores-what-its-own-functions-read.md) [268](268-date-predicates-use-a-clock-with-matching-precision.md) |
| `dialect/sqlserver/bytes_test.go` | [239](239-a-value-binds-as-what-its-column-holds.md) |
| `dialect/sqlserver/ddl.go` | [183](183-unique-not-null-column-defers-not-null-until-filled.md) [199](199-sql-server-defaults-dependents-and-identity.md) [244](244-a-column-that-becomes-required-fills-null.md) |
| `dialect/sqlserver/inspect.go` | [199](199-sql-server-defaults-dependents-and-identity.md) |
| `dialect/sqlserver/migrations.go` | [195](195-migrations-run-on-every-database.md) [196](196-column-types-per-database.md) [317](317-a-value-fits-the-column-ant-made-for-it.md) |
| `dialect/sqlserver/migrations_test.go` | [199](199-sql-server-defaults-dependents-and-identity.md) [237](237-go-lines-run-as-sql-servers-tools-run-them.md) [276](276-what-reads-a-renamed-column-is-made-again.md) |
| `dialect/sqlserver/remake.go` | [199](199-sql-server-defaults-dependents-and-identity.md) [276](276-what-reads-a-renamed-column-is-made-again.md) |
| `dialect/sqlserver/runner.go` | [199](199-sql-server-defaults-dependents-and-identity.md) [246](246-migrations-say-what-they-lock-and-do-not-queue.md) [253](253-reset-drops-by-what-is-bound-to-what.md) [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md) |
| `dialect/sqlserver/split.go` | [199](199-sql-server-defaults-dependents-and-identity.md) [237](237-go-lines-run-as-sql-servers-tools-run-them.md) |
| `dialect/sqlserver/sqlserver.go` | [74](074-dialects-state-their-differences.md) [76](076-one-clock-for-times-without-a-zone.md) [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) [152](152-open-refuses-values-the-driver-cannot-take.md) [164](164-explain-reads-each-databases-plan-statement.md) [165](165-sql-server-orders-only-where-it-counts.md) [180](180-one-kind-tells-a-handler-what-an-error-is.md) [210](210-a-violation-names-its-constraint.md) [268](268-date-predicates-use-a-clock-with-matching-precision.md) [288](288-length-counts-every-character.md) [337](337-one-merge-action-picks-by-case.md) |
| `dialect/sqlserver/sqlserver_test.go` | [180](180-one-kind-tells-a-handler-what-an-error-is.md) [210](210-a-violation-names-its-constraint.md) |
| `dialect/syntax.go` | [31](031-failed-saves.md) [45](045-errors-are-classified-not-wrapped.md) [74](074-dialects-state-their-differences.md) [76](076-one-clock-for-times-without-a-zone.md) [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [152](152-open-refuses-values-the-driver-cannot-take.md) [164](164-explain-reads-each-databases-plan-statement.md) [165](165-sql-server-orders-only-where-it-counts.md) [189](189-copies-of-a-grouped-expression-are-one-expression.md) [190](190-arithmetic-on-integers-stays-integer.md) [200](200-an-enum-is-cast-only-where-it-is-a-type.md) [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) [210](210-a-violation-names-its-constraint.md) [218](218-json-conditions-work-on-every-database.md) [239](239-a-value-binds-as-what-its-column-holds.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) [260](260-mysql-stores-the-zero-time-as-the-first-of-january-of-year-one.md) [265](265-changed-rows-of-one-model-share-an-update.md) [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md) [287](287-a-canceled-write-is-rolled-back-on-request.md) [288](288-length-counts-every-character.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [306](306-mysql-batches-rows-with-generated-keys.md) [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) [333](333-a-write-reads-the-rows-as-they-were.md) [336](336-a-transaction-carries-settings-from-the-context.md) [337](337-one-merge-action-picks-by-case.md) [348](348-only-postgresql-writes-many-rows-with-no-transaction.md) [349](349-a-drivers-error-is-read-in-one-place.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md) |
| `dialect/syntax_test.go` | [74](074-dialects-state-their-differences.md) [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) |
| `dialect/utc_test.go` | [76](076-one-clock-for-times-without-a-zone.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) |
| `dialect/writes.go` | [333](333-a-write-reads-the-rows-as-they-were.md) |
| `dialect/writes_test.go` | [333](333-a-write-reads-the-rows-as-they-were.md) |
| `docker-compose.yml` | [299](299-test-databases-keep-their-data-in-memory.md) |
| `docs/DECISIONS.md` | [8](008-step-1-file-count.md) |
| `docs/api.txt` | [230](230-the-core-query-api-changes-only-by-addition.md) [242](242-the-core-holds-every-name-its-methods-need.md) |
| `errors.go` | [17](017-implemented-ahead-of-the-skeleton.md) [18](018-wrong-model-detection.md) [31](031-failed-saves.md) [65](065-scoped-relations-use-the-same-filter-path.md) [110](110-a-version-the-application-sets-is-the-one-checked.md) [120](120-the-root-does-not-track-and-a-session-does.md) [143](143-paging-arguments-out-of-range-are-errpaging.md) [150](150-a-zero-key-nothing-fills-is-refused.md) [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [217](217-a-probe-reaches-inside-a-json-column.md) [224](224-not-found-names-the-model-and-key.md) [297](297-errors-print-a-sensitive-value-as-redacted.md) [328](328-an-element-given-to-add-is-not-inserted-twice.md) |
| `errors_kind.go` | [45](045-errors-are-classified-not-wrapped.md) [69](069-errors-carry-their-sql.md) [180](180-one-kind-tells-a-handler-what-an-error-is.md) [206](206-driver-error-text-is-value-free-by-default.md) [210](210-a-violation-names-its-constraint.md) [280](280-a-statement-a-migration-made-stale-runs-again.md) [316](316-open-refuses-models-written-for-another-tool.md) [349](349-a-drivers-error-is-read-in-one-place.md) |
| `example_test.go` | [100](100-probes-are-named-after-their-model-in-the-plural.md) |
| `exec.go` | [48](048-replicas.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [154](154-the-ctx-carries-the-transaction.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [207](207-outcome-reported-when-rows-finish.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) [287](287-a-canceled-write-is-rolled-back-on-request.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [334](334-a-transaction-can-be-all-or-nothing.md) [344](344-the-work-is-not-generic.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `exec_internal_test.go` | [227](227-statements-name-their-table-for-spans-and-metrics.md) |
| `go.mod` | [10](010-module-path.md) |
| `ids/ids.go` | [168](168-ids-uuidv7-makes-a-uuid-of-any-16-byte-type.md) [179](179-time-ordered-ids-increase-within-a-millisecond.md) |
| `ids/ids_test.go` | [168](168-ids-uuidv7-makes-a-uuid-of-any-16-byte-type.md) [179](179-time-ordered-ids-increase-within-a-millisecond.md) |
| `internal/errs/errs.go` | [17](017-implemented-ahead-of-the-skeleton.md) [125](125-open-refuses-a-model-it-would-misread.md) [210](210-a-violation-names-its-constraint.md) [349](349-a-drivers-error-is-read-in-one-place.md) |
| `internal/exec/exec.go` | [69](069-errors-carry-their-sql.md) [207](207-outcome-reported-when-rows-finish.md) [280](280-a-statement-a-migration-made-stale-runs-again.md) |
| `internal/exec/observe.go` | [46](046-interceptors.md) [207](207-outcome-reported-when-rows-finish.md) [226](226-transaction-controls-are-statements-to-interceptors.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) |
| `internal/exec/observe_rows_test.go` | [207](207-outcome-reported-when-rows-finish.md) |
| `internal/exec/operation.go` | [226](226-transaction-controls-are-statements-to-interceptors.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) |
| `internal/exec/operation_test.go` | [226](226-transaction-controls-are-statements-to-interceptors.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) |
| `internal/exec/reader.go` | [267](267-pgxext-runs-queries-on-pgx-itself.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md) |
| `internal/exec/rows.go` | [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `internal/exec/setting.go` | [336](336-a-transaction-carries-settings-from-the-context.md) |
| `internal/exec/stale.go` | [280](280-a-statement-a-migration-made-stale-runs-again.md) |
| `internal/exec/stale_test.go` | [280](280-a-statement-a-migration-made-stale-runs-again.md) |
| `internal/jsontext/jsontext.go` | [109](109-numbers-inside-an-interface-read-as-json-number.md) |
| `internal/liveschema/liveschema.go` | [174](174-drift-checks-the-views-that-view-models-read.md) |
| `internal/meta/bound_test.go` | [323](323-postgres-parameters-without-a-description.md) |
| `internal/meta/context.go` | [355](355-a-method-of-table-compiles-where-it-is-called.md) |
| `internal/meta/interval.go` | [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) |
| `internal/meta/json.go` | [217](217-a-probe-reaches-inside-a-json-column.md) [239](239-a-value-binds-as-what-its-column-holds.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [317](317-a-value-fits-the-column-ant-made-for-it.md) [323](323-postgres-parameters-without-a-description.md) |
| `internal/meta/json_path_test.go` | [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [217](217-a-probe-reaches-inside-a-json-column.md) |
| `internal/meta/json_test.go` | [217](217-a-probe-reaches-inside-a-json-column.md) |
| `internal/meta/key_test.go` | [138](138-a-uint64-column-on-postgresql-is-numeric.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) |
| `internal/meta/meta.go` | [19](019-a-zero-generated-key-means-assign-one.md) [25](025-scanning.md) [40](040-soft-deletes-are-a-filter.md) [41](041-automatic-timestamps.md) [51](051-modeling-added-for-migrations.md) [64](064-through-relations-are-read-only-pivots.md) [65](065-scoped-relations-use-the-same-filter-path.md) [66](066-several-models-can-share-a-table.md) [67](067-naming-and-conventions-are-global.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [87](087-an-embedded-field-must-be-a-struct-value.md) [92](092-tracked-values-compare-as-stored.md) [95](095-in-means-eq-and-other-value-rules.md) [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [101](101-probes-are-pinned.md) [105](105-read-mostly-registries-are-copy-on-write-snapshots.md) [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [125](125-open-refuses-a-model-it-would-misread.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) [151](151-deletedat-is-a-time-or-null-in-json.md) [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [185](185-an-unexported-embedded-struct-promotes-its-exported-fields.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [216](216-unix-milliseconds.md) [217](217-a-probe-reaches-inside-a-json-column.md) [223](223-default-names-follow-go-initialisms-and-generic-models-drop-package-paths.md) [228](228-naming-callbacks-receive-the-default-name.md) [239](239-a-value-binds-as-what-its-column-holds.md) [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md) [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) [269](269-relations-refuse-plain-integer-to-text-keys.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [327](327-values-with-hidden-state-are-copied-through-value-and-scan.md) [328](328-an-element-given-to-add-is-not-inserted-twice.md) [345](345-a-key-that-is-the-parents-is-not-generated.md) [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md) |
| `internal/meta/meta_test.go` | [66](066-several-models-can-share-a-table.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [87](087-an-embedded-field-must-be-a-struct-value.md) [101](101-probes-are-pinned.md) [105](105-read-mostly-registries-are-copy-on-write-snapshots.md) [223](223-default-names-follow-go-initialisms-and-generic-models-drop-package-paths.md) |
| `internal/meta/parameter.go` | [323](323-postgres-parameters-without-a-description.md) |
| `internal/meta/proto.go` | [316](316-open-refuses-models-written-for-another-tool.md) |
| `internal/meta/proto_test.go` | [316](316-open-refuses-models-written-for-another-tool.md) |
| `internal/meta/read.go` | [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md) [152](152-open-refuses-values-the-driver-cannot-take.md) [160](160-sqlite-time-aggregates-read-text.md) [239](239-a-value-binds-as-what-its-column-holds.md) [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md) [317](317-a-value-fits-the-column-ant-made-for-it.md) |
| `internal/meta/read_test.go` | [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [160](160-sqlite-time-aggregates-read-text.md) [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md) |
| `internal/meta/utc.go` | [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) |
| `internal/pgfake/pgfake.go` | [267](267-pgxext-runs-queries-on-pgx-itself.md) |
| `internal/planned/planned.go` | [276](276-what-reads-a-renamed-column-is-made-again.md) |
| `internal/planned/planned_test.go` | [276](276-what-reads-a-renamed-column-is-made-again.md) |
| `internal/scan/scan.go` | [25](025-scanning.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [87](087-an-embedded-field-must-be-a-struct-value.md) [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) [160](160-sqlite-time-aggregates-read-text.md) [207](207-outcome-reported-when-rows-finish.md) [344](344-the-work-is-not-generic.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `internal/testdb/schema.go` | [16](016-test-schema-is-hand-written.md) |
| `internal/testdb/testdb.go` | [16](016-test-schema-is-hand-written.md) [26](026-feature-examples-run-on-postgresql-only.md) [299](299-test-databases-keep-their-data-in-memory.md) |
| `internal/track/pending.go` | [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) |
| `internal/track/pending_test.go` | [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) |
| `internal/track/snapshot.go` | [92](092-tracked-values-compare-as-stored.md) [273](273-a-save-refuses-to-lose-a-childs-values.md) [327](327-values-with-hidden-state-are-copied-through-value-and-scan.md) |
| `internal/track/track.go` | [27](027-all-returns-t.md) [28](028-identity-and-relation-slices.md) [30](030-tracking-follows-keys-not-addresses.md) [32](032-navigation-and-foreign-key-changes.md) [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [92](092-tracked-values-compare-as-stored.md) [93](093-tracking-follows-what-a-save-wrote.md) [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) [123](123-an-after-hooks-edit-is-a-change-to-save.md) [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) [166](166-find-reads-the-row-after-a-bulk-delete.md) [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) [332](332-an-address-means-the-row-it-holds.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md) |
| `internal/track/track_test.go` | [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [92](092-tracked-values-compare-as-stored.md) [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [332](332-an-address-means-the-row-it-holds.md) |
| `internal/track/valuer_snapshot_test.go` | [327](327-values-with-hidden-state-are-copied-through-value-and-scan.md) |
| `internal/valuer/bytes16_test.go` | [317](317-a-value-fits-the-column-ant-made-for-it.md) |
| `internal/valuer/case.go` | [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) |
| `internal/valuer/day.go` | [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) |
| `internal/valuer/pgarray.go` | [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) |
| `internal/valuer/valuer.go` | [317](317-a-value-fits-the-column-ant-made-for-it.md) |
| `lifecycle_hooks.go` | [47](047-hooks-run-inside-the-write.md) [105](105-read-mostly-registries-are-copy-on-write-snapshots.md) [123](123-an-after-hooks-edit-is-a-change-to-save.md) [154](154-the-ctx-carries-the-transaction.md) [157](157-insert-validation-leaves-zero-default-fields-to-the-database.md) [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [240](240-bulk-writes-validate-by-default.md) [274](274-a-hook-with-another-signature-is-refused.md) [282](282-validate-checks-an-entity-before-any-write.md) [283](283-a-method-is-looked-up-by-a-constant-name.md) [322](322-update-on-a-table-writes-a-whole-entity.md) [361](361-hooks-of-several-embedded-structs-each-run.md) |
| `lifecycle_validate.go` | [240](240-bulk-writes-validate-by-default.md) [282](282-validate-checks-an-entity-before-any-write.md) |
| `metrics/metrics.go` | [176](176-ants-structs-have-camelcase-json-keys.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) [277](277-opentelemetry-metrics-use-the-conventions-names.md) |
| `metrics/metrics_test.go` | [227](227-statements-name-their-table-for-spans-and-metrics.md) |
| `metrics/operation_test.go` | [226](226-transaction-controls-are-statements-to-interceptors.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) |
| `migrate/cli.go` | [11](011-migration-model.md) [55](055-renames.md) [58](058-squashing-needs-no-coordination.md) [59](059-adopting-an-existing-database.md) [116](116-code-files-rerun-after-versioned-migrations.md) [117](117-the-migrate-program-takes-the-applications-options.md) [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [129](129-status-check-fails-a-deploy-gate.md) [144](144-script-stops-before-a-go-migration.md) [172](172-an-enum-value-renames-in-place.md) [174](174-drift-checks-the-views-that-view-models-read.md) [184](184-the-migrate-commands-name-their-database.md) [194](194-migration-support-is-made-of-replaceable-parts.md) [261](261-up-refuses-tables-it-has-no-record-of.md) [281](281-a-history-of-another-program-is-not-repaired.md) [352](352-the-migrate-commands-take-a-pool.md) |
| `migrate/config.go` | [11](011-migration-model.md) [60](060-one-program-two-jobs.md) [117](117-the-migrate-program-takes-the-applications-options.md) [177](177-drift-names-what-it-compared.md) [184](184-the-migrate-commands-name-their-database.md) [246](246-migrations-say-what-they-lock-and-do-not-queue.md) [261](261-up-refuses-tables-it-has-no-record-of.md) [352](352-the-migrate-commands-take-a-pool.md) |
| `migrate/engine.go` | [50](050-three-layers-for-migrations.md) [56](056-failure.md) [58](058-squashing-needs-no-coordination.md) [115](115-a-file-outside-a-transaction-is-recorded-before-it-runs.md) [116](116-code-files-rerun-after-versioned-migrations.md) [126](126-a-migration-runs-as-it-says-or-not-at-all.md) [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [162](162-a-failed-migration-names-its-statement.md) [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) [198](198-mysql-ddl-files-run-without-a-transaction.md) [246](246-migrations-say-what-they-lock-and-do-not-queue.md) [247](247-history-times-keep-the-order-migrations-ran-in.md) [251](251-a-migration-file-runs-one-statement-at-a-time.md) [261](261-up-refuses-tables-it-has-no-record-of.md) [281](281-a-history-of-another-program-is-not-repaired.md) [309](309-migrations-in-folders-run-in-place.md) |
| `migrate/existing.go` | [261](261-up-refuses-tables-it-has-no-record-of.md) [281](281-a-history-of-another-program-is-not-repaired.md) [308](308-up-follows-search-path-and-failed-run-advice.md) [351](351-what-a-program-does-with-migrations-is-a-function.md) |
| `migrate/functions.go` | [351](351-what-a-program-does-with-migrations-is-a-function.md) |
| `migrate/generate.go` | [55](055-renames.md) [58](058-squashing-needs-no-coordination.md) [59](059-adopting-an-existing-database.md) [82](082-a-rename-must-land-on-a-name-the-models-have.md) [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [128](128-adopt-leaves-out-roles.md) [198](198-mysql-ddl-files-run-without-a-transaction.md) [201](201-diff-writes-no-file-when-there-is-nothing-to-run.md) [236](236-adopt-leaves-out-what-drops-tables.md) [245](245-changes-that-refuse-a-transaction-get-their-own-file.md) [309](309-migrations-in-folders-run-in-place.md) |
| `migrate/history.go` | [115](115-a-file-outside-a-transaction-is-recorded-before-it-runs.md) [196](196-column-types-per-database.md) [247](247-history-times-keep-the-order-migrations-ran-in.md) [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md) |
| `migrate/internal_test.go` | [55](055-renames.md) [56](056-failure.md) [236](236-adopt-leaves-out-what-drops-tables.md) [308](308-up-follows-search-path-and-failed-run-advice.md) |
| `migrate/locks.go` | [246](246-migrations-say-what-they-lock-and-do-not-queue.md) |
| `migrate/migrate_test.go` | [50](050-three-layers-for-migrations.md) [56](056-failure.md) |
| `migrate/migration.go` | [56](056-failure.md) [58](058-squashing-needs-no-coordination.md) [116](116-code-files-rerun-after-versioned-migrations.md) [126](126-a-migration-runs-as-it-says-or-not-at-all.md) [199](199-sql-server-defaults-dependents-and-identity.md) [309](309-migrations-in-folders-run-in-place.md) |
| `migrate/operate.go` | [57](057-drift-compares-what-the-server-stored.md) [59](059-adopting-an-existing-database.md) [73](073-drift-compares-what-models-declare.md) [113](113-a-missing-versions-folder-is-an-error.md) [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [144](144-script-stops-before-a-go-migration.md) [158](158-drift-compares-two-explicit-serial-defaults.md) [173](173-drift-names-the-types-the-models-use-and-do-not-create.md) [174](174-drift-checks-the-views-that-view-models-read.md) [177](177-drift-names-what-it-compared.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [247](247-history-times-keep-the-order-migrations-ran-in.md) [281](281-a-history-of-another-program-is-not-repaired.md) [308](308-up-follows-search-path-and-failed-run-advice.md) [309](309-migrations-in-folders-run-in-place.md) [340](340-a-unique-column-can-be-the-key.md) [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md) [351](351-what-a-program-does-with-migrations-is-a-function.md) |
| `migrate/registry.go` | [56](056-failure.md) |
| `migrate/source.go` | [11](011-migration-model.md) [60](060-one-program-two-jobs.md) [113](113-a-missing-versions-folder-is-an-error.md) [309](309-migrations-in-folders-run-in-place.md) |
| `model_config.go` | [19](019-a-zero-generated-key-means-assign-one.md) [21](021-configuration-runs-when-a-context-opens.md) [41](041-automatic-timestamps.md) [51](051-modeling-added-for-migrations.md) [54](054-foreign-keys.md) [64](064-through-relations-are-read-only-pivots.md) [65](065-scoped-relations-use-the-same-filter-path.md) [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [145](145-helpers-take-a-field-of-any-type.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [208](208-writes-by-key-carry-the-models-filters.md) [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md) [240](240-bulk-writes-validate-by-default.md) [272](272-relations-filter-the-join-model.md) [274](274-a-hook-with-another-signature-is-refused.md) [283](283-a-method-is-looked-up-by-a-constant-name.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) [354](354-a-package-that-names-the-context-compiles-little.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) [361](361-hooks-of-several-embedded-structs-each-run.md) [363](363-a-base-structs-filter-is-moved-to-the-models-table.md) [364](364-a-touch-moves-the-parents-version.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md) |
| `model_fields.go` | [217](217-a-probe-reaches-inside-a-json-column.md) [231](231-probe-errors-name-the-call-and-the-fix.md) [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md) |
| `model_fields_internal_test.go` | [231](231-probe-errors-name-the-call-and-the-fix.md) |
| `model_misread.go` | [316](316-open-refuses-models-written-for-another-tool.md) |
| `model_schema.go` | [21](021-configuration-runs-when-a-context-opens.md) [51](051-modeling-added-for-migrations.md) [54](054-foreign-keys.md) [66](066-several-models-can-share-a-table.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [117](117-the-migrate-program-takes-the-applications-options.md) [125](125-open-refuses-a-model-it-would-misread.md) [131](131-a-foreign-key-column-follows-its-target.md) [132](132-default-names-are-valid-and-distinct.md) [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [152](152-open-refuses-values-the-driver-cannot-take.md) [174](174-drift-checks-the-views-that-view-models-read.md) [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) [194](194-migration-support-is-made-of-replaceable-parts.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [207](207-outcome-reported-when-rows-finish.md) [238](238-sql-server-refuses-a-self-reference-that-cascades.md) [272](272-relations-filter-the-join-model.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [316](316-open-refuses-models-written-for-another-tool.md) [317](317-a-value-fits-the-column-ant-made-for-it.md) [326](326-a-relation-condition-can-query-its-own-model.md) [345](345-a-key-that-is-the-parents-is-not-generated.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `options.go` | [29](029-sessions.md) [48](048-replicas.md) [61](061-sessions-take-options.md) [69](069-errors-carry-their-sql.md) [120](120-the-root-does-not-track-and-a-session-does.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [194](194-migration-support-is-made-of-replaceable-parts.md) [287](287-a-canceled-write-is-rolled-back-on-request.md) |
| `options_conventions.go` | [67](067-naming-and-conventions-are-global.md) [117](117-the-migrate-program-takes-the-applications-options.md) [228](228-naming-callbacks-receive-the-default-name.md) |
| `qb/aliased_test.go` | [14](014-the-dialect-interface-exposes-an-internal-type.md) [62](062-the-statement-ast-is-public.md) [190](190-arithmetic-on-integers-stays-integer.md) [225](225-relation-subqueries-alias-by-depth.md) [243](243-a-filter-may-read-through-relations.md) [311](311-correlated-subqueries-follow-the-outer-alias.md) [363](363-a-base-structs-filter-is-moved-to-the-models-table.md) |
| `qb/deferred_test.go` | [311](311-correlated-subqueries-follow-the-outer-alias.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) |
| `qb/json.go` | [217](217-a-probe-reaches-inside-a-json-column.md) [218](218-json-conditions-work-on-every-database.md) |
| `qb/qb.go` | [14](014-the-dialect-interface-exposes-an-internal-type.md) [39](039-global-filters-are-lazy.md) [62](062-the-statement-ast-is-public.md) [68](068-sensitive-values-are-wrapped-when-bound.md) [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) [124](124-a-conflict-target-repeats-a-partial-indexs-predicate.md) [190](190-arithmetic-on-integers-stays-integer.md) [200](200-an-enum-is-cast-only-where-it-is-a-type.md) [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) [211](211-literal-matches-escape-with-their-own-character.md) [225](225-relation-subqueries-alias-by-depth.md) [239](239-a-value-binds-as-what-its-column-holds.md) [243](243-a-filter-may-read-through-relations.md) [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md) [288](288-length-counts-every-character.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) [311](311-correlated-subqueries-follow-the-outer-alias.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [326](326-a-relation-condition-can-query-its-own-model.md) [333](333-a-write-reads-the-rows-as-they-were.md) [363](363-a-base-structs-filter-is-moved-to-the-models-table.md) |
| `query.go` | [1](001-ant-ordered-replaces-cmp-ordered.md) [3](003-find-takes-a-generic-key.md) [6](006-return-shapes-and-tracking.md) [18](018-wrong-model-detection.md) [20](020-queries-are-immutable.md) [23](023-guarding-bulk-writes.md) [27](027-all-returns-t.md) [28](028-identity-and-relation-slices.md) [33](033-include-shape-functions.md) [36](036-derived-tables-keep-the-models-name.md) [37](037-references-to-outer-queries.md) [38](038-bulk-writes.md) [40](040-soft-deletes-are-a-filter.md) [80](080-every-write-moves-the-version-on.md) [81](081-a-set-operations-members-keep-their-own-paging.md) [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [145](145-helpers-take-a-field-of-any-type.md) [148](148-a-query-with-computed-fields-stays-tracked.md) [154](154-the-ctx-carries-the-transaction.md) [164](164-explain-reads-each-databases-plan-statement.md) [166](166-find-reads-the-row-after-a-bulk-delete.md) [169](169-a-join-and-a-projection-count-and-show-their-sql.md) [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [207](207-outcome-reported-when-rows-finish.md) [224](224-not-found-names-the-model-and-key.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) [240](240-bulk-writes-validate-by-default.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md) [267](267-pgxext-runs-queries-on-pgx-itself.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) [287](287-a-canceled-write-is-rolled-back-on-request.md) [305](305-recursive-keeps-a-relations-own-conditions.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) [334](334-a-transaction-can-be-all-or-nothing.md) [339](339-a-rename-is-rewritten-by-a-tool.md) [344](344-the-work-is-not-generic.md) [354](354-a-package-that-names-the-context-compiles-little.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `query_aggregate.go` | [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [145](145-helpers-take-a-field-of-any-type.md) [169](169-a-join-and-a-projection-count-and-show-their-sql.md) [207](207-outcome-reported-when-rows-finish.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `query_builder.go` | [4](004-conditions-are-not-tied-to-a-model.md) [18](018-wrong-model-detection.md) [20](020-queries-are-immutable.md) [34](034-self-joins.md) [37](037-references-to-outer-queries.md) [143](143-paging-arguments-out-of-range-are-errpaging.md) [169](169-a-join-and-a-projection-count-and-show-their-sql.md) [203](203-wide-joins-filter-a-derived-table.md) [231](231-probe-errors-name-the-call-and-the-fix.md) [243](243-a-filter-may-read-through-relations.md) [272](272-relations-filter-the-join-model.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) [326](326-a-relation-condition-can-query-its-own-model.md) [344](344-the-work-is-not-generic.md) |
| `query_cond.go` | [1](001-ant-ordered-replaces-cmp-ordered.md) [4](004-conditions-are-not-tied-to-a-model.md) [7](007-eq-with-a-nil-pointer.md) [23](023-guarding-bulk-writes.md) [68](068-sensitive-values-are-wrapped-when-bound.md) [95](095-in-means-eq-and-other-value-rules.md) [145](145-helpers-take-a-field-of-any-type.md) [146](146-ne-matches-null-as-go-does.md) [211](211-literal-matches-escape-with-their-own-character.md) [217](217-a-probe-reaches-inside-a-json-column.md) [225](225-relation-subqueries-alias-by-depth.md) [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md) [268](268-date-predicates-use-a-clock-with-matching-precision.md) [270](270-date-predicates-refuse-unix-integer-columns.md) [272](272-relations-filter-the-join-model.md) [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [353](353-a-required-column-is-read-as-a-nullable-one.md) |
| `query_cursor.go` | [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md) [320](320-a-cursor-names-the-ordering-it-is-from.md) |
| `query_cursor_internal_test.go` | [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md) |
| `query_expr.go` | [35](035-typed-expressions.md) [43](043-database-specific-helpers.md) [68](068-sensitive-values-are-wrapped-when-bound.md) [145](145-helpers-take-a-field-of-any-type.md) [146](146-ne-matches-null-as-go-does.md) [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) [190](190-arithmetic-on-integers-stays-integer.md) [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) [217](217-a-probe-reaches-inside-a-json-column.md) [225](225-relation-subqueries-alias-by-depth.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md) [243](243-a-filter-may-read-through-relations.md) [288](288-length-counts-every-character.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) [326](326-a-relation-condition-can-query-its-own-model.md) [353](353-a-required-column-is-read-as-a-nullable-one.md) |
| `query_expr_internal_test.go` | [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) |
| `query_join.go` | [5](005-select-closures-run-client-side.md) [9](009-owner-review-of-step-1.md) [34](034-self-joins.md) [145](145-helpers-take-a-field-of-any-type.md) [169](169-a-join-and-a-projection-count-and-show-their-sql.md) [326](326-a-relation-condition-can-query-its-own-model.md) |
| `query_paging.go` | [81](081-a-set-operations-members-keep-their-own-paging.md) [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) [143](143-paging-arguments-out-of-range-are-errpaging.md) [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md) [176](176-ants-structs-have-camelcase-json-keys.md) [217](217-a-probe-reaches-inside-a-json-column.md) [275](275-a-cursor-bounds-its-first-column.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) [320](320-a-cursor-names-the-ordering-it-is-from.md) [335](335-the-last-page-tells-the-total.md) [354](354-a-package-that-names-the-context-compiles-little.md) |
| `query_plan.go` | [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) [322](322-update-on-a-table-writes-a-whole-entity.md) |
| `query_plan_internal_test.go` | [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) |
| `query_projection.go` | [5](005-select-closures-run-client-side.md) [35](035-typed-expressions.md) [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md) [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) [169](169-a-join-and-a-projection-count-and-show-their-sql.md) [224](224-not-found-names-the-model-and-key.md) [354](354-a-package-that-names-the-context-compiles-little.md) |
| `query_raw.go` | [24](024-raw-sql-arguments.md) [27](027-all-returns-t.md) [87](087-an-embedded-field-must-be-a-struct-value.md) [207](207-outcome-reported-when-rows-finish.md) [224](224-not-found-names-the-model-and-key.md) [334](334-a-transaction-can-be-all-or-nothing.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `query_subquery.go` | [37](037-references-to-outer-queries.md) [81](081-a-set-operations-members-keep-their-own-paging.md) [200](200-an-enum-is-cast-only-where-it-is-a-type.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) [326](326-a-relation-condition-can-query-its-own-model.md) |
| `relation_include.go` | [33](033-include-shape-functions.md) [44](044-many-to-many.md) [65](065-scoped-relations-use-the-same-filter-path.md) [93](093-tracking-follows-what-a-save-wrote.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) [272](272-relations-filter-the-join-model.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) [302](302-an-ordered-include-past-one-batch-reads-by-parents.md) [307](307-include-attaches-what-the-database-matched-by-collation.md) [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md) [344](344-the-work-is-not-generic.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md) |
| `relation_joined.go` | [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md) [148](148-a-query-with-computed-fields-stays-tracked.md) [163](163-includejoined-applies-the-relations-own-conditions.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) [344](344-the-work-is-not-generic.md) |
| `relation_nested_test.go` | [225](225-relation-subqueries-alias-by-depth.md) |
| `relation_pivot.go` | [44](044-many-to-many.md) [64](064-through-relations-are-read-only-pivots.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) [272](272-relations-filter-the-join-model.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [297](297-errors-print-a-sensitive-value-as-redacted.md) |
| `relation_pivot_internal_test.go` | [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) |
| `schema/change.go` | [78](078-a-replaced-column-takes-its-dependents-along-and-they.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [130](130-partitioning-is-part-of-the-table.md) [131](131-a-foreign-key-column-follows-its-target.md) [133](133-a-concurrent-build-clears-its-leftover.md) [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md) [172](172-an-enum-value-renames-in-place.md) [183](183-unique-not-null-column-defers-not-null-until-filled.md) [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) [244](244-a-column-that-becomes-required-fills-null.md) [248](248-an-enum-that-loses-a-value-is-made-again.md) [330](330-numbers-become-uuids-by-their-value.md) |
| `schema/dialect.go` | [50](050-three-layers-for-migrations.md) [57](057-drift-compares-what-the-server-stored.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [173](173-drift-names-the-types-the-models-use-and-do-not-create.md) [174](174-drift-checks-the-views-that-view-models-read.md) [194](194-migration-support-is-made-of-replaceable-parts.md) [196](196-column-types-per-database.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [244](244-a-column-that-becomes-required-fills-null.md) [246](246-migrations-say-what-they-lock-and-do-not-queue.md) [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md) |
| `schema/diff.go` | [50](050-three-layers-for-migrations.md) [52](052-new-not-null-columns-fill-existing-rows.md) [55](055-renames.md) [73](073-drift-compares-what-models-declare.md) [78](078-a-replaced-column-takes-its-dependents-along-and-they.md) [82](082-a-rename-must-land-on-a-name-the-models-have.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [114](114-an-identity-columns-default-is-not-ants-to-change.md) [130](130-partitioning-is-part-of-the-table.md) [172](172-an-enum-value-renames-in-place.md) [248](248-an-enum-that-loses-a-value-is-made-again.md) [276](276-what-reads-a-renamed-column-is-made-again.md) [312](312-a-type-change-rebuilds-what-compares-the-column.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) [329](329-dropped-tables-and-columns-go-after-the-new-ones.md) [345](345-a-key-that-is-the-parents-is-not-generated.md) |
| `schema/diff_test.go` | [50](050-three-layers-for-migrations.md) [52](052-new-not-null-columns-fill-existing-rows.md) [53](053-names-follow-postgresqls-defaults.md) [54](054-foreign-keys.md) [55](055-renames.md) [78](078-a-replaced-column-takes-its-dependents-along-and-they.md) [82](082-a-rename-must-land-on-a-name-the-models-have.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [133](133-a-concurrent-build-clears-its-leftover.md) [172](172-an-enum-value-renames-in-place.md) [248](248-an-enum-that-loses-a-value-is-made-again.md) [312](312-a-type-change-rebuilds-what-compares-the-column.md) [329](329-dropped-tables-and-columns-go-after-the-new-ones.md) |
| `schema/identity_test.go` | [114](114-an-identity-columns-default-is-not-ants-to-change.md) |
| `schema/naming.go` | [53](053-names-follow-postgresqls-defaults.md) [132](132-default-names-are-valid-and-distinct.md) |
| `schema/naming_test.go` | [132](132-default-names-are-valid-and-distinct.md) |
| `schema/probes_test.go` | [52](052-new-not-null-columns-fill-existing-rows.md) [53](053-names-follow-postgresqls-defaults.md) [78](078-a-replaced-column-takes-its-dependents-along-and-they.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [172](172-an-enum-value-renames-in-place.md) |
| `schema/rebuild.go` | [244](244-a-column-that-becomes-required-fills-null.md) |
| `schema/rename.go` | [55](055-renames.md) [82](082-a-rename-must-land-on-a-name-the-models-have.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [172](172-an-enum-value-renames-in-place.md) |
| `schema/retype_test.go` | [94](094-migrations-keep-a-columns-dependents-working-while-it.md) |
| `schema/schema.go` | [51](051-modeling-added-for-migrations.md) [54](054-foreign-keys.md) [130](130-partitioning-is-part-of-the-table.md) [133](133-a-concurrent-build-clears-its-leftover.md) [174](174-drift-checks-the-views-that-view-models-read.md) |
| `schema/schematest/dependents.go` | [276](276-what-reads-a-renamed-column-is-made-again.md) |
| `schema/schematest/schematest.go` | [194](194-migration-support-is-made-of-replaceable-parts.md) |
| `schema/script.go` | [11](011-migration-model.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [131](131-a-foreign-key-column-follows-its-target.md) [132](132-default-names-are-valid-and-distinct.md) [172](172-an-enum-value-renames-in-place.md) [183](183-unique-not-null-column-defers-not-null-until-filled.md) [244](244-a-column-that-becomes-required-fills-null.md) [245](245-changes-that-refuse-a-transaction-get-their-own-file.md) |
| `schema/script_not_null_test.go` | [183](183-unique-not-null-column-defers-not-null-until-filled.md) |
| `schema/split.go` | [245](245-changes-that-refuse-a-transaction-get-their-own-file.md) |
| `schema/split_test.go` | [245](245-changes-that-refuse-a-transaction-get-their-own-file.md) |
| `secure/exact.go` | [338](338-an-encrypted-column-is-looked-up-by-equal-ciphertext.md) |
| `secure/exact_test.go` | [338](338-an-encrypted-column-is-looked-up-by-equal-ciphertext.md) |
| `secure/secure.go` | [95](095-in-means-eq-and-other-value-rules.md) [105](105-read-mostly-registries-are-copy-on-write-snapshots.md) [109](109-numbers-inside-an-interface-read-as-json-number.md) [338](338-an-encrypted-column-is-looked-up-by-equal-ciphertext.md) |
| `secure/secure_test.go` | [95](095-in-means-eq-and-other-value-rules.md) |
| `skills/ant/SKILL.md` | [104](104-a-skill-for-coding-agents-ships-in-the-module.md) [226](226-transaction-controls-are-statements-to-interceptors.md) |
| `table.go` | [3](003-find-takes-a-generic-key.md) [6](006-return-shapes-and-tracking.md) [22](022-inserts-run-one-statement-per-row.md) [39](039-global-filters-are-lazy.md) [40](040-soft-deletes-are-a-filter.md) [80](080-every-write-moves-the-version-on.md) [145](145-helpers-take-a-field-of-any-type.md) [154](154-the-ctx-carries-the-transaction.md) [166](166-find-reads-the-row-after-a-bulk-delete.md) [187](187-reads-that-serve-a-write-use-the-primary.md) [224](224-not-found-names-the-model-and-key.md) [231](231-probe-errors-name-the-call-and-the-fix.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [321](321-a-page-of-a-table-is-in-the-order-of-its-key.md) [322](322-update-on-a-table-writes-a-whole-entity.md) [339](339-a-rename-is-rewritten-by-a-tool.md) [354](354-a-package-that-names-the-context-compiles-little.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `tests/api/api_test.go` | [71](071-dependencies-stay-out-of-the-root-package.md) [242](242-the-core-holds-every-name-its-methods-need.md) |
| `tests/api/core_test.go` | [230](230-the-core-query-api-changes-only-by-addition.md) [242](242-the-core-holds-every-name-its-methods-need.md) |
| `tests/api/deprecated_test.go` | [339](339-a-rename-is-rewritten-by-a-tool.md) |
| `tests/api/lazy_test.go` | [355](355-a-method-of-table-compiles-where-it-is-called.md) |
| `tests/api/skill_test.go` | [104](104-a-skill-for-coding-agents-ships-in-the-module.md) |
| `tests/api/testdata/core.txt` | [242](242-the-core-holds-every-name-its-methods-need.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) |
| `tests/benchmarks/allocs_test.go` | [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) |
| `tests/benchmarks/budget_test.go` | [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) [267](267-pgxext-runs-queries-on-pgx-itself.md) |
| `tests/benchmarks/fake_test.go` | [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) |
| `tests/benchmarks/parallel_test.go` | [105](105-read-mostly-registries-are-copy-on-write-snapshots.md) |
| `tests/benchmarks/size_test.go` | [283](283-a-method-is-looked-up-by-a-constant-name.md) [344](344-the-work-is-not-generic.md) [354](354-a-package-that-names-the-context-compiles-little.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) |
| `tests/concurrency/callbacks_test.go` | [46](046-interceptors.md) [47](047-hooks-run-inside-the-write.md) [48](048-replicas.md) [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [105](105-read-mostly-registries-are-copy-on-write-snapshots.md) |
| `tests/concurrency/configure_test.go` | [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) |
| `tests/concurrency/sessions_test.go` | [29](029-sessions.md) [61](061-sessions-take-options.md) [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) |
| `tests/concurrency/tracking_test.go` | [79](079-a-tracking-context-serves-one-operation-at-a-time.md) |
| `tests/concurrency/tx_test.go` | [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [106](106-begin-inside-a-transaction-opens-a-savepoint.md) |
| `tests/conformance` | [16](016-test-schema-is-hand-written.md) [44](044-many-to-many.md) [64](064-through-relations-are-read-only-pivots.md) [81](081-a-set-operations-members-keep-their-own-paging.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [96](096-a-forced-update-stamps-updatedat.md) [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) [103](103-an-upserts-update-stamps-updatedat.md) [110](110-a-version-the-application-sets-is-the-one-checked.md) [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [143](143-paging-arguments-out-of-range-are-errpaging.md) |
| `tests/conformance/change_tracking/added_element_test.go` | [328](328-an-element-given-to-add-is-not-inserted-twice.md) |
| `tests/conformance/change_tracking/bulk_delete_test.go` | [166](166-find-reads-the-row-after-a-bulk-delete.md) |
| `tests/conformance/change_tracking/has_one_test.go` | [149](149-a-has-one-pointer-is-the-truth-about-its-row.md) |
| `tests/conformance/change_tracking/hidden_state_test.go` | [327](327-values-with-hidden-state-are-copied-through-value-and-scan.md) |
| `tests/conformance/change_tracking/lost_edits_test.go` | [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md) |
| `tests/conformance/change_tracking/moved_rows_test.go` | [341](341-a-save-goes-from-a-parent-to-what-it-holds.md) [342](342-a-new-key-beats-an-emptied-pointer.md) |
| `tests/conformance/change_tracking/partial_relations_test.go` | [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md) |
| `tests/conformance/change_tracking/rollback_after_test.go` | [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) [332](332-an-address-means-the-row-it-holds.md) |
| `tests/conformance/change_tracking/save_changes_test.go` | [30](030-tracking-follows-keys-not-addresses.md) [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md) |
| `tests/conformance/change_tracking/shared_update_conflict_test.go` | [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) |
| `tests/conformance/change_tracking/touch_test.go` | [364](364-a-touch-moves-the-parents-version.md) |
| `tests/conformance/change_tracking/touch_version_test.go` | [364](364-a-touch-moves-the-parents-version.md) |
| `tests/conformance/change_tracking/unloaded_children_parameters_test.go` | [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md) |
| `tests/conformance/change_tracking/unloaded_children_test.go` | [273](273-a-save-refuses-to-lose-a-childs-values.md) |
| `tests/conformance/change_tracking/with_test.go` | [148](148-a-query-with-computed-fields-stays-tracked.md) |
| `tests/conformance/developer_tooling/builder_errors_test.go` | [1](001-ant-ordered-replaces-cmp-ordered.md) [4](004-conditions-are-not-tied-to-a-model.md) [17](017-implemented-ahead-of-the-skeleton.md) [18](018-wrong-model-detection.md) [100](100-probes-are-named-after-their-model-in-the-plural.md) [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md) |
| `tests/conformance/developer_tooling/constraint_test.go` | [210](210-a-violation-names-its-constraint.md) |
| `tests/conformance/developer_tooling/development_logger_test.go` | [300](300-development-logs-show-one-line-of-sql.md) |
| `tests/conformance/developer_tooling/error_hints_test.go` | [231](231-probe-errors-name-the-call-and-the-fix.md) |
| `tests/conformance/developer_tooling/error_kind_test.go` | [180](180-one-kind-tells-a-handler-what-an-error-is.md) |
| `tests/conformance/developer_tooling/explain_test.go` | [164](164-explain-reads-each-databases-plan-statement.md) |
| `tests/conformance/developer_tooling/lost_connection_test.go` | [349](349-a-drivers-error-is-read-in-one-place.md) |
| `tests/conformance/developer_tooling/not_found_test.go` | [224](224-not-found-names-the-model-and-key.md) |
| `tests/conformance/developer_tooling/null_field_test.go` | [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `tests/conformance/developer_tooling/own_reads_test.go` | [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) |
| `tests/conformance/developer_tooling/safe_error_text_test.go` | [206](206-driver-error-text-is-value-free-by-default.md) |
| `tests/conformance/developer_tooling/sensitive_driver_test.go` | [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) |
| `tests/conformance/developer_tooling/sensitive_errors_test.go` | [297](297-errors-print-a-sensitive-value-as-redacted.md) |
| `tests/conformance/developer_tooling/sensitive_keys_test.go` | [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) |
| `tests/conformance/developer_tooling/statement_table_test.go` | [227](227-statements-name-their-table-for-spans-and-metrics.md) |
| `tests/conformance/developer_tooling/transaction_interceptor_test.go` | [226](226-transaction-controls-are-statements-to-interceptors.md) [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md) |
| `tests/conformance/developer_tooling/unknown_driver_test.go` | [349](349-a-drivers-error-is-read-in-one-place.md) |
| `tests/conformance/keys_and_identity/shared_key_child_test.go` | [341](341-a-save-goes-from-a-parent-to-what-it-holds.md) |
| `tests/conformance/keys_and_identity/shared_key_test.go` | [345](345-a-key-that-is-the-parents-is-not-generated.md) |
| `tests/conformance/keys_and_identity/unsigned_keys_test.go` | [138](138-a-uint64-column-on-postgresql-is-numeric.md) |
| `tests/conformance/keys_and_identity/zero_key_test.go` | [150](150-a-zero-key-nothing-fills-is-refused.md) [178](178-a-zero-key-names-a-generator-of-its-own-type.md) |
| `tests/conformance/lifecycle/bulk_validation_test.go` | [240](240-bulk-writes-validate-by-default.md) |
| `tests/conformance/lifecycle/embedded_hooks_test.go` | [361](361-hooks-of-several-embedded-structs-each-run.md) |
| `tests/conformance/lifecycle/hook_relations_test.go` | [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md) |
| `tests/conformance/lifecycle/hooks_test.go` | [154](154-the-ctx-carries-the-transaction.md) |
| `tests/conformance/lifecycle/relation_filters_test.go` | [243](243-a-filter-may-read-through-relations.md) |
| `tests/conformance/lifecycle/tenant_writes_test.go` | [208](208-writes-by-key-carry-the-models-filters.md) |
| `tests/conformance/loading/include_joined_test.go` | [163](163-includejoined-applies-the-relations-own-conditions.md) |
| `tests/conformance/loading/include_order_test.go` | [302](302-an-ordered-include-past-one-batch-reads-by-parents.md) |
| `tests/conformance/loading/include_parameters_test.go` | [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md) |
| `tests/conformance/loading/include_test.go` | [307](307-include-attaches-what-the-database-matched-by-collation.md) |
| `tests/conformance/migrations/dialect_support_test.go` | [194](194-migration-support-is-made-of-replaceable-parts.md) [195](195-migrations-run-on-every-database.md) [196](196-column-types-per-database.md) [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) [198](198-mysql-ddl-files-run-without-a-transaction.md) [199](199-sql-server-defaults-dependents-and-identity.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [276](276-what-reads-a-renamed-column-is-made-again.md) |
| `tests/conformance/migrations/functions_test.go` | [351](351-what-a-program-does-with-migrations-is-a-function.md) |
| `tests/conformance/migrations/rights_test.go` | [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md) |
| `tests/conformance/migrations/wipe_test.go` | [253](253-reset-drops-by-what-is-bound-to-what.md) |
| `tests/conformance/model_definition/base_configure_test.go` | [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md) |
| `tests/conformance/model_definition/base_filter_test.go` | [363](363-a-base-structs-filter-is-moved-to-the-models-table.md) |
| `tests/conformance/model_definition/embedded_test.go` | [185](185-an-unexported-embedded-struct-promotes-its-exported-fields.md) |
| `tests/conformance/model_definition/mixins_test.go` | [361](361-hooks-of-several-embedded-structs-each-run.md) |
| `tests/conformance/model_definition/plain_values_test.go` | [152](152-open-refuses-values-the-driver-cannot-take.md) |
| `tests/conformance/model_definition/refused_test.go` | [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md) |
| `tests/conformance/performance/chunk_test.go` | [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) |
| `tests/conformance/performance/cursor_value_test.go` | [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md) |
| `tests/conformance/performance/keyset_plan_test.go` | [275](275-a-cursor-bounds-its-first-column.md) |
| `tests/conformance/performance/keyset_test.go` | [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md) |
| `tests/conformance/performance/table_page_test.go` | [321](321-a-page-of-a-table-is-in-the-order-of-its-key.md) |
| `tests/conformance/querying/any_column_test.go` | [145](145-helpers-take-a-field-of-any-type.md) [160](160-sqlite-time-aggregates-read-text.md) |
| `tests/conformance/querying/case_values_test.go` | [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) |
| `tests/conformance/querying/cte_test.go` | [305](305-recursive-keeps-a-relations-own-conditions.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) |
| `tests/conformance/querying/dates_test.go` | [268](268-date-predicates-use-a-clock-with-matching-precision.md) [270](270-date-predicates-refuse-unix-integer-columns.md) [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) |
| `tests/conformance/querying/each_test.go` | [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) |
| `tests/conformance/querying/group_by_test.go` | [189](189-copies-of-a-grouped-expression-are-one-expression.md) |
| `tests/conformance/querying/having_decimal_test.go` | [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) |
| `tests/conformance/querying/integer_arithmetic_test.go` | [190](190-arithmetic-on-integers-stays-integer.md) |
| `tests/conformance/querying/length_test.go` | [288](288-length-counts-every-character.md) |
| `tests/conformance/querying/like_test.go` | [211](211-literal-matches-escape-with-their-own-character.md) |
| `tests/conformance/querying/locks_sqlite_test.go` | [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md) |
| `tests/conformance/querying/locks_test.go` | [356](356-a-row-lock-that-would-hold-nothing-is-refused.md) |
| `tests/conformance/querying/null_equality_test.go` | [146](146-ne-matches-null-as-go-does.md) |
| `tests/conformance/querying/order_by_test.go` | [165](165-sql-server-orders-only-where-it-counts.md) |
| `tests/conformance/querying/set_operations_test.go` | [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) |
| `tests/conformance/querying/table_arguments_test.go` | [355](355-a-method-of-table-compiles-where-it-is-called.md) |
| `tests/conformance/relations/has_picked_test.go` | [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) |
| `tests/conformance/relations/join_filters_test.go` | [203](203-wide-joins-filter-a-derived-table.md) |
| `tests/conformance/relations/join_terminals_test.go` | [169](169-a-join-and-a-projection-count-and-show-their-sql.md) |
| `tests/conformance/relations/link_filtered_test.go` | [272](272-relations-filter-the-join-model.md) |
| `tests/conformance/relations/many_to_many_model_test.go` | [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) [272](272-relations-filter-the-join-model.md) |
| `tests/conformance/relations/project_test.go` | [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) |
| `tests/conformance/relations/relation_condition_test.go` | [311](311-correlated-subqueries-follow-the-outer-alias.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [326](326-a-relation-condition-can-query-its-own-model.md) |
| `tests/conformance/testing/anttest_test.go` | [188](188-load-keeps-generated-keys-ahead.md) [213](213-anttest-fails-a-test-on-diagnostics.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) |
| `tests/conformance/transactions/all_or_nothing_test.go` | [334](334-a-transaction-can-be-all-or-nothing.md) |
| `tests/conformance/transactions/bound_context_test.go` | [154](154-the-ctx-carries-the-transaction.md) [155](155-a-bound-transaction-settles-what-its-contexts-did.md) |
| `tests/conformance/transactions/canceled_write_test.go` | [287](287-a-canceled-write-is-rolled-back-on-request.md) |
| `tests/conformance/transactions/close_test.go` | [241](241-a-name-says-what-it-lifts-runs-and-closes.md) |
| `tests/conformance/transactions/executor_test.go` | [255](255-useexecutor-joins-a-transaction-through-any-handle.md) |
| `tests/conformance/transactions/late_begin_test.go` | [347](347-with-pgxext-begin-goes-with-the-first-statement.md) |
| `tests/conformance/transactions/replicas_test.go` | [187](187-reads-that-serve-a-write-use-the-primary.md) |
| `tests/conformance/transactions/savepoints_test.go` | [310](310-a-panic-inside-a-savepoint-is-rolled-back.md) |
| `tests/conformance/transactions/tx_setting_test.go` | [336](336-a-transaction-carries-settings-from-the-context.md) |
| `tests/conformance/transactions/tx_test.go` | [2](002-tx-is-a-generic-method-on-context.md) [31](031-failed-saves.md) [106](106-begin-inside-a-transaction-opens-a-savepoint.md) |
| `tests/conformance/value_handling/enum_test.go` | [200](200-an-enum-is-cast-only-where-it-is-a-type.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) |
| `tests/conformance/value_handling/json_contains_test.go` | [218](218-json-conditions-work-on-every-database.md) |
| `tests/conformance/value_handling/json_query_test.go` | [217](217-a-probe-reaches-inside-a-json-column.md) [218](218-json-conditions-work-on-every-database.md) |
| `tests/conformance/value_handling/json_test.go` | [42](042-converters-are-scanner-and-valuer.md) [95](095-in-means-eq-and-other-value-rules.md) [109](109-numbers-inside-an-interface-read-as-json-number.md) [151](151-deletedat-is-a-time-or-null-in-json.md) |
| `tests/conformance/value_handling/local_days_test.go` | [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) |
| `tests/conformance/value_handling/local_times_test.go` | [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) |
| `tests/conformance/value_handling/netip_test.go` | [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md) |
| `tests/conformance/value_handling/postgres_parameters_test.go` | [323](323-postgres-parameters-without-a-description.md) |
| `tests/conformance/value_handling/round_trip_test.go` | [317](317-a-value-fits-the-column-ant-made-for-it.md) |
| `tests/conformance/value_handling/stored_bytes_test.go` | [239](239-a-value-binds-as-what-its-column-holds.md) |
| `tests/conformance/value_handling/times_test.go` | [216](216-unix-milliseconds.md) [235](235-sqlite-stores-what-its-own-functions-read.md) [260](260-mysql-stores-the-zero-time-as-the-first-of-january-of-year-one.md) |
| `tests/conformance/writing/batch_keys_test.go` | [306](306-mysql-batches-rows-with-generated-keys.md) |
| `tests/conformance/writing/failed_statement_test.go` | [252](252-a-write-and-its-read-back-are-one-transaction.md) |
| `tests/conformance/writing/insert_from_conflict_test.go` | [170](170-insertfrom-takes-a-conflict-clause.md) |
| `tests/conformance/writing/insert_from_stamps_test.go` | [193](193-insertfrom-fills-maintained-columns.md) |
| `tests/conformance/writing/insert_many_readback_test.go` | [186](186-insertmany-reads-back-what-the-database-fills.md) |
| `tests/conformance/writing/merge_test.go` | [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) [254](254-merge-has-the-guards-of-other-bulk-writes.md) [337](337-one-merge-action-picks-by-case.md) |
| `tests/conformance/writing/one_statement_test.go` | [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md) [348](348-only-postgresql-writes-many-rows-with-no-transaction.md) |
| `tests/conformance/writing/readback_test.go` | [122](122-what-the-database-fills-is-read-back-by-key.md) |
| `tests/conformance/writing/rows_as_they_were_test.go` | [333](333-a-write-reads-the-rows-as-they-were.md) |
| `tests/conformance/writing/update_whole_test.go` | [322](322-update-on-a-table-writes-a-whole-entity.md) |
| `tests/conformance/writing/upsert_discriminator_test.go` | [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [208](208-writes-by-key-carry-the-models-filters.md) |
| `tests/conformance/writing/upsert_filter_test.go` | [291](291-an-upserts-conditions-are-read-before-its-update.md) |
| `tests/conformance/writing/upsert_partial_index_test.go` | [124](124-a-conflict-target-repeats-a-partial-indexs-predicate.md) |
| `tests/conformance/writing/upsert_test.go` | [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) [271](271-upsert-reads-an-insert-back-by-its-primary-key.md) |
| `tests/docs/agents_test.go` | [71](071-dependencies-stay-out-of-the-root-package.md) |
| `tests/drivers/drivers_test.go` | [349](349-a-drivers-error-is-read-in-one-place.md) |
| `tests/features/README.md` | [26](026-feature-examples-run-on-postgresql-only.md) |
| `tests/features/change_tracking/batched_updates_test.go` | [265](265-changed-rows-of-one-model-share-an-update.md) |
| `tests/features/change_tracking/batched_updates_trigger_test.go` | [265](265-changed-rows-of-one-model-share-an-update.md) [334](334-a-transaction-can-be-all-or-nothing.md) |
| `tests/features/change_tracking/concurrent_use_test.go` | [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [120](120-the-root-does-not-track-and-a-session-does.md) [226](226-transaction-controls-are-statements-to-interceptors.md) |
| `tests/features/change_tracking/graph_test.go` | [30](030-tracking-follows-keys-not-addresses.md) |
| `tests/features/change_tracking/graph_tracking_test.go` | [32](032-navigation-and-foreign-key-changes.md) [93](093-tracking-follows-what-a-save-wrote.md) |
| `tests/features/change_tracking/identity_test.go` | [6](006-return-shapes-and-tracking.md) [27](027-all-returns-t.md) [28](028-identity-and-relation-slices.md) |
| `tests/features/change_tracking/probes_test.go` | [92](092-tracked-values-compare-as-stored.md) [93](093-tracking-follows-what-a-save-wrote.md) [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [111](111-a-replaced-entity-keeps-what-the-body-could-not-give.md) [342](342-a-new-key-beats-an-emptied-pointer.md) |
| `tests/features/change_tracking/relations_test.go` | [28](028-identity-and-relation-slices.md) [30](030-tracking-follows-keys-not-addresses.md) [32](032-navigation-and-foreign-key-changes.md) [80](080-every-write-moves-the-version-on.md) [93](093-tracking-follows-what-a-save-wrote.md) [111](111-a-replaced-entity-keeps-what-the-body-could-not-give.md) |
| `tests/features/change_tracking/remove_element_test.go` | [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) |
| `tests/features/change_tracking/save_changes_test.go` | [31](031-failed-saves.md) [63](063-savechanges-batches-inserts.md) |
| `tests/features/change_tracking/sessions_test.go` | [29](029-sessions.md) [61](061-sessions-take-options.md) [120](120-the-root-does-not-track-and-a-session-does.md) |
| `tests/features/change_tracking/states_test.go` | [93](093-tracking-follows-what-a-save-wrote.md) [96](096-a-forced-update-stamps-updatedat.md) |
| `tests/features/developer_tooling/diagnostics_test.go` | [69](069-errors-carry-their-sql.md) [70](070-dryrun-really-runs.md) [212](212-n-plus-one-warns-by-default-and-counts-reads.md) [213](213-anttest-fails-a-test-on-diagnostics.md) [226](226-transaction-controls-are-statements-to-interceptors.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) |
| `tests/features/developer_tooling/ensure_created_bypass_test.go` | [207](207-outcome-reported-when-rows-finish.md) |
| `tests/features/developer_tooling/ensure_created_tx_test.go` | [207](207-outcome-reported-when-rows-finish.md) |
| `tests/features/developer_tooling/error_outcome_reach_test.go` | [207](207-outcome-reported-when-rows-finish.md) |
| `tests/features/developer_tooling/error_text_test.go` | [206](206-driver-error-text-is-value-free-by-default.md) [231](231-probe-errors-name-the-call-and-the-fix.md) |
| `tests/features/developer_tooling/errors_test.go` | [45](045-errors-are-classified-not-wrapped.md) [69](069-errors-carry-their-sql.md) [180](180-one-kind-tells-a-handler-what-an-error-is.md) |
| `tests/features/developer_tooling/interceptor_test.go` | [46](046-interceptors.md) [226](226-transaction-controls-are-statements-to-interceptors.md) |
| `tests/features/developer_tooling/late_rows_error_test.go` | [207](207-outcome-reported-when-rows-finish.md) |
| `tests/features/developer_tooling/lazy_methods_test.go` | [355](355-a-method-of-table-compiles-where-it-is-called.md) |
| `tests/features/developer_tooling/logging_test.go` | [46](046-interceptors.md) [300](300-development-logs-show-one-line-of-sql.md) |
| `tests/features/developer_tooling/mysql_error_kind_test.go` | [180](180-one-kind-tells-a-handler-what-an-error-is.md) [209](209-mysql-data-errors-and-lock-wait-timeouts.md) |
| `tests/features/developer_tooling/sensitive_test.go` | [68](068-sensitive-values-are-wrapped-when-bound.md) [146](146-ne-matches-null-as-go-does.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) |
| `tests/features/developer_tooling/sqlserver_error_kind_test.go` | [180](180-one-kind-tells-a-handler-what-an-error-is.md) |
| `tests/features/developer_tooling/unknown_driver_test.go` | [352](352-the-migrate-commands-take-a-pool.md) |
| `tests/features/fixture/fixture.go` | [26](026-feature-examples-run-on-postgresql-only.md) |
| `tests/features/keys_and_identity/base_key_test.go` | [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md) |
| `tests/features/keys_and_identity/generated_key_test.go` | [19](019-a-zero-generated-key-means-assign-one.md) |
| `tests/features/keys_and_identity/shared_key_test.go` | [345](345-a-key-that-is-the-parents-is-not-generated.md) |
| `tests/features/keys_and_identity/string_uuid_keys_test.go` | [150](150-a-zero-key-nothing-fills-is-refused.md) |
| `tests/features/keys_and_identity/uuidv7_key_test.go` | [168](168-ids-uuidv7-makes-a-uuid-of-any-16-byte-type.md) |
| `tests/features/lifecycle/check_test.go` | [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) |
| `tests/features/lifecycle/concurrency_test.go` | [110](110-a-version-the-application-sets-is-the-one-checked.md) |
| `tests/features/lifecycle/filters_test.go` | [39](039-global-filters-are-lazy.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md) |
| `tests/features/lifecycle/hooks_test.go` | [47](047-hooks-run-inside-the-write.md) [123](123-an-after-hooks-edit-is-a-change-to-save.md) |
| `tests/features/lifecycle/local_times_test.go` | [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) |
| `tests/features/lifecycle/row_level_security_test.go` | [336](336-a-transaction-carries-settings-from-the-context.md) |
| `tests/features/lifecycle/soft_delete_test.go` | [40](040-soft-deletes-are-a-filter.md) |
| `tests/features/lifecycle/timestamps_test.go` | [41](041-automatic-timestamps.md) [90](090-merge-keeps-what-other-writes-keep.md) [96](096-a-forced-update-stamps-updatedat.md) [111](111-a-replaced-entity-keeps-what-the-body-could-not-give.md) |
| `tests/features/lifecycle/upsert_version_test.go` | [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [103](103-an-upserts-update-stamps-updatedat.md) |
| `tests/features/lifecycle/utc_test.go` | [41](041-automatic-timestamps.md) [76](076-one-clock-for-times-without-a-zone.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [160](160-sqlite-time-aggregates-read-text.md) |
| `tests/features/lifecycle/validate_test.go` | [47](047-hooks-run-inside-the-write.md) [157](157-insert-validation-leaves-zero-default-fields-to-the-database.md) [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [240](240-bulk-writes-validate-by-default.md) [282](282-validate-checks-an-entity-before-any-write.md) |
| `tests/features/loading/include_keys_test.go` | [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) |
| `tests/features/loading/include_test.go` | [33](033-include-shape-functions.md) |
| `tests/features/loading/shaped_include_test.go` | [33](033-include-shape-functions.md) |
| `tests/features/migrations` | [117](117-the-migrate-program-takes-the-applications-options.md) |
| `tests/features/migrations/adopt_test.go` | [57](057-drift-compares-what-the-server-stored.md) [59](059-adopting-an-existing-database.md) [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [128](128-adopt-leaves-out-roles.md) [236](236-adopt-leaves-out-what-drops-tables.md) [261](261-up-refuses-tables-it-has-no-record-of.md) [308](308-up-follows-search-path-and-failed-run-advice.md) [351](351-what-a-program-does-with-migrations-is-a-function.md) |
| `tests/features/migrations/connect_test.go` | [352](352-the-migrate-commands-take-a-pool.md) |
| `tests/features/migrations/diff_test.go` | [11](011-migration-model.md) [114](114-an-identity-columns-default-is-not-ants-to-change.md) [172](172-an-enum-value-renames-in-place.md) |
| `tests/features/migrations/drift_test.go` | [57](057-drift-compares-what-the-server-stored.md) [73](073-drift-compares-what-models-declare.md) [114](114-an-identity-columns-default-is-not-ants-to-change.md) [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [173](173-drift-names-the-types-the-models-use-and-do-not-create.md) [174](174-drift-checks-the-views-that-view-models-read.md) [177](177-drift-names-what-it-compared.md) [351](351-what-a-program-does-with-migrations-is-a-function.md) |
| `tests/features/migrations/enum_array_test.go` | [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) |
| `tests/features/migrations/enum_rebuild_test.go` | [248](248-an-enum-that-loses-a-value-is-made-again.md) |
| `tests/features/migrations/enum_recast_test.go` | [312](312-a-type-change-rebuilds-what-compares-the-column.md) |
| `tests/features/migrations/folders_test.go` | [309](309-migrations-in-folders-run-in-place.md) |
| `tests/features/migrations/generated_test.go` | [78](078-a-replaced-column-takes-its-dependents-along-and-they.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) |
| `tests/features/migrations/key_to_uuid_test.go` | [330](330-numbers-become-uuids-by-their-value.md) |
| `tests/features/migrations/lock_timeout_test.go` | [246](246-migrations-say-what-they-lock-and-do-not-queue.md) |
| `tests/features/migrations/modeling_test.go` | [51](051-modeling-added-for-migrations.md) [72](072-partitions-are-not-migrations.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [130](130-partitioning-is-part-of-the-table.md) [132](132-default-names-are-valid-and-distinct.md) [161](161-a-month-is-read-from-its-bounds.md) |
| `tests/features/migrations/models_test.go` | [51](051-modeling-added-for-migrations.md) |
| `tests/features/migrations/move_data_test.go` | [329](329-dropped-tables-and-columns-go-after-the-new-ones.md) |
| `tests/features/migrations/mysql_spelling_test.go` | [249](249-mysql-expressions-are-read-back-from-the-server.md) |
| `tests/features/migrations/mysql_test.go` | [195](195-migrations-run-on-every-database.md) [198](198-mysql-ddl-files-run-without-a-transaction.md) [250](250-mysql-numbers-a-column-only-while-it-has-a-key.md) [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md) [276](276-what-reads-a-renamed-column-is-made-again.md) |
| `tests/features/migrations/native_types_test.go` | [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md) [196](196-column-types-per-database.md) [317](317-a-value-fits-the-column-ant-made-for-it.md) |
| `tests/features/migrations/null_to_required_test.go` | [244](244-a-column-that-becomes-required-fills-null.md) |
| `tests/features/migrations/options_test.go` | [228](228-naming-callbacks-receive-the-default-name.md) |
| `tests/features/migrations/parts_test.go` | [194](194-migration-support-is-made-of-replaceable-parts.md) |
| `tests/features/migrations/relations_test.go` | [54](054-foreign-keys.md) [131](131-a-foreign-key-column-follows-its-target.md) [174](174-drift-checks-the-views-that-view-models-read.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [238](238-sql-server-refuses-a-self-reference-that-cascades.md) |
| `tests/features/migrations/rename_target_test.go` | [55](055-renames.md) [82](082-a-rename-must-land-on-a-name-the-models-have.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) |
| `tests/features/migrations/repeatable_test.go` | [11](011-migration-model.md) [116](116-code-files-rerun-after-versioned-migrations.md) [247](247-history-times-keep-the-order-migrations-ran-in.md) |
| `tests/features/migrations/reset_test.go` | [126](126-a-migration-runs-as-it-says-or-not-at-all.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) |
| `tests/features/migrations/script_test.go` | [144](144-script-stops-before-a-go-migration.md) [174](174-drift-checks-the-views-that-view-models-read.md) |
| `tests/features/migrations/sequence_drift_test.go` | [158](158-drift-compares-two-explicit-serial-defaults.md) |
| `tests/features/migrations/setup_test.go` | [195](195-migrations-run-on-every-database.md) |
| `tests/features/migrations/source_test.go` | [11](011-migration-model.md) [60](060-one-program-two-jobs.md) [113](113-a-missing-versions-folder-is-an-error.md) [177](177-drift-names-what-it-compared.md) [309](309-migrations-in-folders-run-in-place.md) |
| `tests/features/migrations/split_test.go` | [245](245-changes-that-refuse-a-transaction-get-their-own-file.md) |
| `tests/features/migrations/sqlite_retype_test.go` | [295](295-a-rebuild-on-sqlite-stops-at-a-value-its-new-type-cannot-hold.md) |
| `tests/features/migrations/sqlite_test.go` | [195](195-migrations-run-on-every-database.md) [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) [201](201-diff-writes-no-file-when-there-is-nothing-to-run.md) |
| `tests/features/migrations/sqlserver_test.go` | [195](195-migrations-run-on-every-database.md) [199](199-sql-server-defaults-dependents-and-identity.md) [237](237-go-lines-run-as-sql-servers-tools-run-them.md) [251](251-a-migration-file-runs-one-statement-at-a-time.md) |
| `tests/features/migrations/squash_test.go` | [58](058-squashing-needs-no-coordination.md) |
| `tests/features/migrations/target_test.go` | [184](184-the-migrate-commands-name-their-database.md) |
| `tests/features/migrations/team_test.go` | [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [281](281-a-history-of-another-program-is-not-repaired.md) |
| `tests/features/migrations/uint64_test.go` | [138](138-a-uint64-column-on-postgresql-is-numeric.md) |
| `tests/features/migrations/unique_key_test.go` | [340](340-a-unique-column-can-be-the-key.md) |
| `tests/features/migrations/unique_not_null_test.go` | [183](183-unique-not-null-column-defers-not-null-until-filled.md) |
| `tests/features/migrations/up_test.go` | [11](011-migration-model.md) [50](050-three-layers-for-migrations.md) [56](056-failure.md) [115](115-a-file-outside-a-transaction-is-recorded-before-it-runs.md) [126](126-a-migration-runs-as-it-says-or-not-at-all.md) [129](129-status-check-fails-a-deploy-gate.md) [133](133-a-concurrent-build-clears-its-leftover.md) [162](162-a-failed-migration-names-its-statement.md) [308](308-up-follows-search-path-and-failed-run-advice.md) |
| `tests/features/migrations/uuid_recast_test.go` | [312](312-a-type-change-rebuilds-what-compares-the-column.md) |
| `tests/features/model_definition/configure_test.go` | [21](021-configuration-runs-when-a-context-opens.md) [66](066-several-models-can-share-a-table.md) |
| `tests/features/model_definition/conflicting_tags_test.go` | [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) |
| `tests/features/model_definition/custom_types_test.go` | [42](042-converters-are-scanner-and-valuer.md) |
| `tests/features/model_definition/embedded_test.go` | [87](087-an-embedded-field-must-be-a-struct-value.md) |
| `tests/features/model_definition/field_roles_test.go` | [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) |
| `tests/features/model_definition/habits_test.go` | [316](316-open-refuses-models-written-for-another-tool.md) |
| `tests/features/model_definition/hook_signature_test.go` | [274](274-a-hook-with-another-signature-is-refused.md) [361](361-hooks-of-several-embedded-structs-each-run.md) |
| `tests/features/model_definition/inheritance_test.go` | [66](066-several-models-can-share-a-table.md) [67](067-naming-and-conventions-are-global.md) [117](117-the-migrate-program-takes-the-applications-options.md) [228](228-naming-callbacks-receive-the-default-name.md) |
| `tests/features/model_definition/json_keys_test.go` | [176](176-ants-structs-have-camelcase-json-keys.md) |
| `tests/features/model_definition/nullable_test.go` | [51](051-modeling-added-for-migrations.md) |
| `tests/features/model_definition/refused_test.go` | [125](125-open-refuses-a-model-it-would-misread.md) [132](132-default-names-are-valid-and-distinct.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md) |
| `tests/features/model_definition/table_groups_test.go` | [66](066-several-models-can-share-a-table.md) |
| `tests/features/model_definition/table_name_test.go` | [223](223-default-names-follow-go-initialisms-and-generic-models-drop-package-paths.md) |
| `tests/features/performance/chunk_test.go` | [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) [143](143-paging-arguments-out-of-range-are-errpaging.md) |
| `tests/features/performance/paging_test.go` | [143](143-paging-arguments-out-of-range-are-errpaging.md) [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md) [320](320-a-cursor-names-the-ordering-it-is-from.md) [321](321-a-page-of-a-table-is-in-the-order-of-its-key.md) [335](335-the-last-page-tells-the-total.md) |
| `tests/features/querying/aggregates_test.go` | [241](241-a-name-says-what-it-lifts-runs-and-closes.md) |
| `tests/features/querying/all_test.go` | [27](027-all-returns-t.md) |
| `tests/features/querying/any_column_test.go` | [145](145-helpers-take-a-field-of-any-type.md) |
| `tests/features/querying/cte_test.go` | [36](036-derived-tables-keep-the-models-name.md) |
| `tests/features/querying/derived_joins_test.go` | [36](036-derived-tables-keep-the-models-name.md) |
| `tests/features/querying/each_test.go` | [6](006-return-shapes-and-tracking.md) [27](027-all-returns-t.md) |
| `tests/features/querying/eq_col_test.go` | [18](018-wrong-model-detection.md) |
| `tests/features/querying/eq_test.go` | [7](007-eq-with-a-nil-pointer.md) |
| `tests/features/querying/expressions_test.go` | [35](035-typed-expressions.md) |
| `tests/features/querying/find_test.go` | [3](003-find-takes-a-generic-key.md) |
| `tests/features/querying/in_test.go` | [95](095-in-means-eq-and-other-value-rules.md) |
| `tests/features/querying/is_null_test.go` | [7](007-eq-with-a-nil-pointer.md) [95](095-in-means-eq-and-other-value-rules.md) |
| `tests/features/querying/like_test.go` | [211](211-literal-matches-escape-with-their-own-character.md) |
| `tests/features/querying/limit_offset_test.go` | [143](143-paging-arguments-out-of-range-are-errpaging.md) |
| `tests/features/querying/locks_test.go` | [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) |
| `tests/features/querying/ne_test.go` | [7](007-eq-with-a-nil-pointer.md) |
| `tests/features/querying/not_in_test.go` | [95](095-in-means-eq-and-other-value-rules.md) |
| `tests/features/querying/nullable_columns_test.go` | [353](353-a-required-column-is-read-as-a-nullable-one.md) |
| `tests/features/querying/order_by_test.go` | [18](018-wrong-model-detection.md) [20](020-queries-are-immutable.md) |
| `tests/features/querying/query_reuse_test.go` | [20](020-queries-are-immutable.md) |
| `tests/features/querying/raw_arguments_test.go` | [24](024-raw-sql-arguments.md) |
| `tests/features/querying/raw_test.go` | [24](024-raw-sql-arguments.md) |
| `tests/features/querying/set_operations_test.go` | [36](036-derived-tables-keep-the-models-name.md) |
| `tests/features/querying/subquery_test.go` | [37](037-references-to-outer-queries.md) |
| `tests/features/relations/advanced_test.go` | [64](064-through-relations-are-read-only-pivots.md) [65](065-scoped-relations-use-the-same-filter-path.md) [156](156-scoped-relation-saves-apply-target-eq-values.md) |
| `tests/features/relations/ambiguous_test.go` | [65](065-scoped-relations-use-the-same-filter-path.md) |
| `tests/features/relations/configuration_test.go` | [125](125-open-refuses-a-model-it-would-misread.md) [269](269-relations-refuse-plain-integer-to-text-keys.md) |
| `tests/features/relations/join_test.go` | [5](005-select-closures-run-client-side.md) [169](169-a-join-and-a-projection-count-and-show-their-sql.md) |
| `tests/features/relations/many_to_many_model_test.go` | [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md) |
| `tests/features/relations/many_to_many_test.go` | [44](044-many-to-many.md) |
| `tests/features/relations/project_test.go` | [5](005-select-closures-run-client-side.md) [35](035-typed-expressions.md) [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) |
| `tests/features/relations/self_reference_test.go` | [34](034-self-joins.md) |
| `tests/features/testing/anttest_test.go` | [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) [213](213-anttest-fails-a-test-on-diagnostics.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md) |
| `tests/features/transactions` | [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) |
| `tests/features/transactions/all_or_nothing_test.go` | [334](334-a-transaction-can-be-all-or-nothing.md) |
| `tests/features/transactions/external_test.go` | [255](255-useexecutor-joins-a-transaction-through-any-handle.md) |
| `tests/features/transactions/replicas_test.go` | [48](048-replicas.md) [61](061-sessions-take-options.md) |
| `tests/features/transactions/retry_policy_test.go` | [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) |
| `tests/features/transactions/retry_test.go` | [31](031-failed-saves.md) [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [233](233-a-retry-puts-back-what-was-tracked-before.md) |
| `tests/features/transactions/rollback_on_cancel_test.go` | [287](287-a-canceled-write-is-rolled-back-on-request.md) |
| `tests/features/transactions/rollback_test.go` | [343](343-a-goroutine-that-ends-rolls-back.md) |
| `tests/features/transactions/stale_statement_test.go` | [280](280-a-statement-a-migration-made-stale-runs-again.md) |
| `tests/features/transactions/tx_test.go` | [2](002-tx-is-a-generic-method-on-context.md) [106](106-begin-inside-a-transaction-opens-a-savepoint.md) |
| `tests/features/value_handling/encrypted_lookup_test.go` | [338](338-an-encrypted-column-is-looked-up-by-equal-ciphertext.md) |
| `tests/features/value_handling/json_query_test.go` | [217](217-a-probe-reaches-inside-a-json-column.md) [218](218-json-conditions-work-on-every-database.md) |
| `tests/features/value_handling/json_test.go` | [42](042-converters-are-scanner-and-valuer.md) [109](109-numbers-inside-an-interface-read-as-json-number.md) |
| `tests/features/value_handling/native_types_test.go` | [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md) |
| `tests/features/value_handling/postgres_test.go` | [43](043-database-specific-helpers.md) [137](137-stored-tsvector-columns-have-a-separate-match-helper.md) |
| `tests/features/value_handling/probes` | [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) |
| `tests/features/value_handling/probes/rows/probes_test.go` | [25](025-scanning.md) [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) |
| `tests/features/value_handling/uint64_test.go` | [138](138-a-uint64-column-on-postgresql-is-numeric.md) |
| `tests/features/writing` | [80](080-every-write-moves-the-version-on.md) |
| `tests/features/writing/bulk_changes_test.go` | [23](023-guarding-bulk-writes.md) [38](038-bulk-writes.md) [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) |
| `tests/features/writing/bulk_test.go` | [22](022-inserts-run-one-statement-per-row.md) [63](063-savechanges-batches-inserts.md) [170](170-insertfrom-takes-a-conflict-clause.md) [193](193-insertfrom-fills-maintained-columns.md) |
| `tests/features/writing/case_times_test.go` | [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) |
| `tests/features/writing/insert_test.go` | [22](022-inserts-run-one-statement-per-row.md) |
| `tests/features/writing/merge_test.go` | [71](071-dependencies-stay-out-of-the-root-package.md) [89](089-one-column-one-value.md) [90](090-merge-keeps-what-other-writes-keep.md) |
| `tests/features/writing/no_condition_guard_test.go` | [23](023-guarding-bulk-writes.md) [38](038-bulk-writes.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md) |
| `tests/features/writing/update_entity_test.go` | [322](322-update-on-a-table-writes-a-whole-entity.md) |
| `tests/features/writing/update_many_shared_test.go` | [265](265-changed-rows-of-one-model-share-an-update.md) |
| `tests/features/writing/update_test.go` | [89](089-one-column-one-value.md) [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) |
| `tests/features/writing/upsert_test.go` | [47](047-hooks-run-inside-the-write.md) [75](075-generated-values-without-returning.md) [89](089-one-column-one-value.md) [103](103-an-upserts-update-stamps-updatedat.md) |
| `tests/matrix` | [86](086-combinations-are-tested-against-an-oracle.md) |
| `tests/matrix/dims_test.go` | [146](146-ne-matches-null-as-go-does.md) |
| `tests/matrix/matrix_test.go` | [38](038-bulk-writes.md) [49](049-postgresql-first.md) [74](074-dialects-state-their-differences.md) [75](075-generated-values-without-returning.md) [86](086-combinations-are-tested-against-an-oracle.md) |
| `tests/matrix/sql_test.go` | [86](086-combinations-are-tested-against-an-oracle.md) |
| `tests/matrix/testdata/sqlserver.sql` | [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) |
| `tests/property/graph_test.go` | [341](341-a-save-goes-from-a-parent-to-what-it-holds.md) |
| `tests/property/query_checks_test.go` | [335](335-the-last-page-tells-the-total.md) |
| `tests/property/query_test.go` | [333](333-a-write-reads-the-rows-as-they-were.md) |
| `tests/property/regressions_test.go` | [93](093-tracking-follows-what-a-save-wrote.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) [332](332-an-address-means-the-row-it-holds.md) |
| `tests/property/tracker_test.go` | [93](093-tracking-follows-what-a-save-wrote.md) [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) |
| `tests/property/write_test.go` | [337](337-one-merge-action-picks-by-case.md) |
| `tooling_dev_logger.go` | [300](300-development-logs-show-one-line-of-sql.md) |
| `tooling_dev_logger_internal_test.go` | [300](300-development-logs-show-one-line-of-sql.md) |
| `tooling_diagnostics.go` | [70](070-dryrun-really-runs.md) [212](212-n-plus-one-warns-by-default-and-counts-reads.md) [213](213-anttest-fails-a-test-on-diagnostics.md) [226](226-transaction-controls-are-statements-to-interceptors.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) |
| `tooling_intercept.go` | [46](046-interceptors.md) [206](206-driver-error-text-is-value-free-by-default.md) [207](207-outcome-reported-when-rows-finish.md) [226](226-transaction-controls-are-statements-to-interceptors.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [300](300-development-logs-show-one-line-of-sql.md) |
| `tooling_intercept_internal_test.go` | [206](206-driver-error-text-is-value-free-by-default.md) |
| `tooling_sensitive.go` | [68](068-sensitive-values-are-wrapped-when-bound.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [297](297-errors-print-a-sensitive-value-as-redacted.md) |
| `tools/antfmt/format.go` | [77](077-layout-is-enforced-by-tools.md) |
| `tools/antfmt/format_test.go` | [77](077-layout-is-enforced-by-tools.md) |
| `tools/antfmt/main.go` | [77](077-layout-is-enforced-by-tools.md) |
| `tools/antnew/add.go` | [298](298-antnew-writes-a-project-and-pins-no-versions.md) |
| `tools/antnew/console_other.go` | [315](315-antnew-projects-are-laid-out-by-layer.md) |
| `tools/antnew/console_windows.go` | [315](315-antnew-projects-are-laid-out-by-layer.md) |
| `tools/antnew/main.go` | [298](298-antnew-writes-a-project-and-pins-no-versions.md) |
| `tools/antnew/main_test.go` | [298](298-antnew-writes-a-project-and-pins-no-versions.md) [315](315-antnew-projects-are-laid-out-by-layer.md) |
| `tools/antnew/project.go` | [298](298-antnew-writes-a-project-and-pins-no-versions.md) [315](315-antnew-projects-are-laid-out-by-layer.md) |
| `tools/antnew/prompt.go` | [315](315-antnew-projects-are-laid-out-by-layer.md) |
| `tools/antnew/prompt_test.go` | [315](315-antnew-projects-are-laid-out-by-layer.md) |
| `tools/antvet` | [71](071-dependencies-stay-out-of-the-root-package.md) |
| `tools/antvet/action.yml` | [215](215-antvet-reaches-golangci-lint-the-editor-and-ci-as-one-analyzer.md) |
| `tools/antvet/analyzer` | [4](004-conditions-are-not-tied-to-a-model.md) |
| `tools/antvet/analyzer/analyzer.go` | [83](083-antvet-judges-only-what-it-can-see.md) [175](175-antvet-follows-a-query-built-up-in-a-variable.md) [221](221-antvet-checks-raw-select-columns-against-the-models.md) [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md) [234](234-antvet-does-not-read-raw-sql.md) [358](358-antvet-judges-the-columns-a-write-names.md) |
| `tools/antvet/analyzer/analyzer_test.go` | [4](004-conditions-are-not-tied-to-a-model.md) [83](083-antvet-judges-only-what-it-can-see.md) [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md) [339](339-a-rename-is-rewritten-by-a-tool.md) |
| `tools/antvet/analyzer/renames.go` | [339](339-a-rename-is-rewritten-by-a-tool.md) |
| `tools/antvet/analyzer/sessions.go` | [153](153-changes-saved-through-another-context-are-reported-by-antvet.md) |
| `tools/antvet/analyzer/testdata` | [83](083-antvet-judges-only-what-it-can-see.md) |
| `tools/antvet/analyzer/testdata/src/example/sessions.go` | [153](153-changes-saved-through-another-context-are-reported-by-antvet.md) |
| `tools/antvet/analyzer/testdata/src/example/variables.go` | [175](175-antvet-follows-a-query-built-up-in-a-variable.md) |
| `tools/antvet/analyzer/testdata/src/example/writes.go` | [358](358-antvet-judges-the-columns-a-write-names.md) |
| `tools/antvet/cmd` | [83](083-antvet-judges-only-what-it-can-see.md) |
| `tools/antvet/gotest/gotest.go` | [290](290-go-test-can-run-antvet-from-a-go-vet-file.md) |
| `tools/antvet/gotest/gotest_test.go` | [290](290-go-test-can-run-antvet-from-a-go-vet-file.md) |
| `tools/antvet/plugin/plugin.go` | [215](215-antvet-reaches-golangci-lint-the-editor-and-ci-as-one-analyzer.md) |
| `tools/antvet/plugin/plugin_test.go` | [215](215-antvet-reaches-golangci-lint-the-editor-and-ci-as-one-analyzer.md) |
| `tools/antvet/plugin/testdata` | [215](215-antvet-reaches-golangci-lint-the-editor-and-ci-as-one-analyzer.md) |
| `tools/compare` | [71](071-dependencies-stay-out-of-the-root-package.md) |
| `track_entry.go` | [28](028-identity-and-relation-slices.md) [30](030-tracking-follows-keys-not-addresses.md) [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [93](093-tracking-follows-what-a-save-wrote.md) [96](096-a-forced-update-stamps-updatedat.md) [110](110-a-version-the-application-sets-is-the-one-checked.md) [120](120-the-root-does-not-track-and-a-session-does.md) [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) |
| `track_graph.go` | [93](093-tracking-follows-what-a-save-wrote.md) [120](120-the-root-does-not-track-and-a-session-does.md) [341](341-a-save-goes-from-a-parent-to-what-it-holds.md) |
| `track_hooked.go` | [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md) |
| `track_unit.go` | [19](019-a-zero-generated-key-means-assign-one.md) [22](022-inserts-run-one-statement-per-row.md) [28](028-identity-and-relation-slices.md) [30](030-tracking-follows-keys-not-addresses.md) [31](031-failed-saves.md) [32](032-navigation-and-foreign-key-changes.md) [41](041-automatic-timestamps.md) [47](047-hooks-run-inside-the-write.md) [63](063-savechanges-batches-inserts.md) [75](075-generated-values-without-returning.md) [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [93](093-tracking-follows-what-a-save-wrote.md) [96](096-a-forced-update-stamps-updatedat.md) [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [110](110-a-version-the-application-sets-is-the-one-checked.md) [111](111-a-replaced-entity-keeps-what-the-body-could-not-give.md) [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) [120](120-the-root-does-not-track-and-a-session-does.md) [122](122-what-the-database-fills-is-read-back-by-key.md) [123](123-an-after-hooks-edit-is-a-change-to-save.md) [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [149](149-a-has-one-pointer-is-the-truth-about-its-row.md) [150](150-a-zero-key-nothing-fills-is-refused.md) [154](154-the-ctx-carries-the-transaction.md) [155](155-a-bound-transaction-settles-what-its-contexts-did.md) [156](156-scoped-relation-saves-apply-target-eq-values.md) [178](178-a-zero-key-names-a-generator-of-its-own-type.md) [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) [208](208-writes-by-key-carry-the-models-filters.md) [216](216-unix-milliseconds.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) [252](252-a-write-and-its-read-back-are-one-transaction.md) [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) [265](265-changed-rows-of-one-model-share-an-update.md) [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) [272](272-relations-filter-the-join-model.md) [273](273-a-save-refuses-to-lose-a-childs-values.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) [287](287-a-canceled-write-is-rolled-back-on-request.md) [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [297](297-errors-print-a-sensitive-value-as-redacted.md) [306](306-mysql-batches-rows-with-generated-keys.md) [310](310-a-panic-inside-a-savepoint-is-rolled-back.md) [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md) [322](322-update-on-a-table-writes-a-whole-entity.md) [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md) [328](328-an-element-given-to-add-is-not-inserted-twice.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) [334](334-a-transaction-can-be-all-or-nothing.md) [341](341-a-save-goes-from-a-parent-to-what-it-holds.md) [342](342-a-new-key-beats-an-emptied-pointer.md) [343](343-a-goroutine-that-ends-rolls-back.md) [345](345-a-key-that-is-the-parents-is-not-generated.md) [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md) [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md) [364](364-a-touch-moves-the-parents-version.md) |
| `tx.go` | [2](002-tx-is-a-generic-method-on-context.md) [31](031-failed-saves.md) [47](047-hooks-run-inside-the-write.md) [48](048-replicas.md) [61](061-sessions-take-options.md) [70](070-dryrun-really-runs.md) [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [106](106-begin-inside-a-transaction-opens-a-savepoint.md) [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [154](154-the-ctx-carries-the-transaction.md) [155](155-a-bound-transaction-settles-what-its-contexts-did.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [207](207-outcome-reported-when-rows-finish.md) [226](226-transaction-controls-are-statements-to-interceptors.md) [233](233-a-retry-puts-back-what-was-tracked-before.md) [255](255-useexecutor-joins-a-transaction-through-any-handle.md) [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md) [267](267-pgxext-runs-queries-on-pgx-itself.md) [287](287-a-canceled-write-is-rolled-back-on-request.md) [310](310-a-panic-inside-a-savepoint-is-rolled-back.md) [334](334-a-transaction-can-be-all-or-nothing.md) [336](336-a-transaction-carries-settings-from-the-context.md) [343](343-a-goroutine-that-ends-rolls-back.md) [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md) [348](348-only-postgresql-writes-many-rows-with-no-transaction.md) |
| `tx_internal_test.go` | [226](226-transaction-controls-are-statements-to-interceptors.md) |
| `tx_settings.go` | [336](336-a-transaction-carries-settings-from-the-context.md) |
| `value_json.go` | [42](042-converters-are-scanner-and-valuer.md) [95](095-in-means-eq-and-other-value-rules.md) [109](109-numbers-inside-an-interface-read-as-json-number.md) |
| `value_json_query.go` | [218](218-json-conditions-work-on-every-database.md) |
| `write_assign.go` | [89](089-one-column-one-value.md) [145](145-helpers-take-a-field-of-any-type.md) [200](200-an-enum-is-cast-only-where-it-is-a-type.md) [217](217-a-probe-reaches-inside-a-json-column.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) |
| `write_merge.go` | [80](080-every-write-moves-the-version-on.md) [89](089-one-column-one-value.md) [90](090-merge-keeps-what-other-writes-keep.md) [150](150-a-zero-key-nothing-fills-is-refused.md) [166](166-find-reads-the-row-after-a-bulk-delete.md) [193](193-insertfrom-fills-maintained-columns.md) [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) [240](240-bulk-writes-validate-by-default.md) [243](243-a-filter-may-read-through-relations.md) [254](254-merge-has-the-guards-of-other-bulk-writes.md) |
| `write_upsert.go` | [22](022-inserts-run-one-statement-per-row.md) [38](038-bulk-writes.md) [47](047-hooks-run-inside-the-write.md) [63](063-savechanges-batches-inserts.md) [75](075-generated-values-without-returning.md) [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [80](080-every-write-moves-the-version-on.md) [89](089-one-column-one-value.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) [103](103-an-upserts-update-stamps-updatedat.md) [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [123](123-an-after-hooks-edit-is-a-change-to-save.md) [124](124-a-conflict-target-repeats-a-partial-indexs-predicate.md) [150](150-a-zero-key-nothing-fills-is-refused.md) [154](154-the-ctx-carries-the-transaction.md) [170](170-insertfrom-takes-a-conflict-clause.md) [186](186-insertmany-reads-back-what-the-database-fills.md) [187](187-reads-that-serve-a-write-use-the-primary.md) [193](193-insertfrom-fills-maintained-columns.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [208](208-writes-by-key-carry-the-models-filters.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) [240](240-bulk-writes-validate-by-default.md) [243](243-a-filter-may-read-through-relations.md) [252](252-a-write-and-its-read-back-are-one-transaction.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) [265](265-changed-rows-of-one-model-share-an-update.md) [271](271-upsert-reads-an-insert-back-by-its-primary-key.md) [291](291-an-upserts-conditions-are-read-before-its-update.md) [297](297-errors-print-a-sensitive-value-as-redacted.md) [306](306-mysql-batches-rows-with-generated-keys.md) [334](334-a-transaction-can-be-all-or-nothing.md) [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md) [354](354-a-package-that-names-the-context-compiles-little.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) |
| `write_upsert_internal_test.go` | [265](265-changed-rows-of-one-model-share-an-update.md) [291](291-an-upserts-conditions-are-read-before-its-update.md) |

### By tag

Tags on two or more decisions. Search the headers for the rest: `rg -l '^tags: .*word' docs/decisions`.

- `--rename`: [55](055-renames.md) [276](276-what-reads-a-renamed-column-is-made-again.md)
- `422`: [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [282](282-validate-checks-an-entity-before-any-write.md)
- `_txlock`: [159](159-a-sqlite-dsn-names-its-lock-behavior.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md)
- `add-column`: [52](052-new-not-null-columns-fill-existing-rows.md) [183](183-unique-not-null-column-defers-not-null-until-filled.md)
- `address`: [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [332](332-an-address-means-the-row-it-holds.md)
- `adopt`: [59](059-adopting-an-existing-database.md) [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [128](128-adopt-leaves-out-roles.md) [173](173-drift-names-the-types-the-models-use-and-do-not-create.md) [177](177-drift-names-what-it-compared.md) [236](236-adopt-leaves-out-what-drops-tables.md) [261](261-up-refuses-tables-it-has-no-record-of.md) [308](308-up-follows-search-path-and-failed-run-advice.md)
- `After`: [81](081-a-set-operations-members-keep-their-own-paging.md) [143](143-paging-arguments-out-of-range-are-errpaging.md) [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md) [275](275-a-cursor-bounds-its-first-column.md) [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md) [320](320-a-cursor-names-the-ordering-it-is-from.md) [321](321-a-page-of-a-table-is-in-the-order-of-its-key.md)
- `AfterInsert`: [47](047-hooks-run-inside-the-write.md) [123](123-an-after-hooks-edit-is-a-change-to-save.md) [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md)
- `AfterLoad`: [274](274-a-hook-with-another-signature-is-refused.md) [361](361-hooks-of-several-embedded-structs-each-run.md)
- `aggregate`: [35](035-typed-expressions.md) [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md)
- `alias`: [34](034-self-joins.md) [225](225-relation-subqueries-alias-by-depth.md) [243](243-a-filter-may-read-through-relations.md)
- `Aliased`: [243](243-a-filter-may-read-through-relations.md) [311](311-correlated-subqueries-follow-the-outer-alias.md)
- `All`: [6](006-return-shapes-and-tracking.md) [27](027-all-returns-t.md)
- `allocations`: [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) [267](267-pgxext-runs-queries-on-pgx-itself.md)
- `AlterColumn`: [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md) [199](199-sql-server-defaults-dependents-and-identity.md) [295](295-a-rebuild-on-sqlite-stops-at-a-value-its-new-type-cannot-hold.md) [312](312-a-type-change-rebuilds-what-compares-the-column.md)
- `analyzer`: [83](083-antvet-judges-only-what-it-can-see.md) [175](175-antvet-follows-a-query-built-up-in-a-variable.md) [221](221-antvet-checks-raw-select-columns-against-the-models.md) [234](234-antvet-does-not-read-raw-sql.md) [358](358-antvet-judges-the-columns-a-write-names.md)
- `ant:no-transaction`: [56](056-failure.md) [245](245-changes-that-refuse-a-transaction-get-their-own-file.md)
- `antnew`: [298](298-antnew-writes-a-project-and-pins-no-versions.md) [315](315-antnew-projects-are-laid-out-by-layer.md)
- `anttest`: [188](188-load-keeps-generated-keys-ahead.md) [213](213-anttest-fails-a-test-on-diagnostics.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md) [278](278-test-containers-are-a-module-of-their-own.md)
- `antvet`: [4](004-conditions-are-not-tied-to-a-model.md) [71](071-dependencies-stay-out-of-the-root-package.md) [83](083-antvet-judges-only-what-it-can-see.md) [153](153-changes-saved-through-another-context-are-reported-by-antvet.md) [175](175-antvet-follows-a-query-built-up-in-a-variable.md) [215](215-antvet-reaches-golangci-lint-the-editor-and-ci-as-one-analyzer.md) [221](221-antvet-checks-raw-select-columns-against-the-models.md) [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md) [234](234-antvet-does-not-read-raw-sql.md) [290](290-go-test-can-run-antvet-from-a-go-vet-file.md) [339](339-a-rename-is-rewritten-by-a-tool.md) [358](358-antvet-judges-the-columns-a-write-names.md)
- `antvet-ignore`: [83](083-antvet-judges-only-what-it-can-see.md) [221](221-antvet-checks-raw-select-columns-against-the-models.md)
- `api`: [230](230-the-core-query-api-changes-only-by-addition.md) [242](242-the-core-holds-every-name-its-methods-need.md) [282](282-validate-checks-an-entity-before-any-write.md) [321](321-a-page-of-a-table-is-in-the-order-of-its-key.md) [322](322-update-on-a-table-writes-a-whole-entity.md)
- `api.txt`: [230](230-the-core-query-api-changes-only-by-addition.md) [242](242-the-core-holds-every-name-its-methods-need.md)
- `append`: [328](328-an-element-given-to-add-is-not-inserted-twice.md) [341](341-a-save-goes-from-a-parent-to-what-it-holds.md)
- `array`: [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md)
- `arrays`: [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [323](323-postgres-parameters-without-a-description.md)
- `Attach`: [110](110-a-version-the-application-sets-is-the-one-checked.md) [153](153-changes-saved-through-another-context-are-reported-by-antvet.md)
- `Attempts`: [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) [233](233-a-retry-puts-back-what-was-tracked-before.md) [280](280-a-statement-a-migration-made-stale-runs-again.md)
- `b.Validate`: [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [240](240-bulk-writes-validate-by-default.md) [282](282-validate-checks-an-entity-before-any-write.md)
- `backfill`: [131](131-a-foreign-key-column-follows-its-target.md) [183](183-unique-not-null-column-defers-not-null-until-filled.md)
- `Base`: [25](025-scanning.md) [176](176-ants-structs-have-camelcase-json-keys.md) [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md) [363](363-a-base-structs-filter-is-moved-to-the-models-table.md)
- `baseline`: [58](058-squashing-needs-no-coordination.md) [59](059-adopting-an-existing-database.md) [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [128](128-adopt-leaves-out-roles.md) [236](236-adopt-leaves-out-what-drops-tables.md) [261](261-up-refuses-tables-it-has-no-record-of.md) [308](308-up-follows-search-path-and-failed-run-advice.md) [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md) [351](351-what-a-program-does-with-migrations-is-a-function.md)
- `Batch`: [22](022-inserts-run-one-statement-per-row.md) [71](071-dependencies-stay-out-of-the-root-package.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md)
- `batch`: [237](237-go-lines-run-as-sql-servers-tools-run-them.md) [251](251-a-migration-file-runs-one-statement-at-a-time.md) [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) [265](265-changed-rows-of-one-model-share-an-update.md) [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md) [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) [306](306-mysql-batches-rows-with-generated-keys.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md)
- `BeforeInsert`: [47](047-hooks-run-inside-the-write.md) [274](274-a-hook-with-another-signature-is-refused.md) [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md) [361](361-hooks-of-several-embedded-structs-each-run.md)
- `BEGIN`: [126](126-a-migration-runs-as-it-says-or-not-at-all.md) [226](226-transaction-controls-are-statements-to-interceptors.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md)
- `Begin`: [106](106-begin-inside-a-transaction-opens-a-savepoint.md) [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md)
- `bigint`: [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md)
- `binary-size`: [283](283-a-method-is-looked-up-by-a-constant-name.md) [344](344-the-work-is-not-generic.md)
- `bind`: [239](239-a-value-binds-as-what-its-column-holds.md) [323](323-postgres-parameters-without-a-description.md)
- `breaking`: [176](176-ants-structs-have-camelcase-json-keys.md) [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [223](223-default-names-follow-go-initialisms-and-generic-models-drop-package-paths.md) [240](240-bulk-writes-validate-by-default.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md) [316](316-open-refuses-models-written-for-another-tool.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md)
- `build-time`: [354](354-a-package-that-names-the-context-compiles-little.md) [355](355-a-method-of-table-compiles-where-it-is-called.md)
- `bulk-write`: [23](023-guarding-bulk-writes.md) [38](038-bulk-writes.md) [254](254-merge-has-the-guards-of-other-bulk-writes.md)
- `CASE`: [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) [337](337-one-merge-action-picks-by-case.md)
- `change-tracking`: [92](092-tracked-values-compare-as-stored.md) [93](093-tracking-follows-what-a-save-wrote.md)
- `check`: [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [130](130-partitioning-is-part-of-the-table.md) [249](249-mysql-expressions-are-read-back-from-the-server.md) [276](276-what-reads-a-renamed-column-is-made-again.md) [312](312-a-type-change-rebuilds-what-compares-the-column.md) [351](351-what-a-program-does-with-migrations-is-a-function.md)
- `CheckDSN`: [118](118-a-sqlite-dsn-says-whether-foreign-keys-are-on.md) [159](159-a-sqlite-dsn-names-its-lock-behavior.md) [192](192-mysql-data-source-locations-use-a-fixed-utc-clock.md)
- `Chunk`: [81](081-a-set-operations-members-keep-their-own-paging.md) [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) [143](143-paging-arguments-out-of-range-are-errpaging.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md)
- `ChunkByKey`: [81](081-a-set-operations-members-keep-their-own-paging.md) [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) [143](143-paging-arguments-out-of-range-are-errpaging.md) [275](275-a-cursor-bounds-its-first-column.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md)
- `CI`: [129](129-status-check-fails-a-deploy-gate.md) [296](296-ci-saves-only-the-cache-entries-a-job-used.md) [299](299-test-databases-keep-their-data-in-memory.md)
- `ci`: [15](015-integration-failures-do-not-fail-ci-yet.md) [191](191-ci-runs-vet-before-the-rest.md) [215](215-antvet-reaches-golangci-lint-the-editor-and-ci-as-one-analyzer.md)
- `cidr`: [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md)
- `closure`: [5](005-select-closures-run-client-side.md) [9](009-owner-review-of-step-1.md)
- `Column`: [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md)
- `ColumnType`: [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [196](196-column-types-per-database.md) [317](317-a-value-fits-the-column-ant-made-for-it.md)
- `COMMIT`: [126](126-a-migration-runs-as-it-says-or-not-at-all.md) [226](226-transaction-controls-are-statements-to-interceptors.md)
- `compatibility`: [230](230-the-core-query-api-changes-only-by-addition.md) [242](242-the-core-holds-every-name-its-methods-need.md) [339](339-a-rename-is-rewritten-by-a-tool.md)
- `compile-time`: [344](344-the-work-is-not-generic.md) [354](354-a-package-that-names-the-context-compiles-little.md) [355](355-a-method-of-table-compiles-where-it-is-called.md)
- `computed`: [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) [148](148-a-query-with-computed-fields-stays-tracked.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md)
- `ConcurrencyError`: [80](080-every-write-moves-the-version-on.md) [110](110-a-version-the-application-sets-is-the-one-checked.md) [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [265](265-changed-rows-of-one-model-share-an-update.md) [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) [297](297-errors-print-a-sensitive-value-as-redacted.md) [334](334-a-transaction-can-be-all-or-nothing.md)
- `CONCURRENTLY`: [56](056-failure.md) [78](078-a-replaced-column-takes-its-dependents-along-and-they.md)
- `Concurrently`: [133](133-a-concurrent-build-clears-its-leftover.md) [245](245-changes-that-refuse-a-transaction-get-their-own-file.md) [246](246-migrations-say-what-they-lock-and-do-not-queue.md)
- `Configure`: [21](021-configuration-runs-when-a-context-opens.md) [66](066-several-models-can-share-a-table.md) [83](083-antvet-judges-only-what-it-can-see.md) [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [326](326-a-relation-condition-can-query-its-own-model.md) [363](363-a-base-structs-filter-is-moved-to-the-models-table.md)
- `ConstraintName`: [210](210-a-violation-names-its-constraint.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md)
- `context`: [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md) [287](287-a-canceled-write-is-rolled-back-on-request.md)
- `core.txt`: [242](242-the-core-holds-every-name-its-methods-need.md) [355](355-a-method-of-table-compiles-where-it-is-called.md)
- `Count`: [169](169-a-join-and-a-projection-count-and-show-their-sql.md) [335](335-the-last-page-tells-the-total.md)
- `CountRelated`: [243](243-a-filter-may-read-through-relations.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md)
- `CREATE INDEX CONCURRENTLY`: [133](133-a-concurrent-build-clears-its-leftover.md) [245](245-changes-that-refuse-a-transaction-get-their-own-file.md)
- `CreatedAt`: [41](041-automatic-timestamps.md) [216](216-unix-milliseconds.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md)
- `CTE`: [36](036-derived-tables-keep-the-models-name.md) [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) [165](165-sql-server-orders-only-where-it-counts.md)
- `cursor`: [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md) [275](275-a-cursor-bounds-its-first-column.md) [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md) [320](320-a-cursor-names-the-ordering-it-is-from.md)
- `CursorPage`: [176](176-ants-structs-have-camelcase-json-keys.md) [242](242-the-core-holds-every-name-its-methods-need.md)
- `data loss`: [261](261-up-refuses-tables-it-has-no-record-of.md) [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md)
- `date`: [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md)
- `DDL`: [162](162-a-failed-migration-names-its-statement.md) [194](194-migration-support-is-made-of-replaceable-parts.md)
- `deadlock`: [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) [326](326-a-relation-condition-can-query-its-own-model.md)
- `decimal`: [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [145](145-helpers-take-a-field-of-any-type.md) [196](196-column-types-per-database.md) [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) [235](235-sqlite-stores-what-its-own-functions-read.md) [327](327-values-with-hidden-state-are-copied-through-value-and-scan.md)
- `default`: [51](051-modeling-added-for-migrations.md) [52](052-new-not-null-columns-fill-existing-rows.md) [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [150](150-a-zero-key-nothing-fills-is-refused.md) [157](157-insert-validation-leaves-zero-default-fields-to-the-database.md) [186](186-insertmany-reads-back-what-the-database-fills.md) [244](244-a-column-that-becomes-required-fills-null.md) [249](249-mysql-expressions-are-read-back-from-the-server.md) [252](252-a-write-and-its-read-back-are-one-transaction.md) [271](271-upsert-reads-an-insert-back-by-its-primary-key.md) [276](276-what-reads-a-renamed-column-is-made-again.md)
- `DeferForeignKeys`: [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) [198](198-mysql-ddl-files-run-without-a-transaction.md)
- `Delete`: [23](023-guarding-bulk-writes.md) [38](038-bulk-writes.md) [166](166-find-reads-the-row-after-a-bulk-delete.md) [333](333-a-write-reads-the-rows-as-they-were.md)
- `DeleteByID`: [40](040-soft-deletes-are-a-filter.md) [224](224-not-found-names-the-model-and-key.md)
- `DeletedAt`: [40](040-soft-deletes-are-a-filter.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) [151](151-deletedat-is-a-time-or-null-in-json.md) [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md)
- `dependencies`: [71](071-dependencies-stay-out-of-the-root-package.md) [278](278-test-containers-are-a-module-of-their-own.md)
- `derived-table`: [36](036-derived-tables-keep-the-models-name.md) [81](081-a-set-operations-members-keep-their-own-paging.md) [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) [203](203-wide-joins-filter-a-derived-table.md) [333](333-a-write-reads-the-rows-as-they-were.md)
- `Diagnose`: [212](212-n-plus-one-warns-by-default-and-counts-reads.md) [213](213-anttest-fails-a-test-on-diagnostics.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md)
- `Diagnostics`: [212](212-n-plus-one-warns-by-default-and-counts-reads.md) [213](213-anttest-fails-a-test-on-diagnostics.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md)
- `Dialect`: [12](012-additions-to-the-dialect-contract.md) [14](014-the-dialect-interface-exposes-an-internal-type.md) [49](049-postgresql-first.md) [62](062-the-statement-ast-is-public.md)
- `dialect`: [164](164-explain-reads-each-databases-plan-statement.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [210](210-a-violation-names-its-constraint.md)
- `dialect-helpers`: [43](043-database-specific-helpers.md) [218](218-json-conditions-work-on-every-database.md)
- `diff`: [11](011-migration-model.md) [82](082-a-rename-must-land-on-a-name-the-models-have.md) [114](114-an-identity-columns-default-is-not-ants-to-change.md) [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [130](130-partitioning-is-part-of-the-table.md) [172](172-an-enum-value-renames-in-place.md) [201](201-diff-writes-no-file-when-there-is-nothing-to-run.md) [245](245-changes-that-refuse-a-transaction-get-their-own-file.md) [248](248-an-enum-that-loses-a-value-is-made-again.md) [309](309-migrations-in-folders-run-in-place.md) [312](312-a-type-change-rebuilds-what-compares-the-column.md) [329](329-dropped-tables-and-columns-go-after-the-new-ones.md)
- `Discriminator`: [66](066-several-models-can-share-a-table.md) [90](090-merge-keeps-what-other-writes-keep.md) [193](193-insertfrom-fills-maintained-columns.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md)
- `DoUpdate`: [80](080-every-write-moves-the-version-on.md) [89](089-one-column-one-value.md) [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [103](103-an-upserts-update-stamps-updatedat.md) [170](170-insertfrom-takes-a-conflict-clause.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md)
- `drift`: [55](055-renames.md) [57](057-drift-compares-what-the-server-stored.md) [59](059-adopting-an-existing-database.md) [72](072-partitions-are-not-migrations.md) [73](073-drift-compares-what-models-declare.md) [114](114-an-identity-columns-default-is-not-ants-to-change.md) [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [130](130-partitioning-is-part-of-the-table.md) [133](133-a-concurrent-build-clears-its-leftover.md) [158](158-drift-compares-two-explicit-serial-defaults.md) [173](173-drift-names-the-types-the-models-use-and-do-not-create.md) [174](174-drift-checks-the-views-that-view-models-read.md) [177](177-drift-names-what-it-compared.md) [195](195-migrations-run-on-every-database.md) [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) [248](248-an-enum-that-loses-a-value-is-made-again.md) [249](249-mysql-expressions-are-read-back-from-the-server.md) [340](340-a-unique-column-can-be-the-key.md) [351](351-what-a-program-does-with-migrations-is-a-function.md)
- `driver`: [152](152-open-refuses-values-the-driver-cannot-take.md) [352](352-the-migrate-commands-take-a-pool.md)
- `DropColumn`: [78](078-a-replaced-column-takes-its-dependents-along-and-they.md) [329](329-dropped-tables-and-columns-go-after-the-new-ones.md)
- `dsn`: [118](118-a-sqlite-dsn-says-whether-foreign-keys-are-on.md) [159](159-a-sqlite-dsn-names-its-lock-behavior.md) [184](184-the-migrate-commands-name-their-database.md) [192](192-mysql-data-source-locations-use-a-fixed-utc-clock.md)
- `Each`: [6](006-return-shapes-and-tracking.md) [27](027-all-returns-t.md) [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [267](267-pgxext-runs-queries-on-pgx-itself.md)
- `embed`: [60](060-one-program-two-jobs.md) [113](113-a-missing-versions-folder-is-an-error.md)
- `embedded`: [87](087-an-embedded-field-must-be-a-struct-value.md) [125](125-open-refuses-a-model-it-would-misread.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) [185](185-an-unexported-embedded-struct-promotes-its-exported-fields.md) [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md) [361](361-hooks-of-several-embedded-structs-each-run.md) [363](363-a-base-structs-filter-is-moved-to-the-models-table.md)
- `EnsureCreated`: [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) [195](195-migrations-run-on-every-database.md)
- `Entry`: [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [332](332-an-address-means-the-row-it-holds.md)
- `enum`: [73](073-drift-compares-what-models-declare.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [172](172-an-enum-value-renames-in-place.md) [200](200-an-enum-is-cast-only-where-it-is-a-type.md) [248](248-an-enum-that-loses-a-value-is-made-again.md) [312](312-a-type-change-rebuilds-what-compares-the-column.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md)
- `Eq`: [7](007-eq-with-a-nil-pointer.md) [95](095-in-means-eq-and-other-value-rules.md) [146](146-ne-matches-null-as-go-does.md) [156](156-scoped-relation-saves-apply-target-eq-values.md) [217](217-a-probe-reaches-inside-a-json-column.md) [338](338-an-encrypted-column-is-looked-up-by-equal-ciphertext.md)
- `ErrBadSchema`: [66](066-several-models-can-share-a-table.md) [125](125-open-refuses-a-model-it-would-misread.md) [132](132-default-names-are-valid-and-distinct.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) [238](238-sql-server-refuses-a-self-reference-that-cascades.md) [269](269-relations-refuse-plain-integer-to-text-keys.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [316](316-open-refuses-models-written-for-another-tool.md) [326](326-a-relation-condition-can-query-its-own-model.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md)
- `ErrChecksum`: [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [129](129-status-check-fails-a-deploy-gate.md) [281](281-a-history-of-another-program-is-not-repaired.md)
- `ErrConcurrency`: [31](031-failed-saves.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [110](110-a-version-the-application-sets-is-the-one-checked.md) [208](208-writes-by-key-carry-the-models-filters.md) [272](272-relations-filter-the-join-model.md) [364](364-a-touch-moves-the-parents-version.md)
- `ErrCursor`: [81](081-a-set-operations-members-keep-their-own-paging.md) [143](143-paging-arguments-out-of-range-are-errpaging.md) [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md) [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md) [320](320-a-cursor-names-the-ordering-it-is-from.md)
- `ErrNoColumnType`: [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [152](152-open-refuses-values-the-driver-cannot-take.md) [317](317-a-value-fits-the-column-ant-made-for-it.md)
- `ErrNoCondition`: [23](023-guarding-bulk-writes.md) [254](254-merge-has-the-guards-of-other-bulk-writes.md)
- `ErrNoKey`: [33](033-include-shape-functions.md) [316](316-open-refuses-models-written-for-another-tool.md) [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md) [321](321-a-page-of-a-table-is-in-the-order-of-its-key.md)
- `ErrNotBaselined`: [261](261-up-refuses-tables-it-has-no-record-of.md) [308](308-up-follows-search-path-and-failed-run-advice.md) [351](351-what-a-program-does-with-migrations-is-a-function.md)
- `ErrNotFound`: [224](224-not-found-names-the-model-and-key.md) [322](322-update-on-a-table-writes-a-whole-entity.md)
- `ErrNotImplemented`: [17](017-implemented-ahead-of-the-skeleton.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) [305](305-recursive-keeps-a-relations-own-conditions.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md)
- `ErrNotProbe`: [231](231-probe-errors-name-the-call-and-the-fix.md) [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md) [290](290-go-test-can-run-antvet-from-a-go-vet-file.md)
- `error`: [162](162-a-failed-migration-names-its-statement.md) [177](177-drift-names-what-it-compared.md) [207](207-outcome-reported-when-rows-finish.md)
- `error-1093`: [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) [333](333-a-write-reads-the-rows-as-they-were.md)
- `errors`: [143](143-paging-arguments-out-of-range-are-errpaging.md) [206](206-driver-error-text-is-value-free-by-default.md) [210](210-a-violation-names-its-constraint.md) [224](224-not-found-names-the-model-and-key.md) [231](231-probe-errors-name-the-call-and-the-fix.md) [297](297-errors-print-a-sensitive-value-as-redacted.md)
- `ErrReadOnly`: [254](254-merge-has-the-guards-of-other-bulk-writes.md) [272](272-relations-filter-the-join-model.md)
- `ErrTxDone`: [31](031-failed-saves.md) [155](155-a-bound-transaction-settles-what-its-contexts-did.md) [310](310-a-panic-inside-a-savepoint-is-rolled-back.md) [334](334-a-transaction-can-be-all-or-nothing.md)
- `ErrUnsupported`: [50](050-three-layers-for-migrations.md) [74](074-dialects-state-their-differences.md) [195](195-migrations-run-on-every-database.md) [270](270-date-predicates-refuse-unix-integer-columns.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md)
- `ErrWrongModel`: [4](004-conditions-are-not-tied-to-a-model.md) [18](018-wrong-model-detection.md) [231](231-probe-errors-name-the-call-and-the-fix.md) [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md) [290](290-go-test-can-run-antvet-from-a-go-vet-file.md)
- `ErrZeroKey`: [150](150-a-zero-key-nothing-fills-is-refused.md) [178](178-a-zero-key-names-a-generator-of-its-own-type.md) [322](322-update-on-a-table-writes-a-whole-entity.md) [345](345-a-key-that-is-the-parents-is-not-generated.md)
- `Exists`: [169](169-a-join-and-a-projection-count-and-show-their-sql.md) [311](311-correlated-subqueries-follow-the-outer-alias.md) [326](326-a-relation-condition-can-query-its-own-model.md)
- `Explain`: [162](162-a-failed-migration-names-its-statement.md) [164](164-explain-reads-each-databases-plan-statement.md)
- `Expr`: [35](035-typed-expressions.md) [146](146-ne-matches-null-as-go-does.md) [190](190-arithmetic-on-integers-stays-integer.md)
- `extension`: [73](073-drift-compares-what-models-declare.md) [173](173-drift-names-the-types-the-models-use-and-do-not-create.md)
- `field-pointer`: [101](101-probes-are-pinned.md) [217](217-a-probe-reaches-inside-a-json-column.md)
- `Fields`: [21](021-configuration-runs-when-a-context-opens.md) [100](100-probes-are-named-after-their-model-in-the-plural.md)
- `Filter`: [243](243-a-filter-may-read-through-relations.md) [272](272-relations-filter-the-join-model.md) [363](363-a-base-structs-filter-is-moved-to-the-models-table.md)
- `filters`: [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md)
- `Find`: [3](003-find-takes-a-generic-key.md) [6](006-return-shapes-and-tracking.md) [28](028-identity-and-relation-slices.md) [39](039-global-filters-are-lazy.md) [83](083-antvet-judges-only-what-it-can-see.md) [166](166-find-reads-the-row-after-a-bulk-delete.md) [224](224-not-found-names-the-model-and-key.md)
- `First`: [6](006-return-shapes-and-tracking.md) [224](224-not-found-names-the-model-and-key.md)
- `FirstOrCreate`: [187](187-reads-that-serve-a-write-use-the-primary.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md)
- `fixture`: [16](016-test-schema-is-hand-written.md) [26](026-feature-examples-run-on-postgresql-only.md)
- `folders`: [309](309-migrations-in-folders-run-in-place.md) [315](315-antnew-projects-are-laid-out-by-layer.md)
- `ForceDelete`: [40](040-soft-deletes-are-a-filter.md) [166](166-find-reads-the-row-after-a-bulk-delete.md)
- `foreign-key`: [30](030-tracking-follows-keys-not-addresses.md) [32](032-navigation-and-foreign-key-changes.md) [54](054-foreign-keys.md) [78](078-a-replaced-column-takes-its-dependents-along-and-they.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [111](111-a-replaced-entity-keeps-what-the-body-could-not-give.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [238](238-sql-server-refuses-a-self-reference-that-cascades.md) [253](253-reset-drops-by-what-is-bound-to-what.md) [269](269-relations-refuse-plain-integer-to-text-keys.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [330](330-numbers-become-uuids-by-their-value.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) [342](342-a-new-key-beats-an-emptied-pointer.md) [345](345-a-key-that-is-the-parents-is-not-generated.md)
- `foreign-keys`: [118](118-a-sqlite-dsn-says-whether-foreign-keys-are-on.md) [131](131-a-foreign-key-column-follows-its-target.md)
- `FOREIGN_KEY_CHECKS`: [198](198-mysql-ddl-files-run-without-a-transaction.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [253](253-reset-drops-by-what-is-bound-to-what.md)
- `ForShare`: [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md)
- `ForUpdate`: [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md)
- `From`: [36](036-derived-tables-keep-the-models-name.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md)
- `FromCTE`: [36](036-derived-tables-keep-the-models-name.md) [38](038-bulk-writes.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md)
- `FromRaw`: [36](036-derived-tables-keep-the-models-name.md) [221](221-antvet-checks-raw-select-columns-against-the-models.md) [234](234-antvet-does-not-read-raw-sql.md)
- `Future`: [235](235-sqlite-stores-what-its-own-functions-read.md) [268](268-date-predicates-use-a-clock-with-matching-precision.md) [270](270-date-predicates-refuse-unix-integer-columns.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md)
- `generated`: [122](122-what-the-database-fills-is-read-back-by-key.md) [186](186-insertmany-reads-back-what-the-database-fills.md) [249](249-mysql-expressions-are-read-back-from-the-server.md)
- `generated-column`: [78](078-a-replaced-column-takes-its-dependents-along-and-they.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md)
- `generated-key`: [19](019-a-zero-generated-key-means-assign-one.md) [22](022-inserts-run-one-statement-per-row.md) [90](090-merge-keeps-what-other-writes-keep.md) [310](310-a-panic-inside-a-savepoint-is-rolled-back.md)
- `generated-keys`: [75](075-generated-values-without-returning.md) [306](306-mysql-batches-rows-with-generated-keys.md)
- `GenerateKey`: [150](150-a-zero-key-nothing-fills-is-refused.md) [168](168-ids-uuidv7-makes-a-uuid-of-any-16-byte-type.md) [178](178-a-zero-key-names-a-generator-of-its-own-type.md) [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md)
- `generics`: [223](223-default-names-follow-go-initialisms-and-generic-models-drop-package-paths.md) [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md) [344](344-the-work-is-not-generic.md) [354](354-a-package-that-names-the-context-compiles-little.md) [355](355-a-method-of-table-compiles-where-it-is-called.md)
- `github-actions`: [15](015-integration-failures-do-not-fail-ci-yet.md) [191](191-ci-runs-vet-before-the-rest.md) [215](215-antvet-reaches-golangci-lint-the-editor-and-ci-as-one-analyzer.md)
- `global-filter`: [39](039-global-filters-are-lazy.md) [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) [203](203-wide-joins-filter-a-derived-table.md) [208](208-writes-by-key-carry-the-models-filters.md) [291](291-an-upserts-conditions-are-read-before-its-update.md)
- `GO`: [237](237-go-lines-run-as-sql-servers-tools-run-them.md) [251](251-a-migration-file-runs-one-statement-at-a-time.md)
- `go-vet`: [4](004-conditions-are-not-tied-to-a-model.md) [83](083-antvet-judges-only-what-it-can-see.md)
- `golangci-lint`: [191](191-ci-runs-vet-before-the-rest.md) [215](215-antvet-reaches-golangci-lint-the-editor-and-ci-as-one-analyzer.md) [232](232-probe-mistakes-are-caught-by-antvet-not-the-compiler.md)
- `Gt`: [1](001-ant-ordered-replaces-cmp-ordered.md) [145](145-helpers-take-a-field-of-any-type.md)
- `guard`: [23](023-guarding-bulk-writes.md) [254](254-merge-has-the-guards-of-other-bulk-writes.md)
- `Guarded`: [198](198-mysql-ddl-files-run-without-a-transaction.md) [199](199-sql-server-defaults-dependents-and-identity.md)
- `handler`: [180](180-one-kind-tells-a-handler-what-an-error-is.md) [282](282-validate-checks-an-entity-before-any-write.md)
- `Has`: [65](065-scoped-relations-use-the-same-filter-path.md) [225](225-relation-subqueries-alias-by-depth.md) [243](243-a-filter-may-read-through-relations.md) [272](272-relations-filter-the-join-model.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md)
- `has-one`: [163](163-includejoined-applies-the-relations-own-conditions.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md)
- `HasChanges`: [153](153-changes-saved-through-another-context-are-reported-by-antvet.md) [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md)
- `HasManyThrough`: [64](064-through-relations-are-read-only-pivots.md) [272](272-relations-filter-the-join-model.md) [302](302-an-ordered-include-past-one-batch-reads-by-parents.md) [305](305-recursive-keeps-a-relations-own-conditions.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md)
- `HasNone`: [243](243-a-filter-may-read-through-relations.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md)
- `HasOne`: [149](149-a-has-one-pointer-is-the-truth-about-its-row.md) [225](225-relation-subqueries-alias-by-depth.md) [243](243-a-filter-may-read-through-relations.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [341](341-a-save-goes-from-a-parent-to-what-it-holds.md) [345](345-a-key-that-is-the-parents-is-not-generated.md)
- `HasOneThrough`: [64](064-through-relations-are-read-only-pivots.md) [272](272-relations-filter-the-join-model.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) [302](302-an-ordered-include-past-one-batch-reads-by-parents.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md)
- `history`: [8](008-step-1-file-count.md) [17](017-implemented-ahead-of-the-skeleton.md) [56](056-failure.md) [115](115-a-file-outside-a-transaction-is-recorded-before-it-runs.md) [247](247-history-times-keep-the-order-migrations-ran-in.md)
- `HistoryTable`: [281](281-a-history-of-another-program-is-not-repaired.md) [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md)
- `hooks`: [47](047-hooks-run-inside-the-write.md) [63](063-savechanges-batches-inserts.md) [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [123](123-an-after-hooks-edit-is-a-change-to-save.md) [154](154-the-ctx-carries-the-transaction.md) [274](274-a-hook-with-another-signature-is-refused.md) [283](283-a-method-is-looked-up-by-a-constant-name.md) [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md) [361](361-hooks-of-several-embedded-structs-each-run.md)
- `identity`: [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [114](114-an-identity-columns-default-is-not-ants-to-change.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [158](158-drift-compares-two-explicit-serial-defaults.md) [188](188-load-keeps-generated-keys-ahead.md) [345](345-a-key-that-is-the-parents-is-not-generated.md)
- `identity-map`: [27](027-all-returns-t.md) [28](028-identity-and-relation-slices.md) [39](039-global-filters-are-lazy.md) [107](107-hot-paths-allocate-for-the-operation-not-for-each-row.md) [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) [148](148-a-query-with-computed-fields-stays-tracked.md)
- `ids.UUID`: [168](168-ids-uuidv7-makes-a-uuid-of-any-16-byte-type.md) [178](178-a-zero-key-names-a-generator-of-its-own-type.md) [179](179-time-ordered-ids-increase-within-a-millisecond.md)
- `ids.UUIDv7`: [168](168-ids-uuidv7-makes-a-uuid-of-any-16-byte-type.md) [178](178-a-zero-key-names-a-generator-of-its-own-type.md) [179](179-time-ordered-ids-increase-within-a-millisecond.md)
- `IgnoreFilters`: [241](241-a-name-says-what-it-lifts-runs-and-closes.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md)
- `immutable`: [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md)
- `In`: [24](024-raw-sql-arguments.md) [95](095-in-means-eq-and-other-value-rules.md) [146](146-ne-matches-null-as-go-does.md) [263](263-include-sends-its-keys-as-one-array-on-postgresql.md)
- `Include`: [33](033-include-shape-functions.md) [44](044-many-to-many.md) [65](065-scoped-relations-use-the-same-filter-path.md) [93](093-tracking-follows-what-a-save-wrote.md) [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) [264](264-tracked-rows-get-entries-when-something-asks-for-one.md) [269](269-relations-refuse-plain-integer-to-text-keys.md) [272](272-relations-filter-the-join-model.md) [273](273-a-save-refuses-to-lose-a-childs-values.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md) [302](302-an-ordered-include-past-one-batch-reads-by-parents.md) [307](307-include-attaches-what-the-database-matched-by-collation.md) [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md) [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md)
- `IncludeJoined`: [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md) [163](163-includejoined-applies-the-relations-own-conditions.md) [164](164-explain-reads-each-databases-plan-statement.md)
- `IncludeOne`: [302](302-an-ordered-include-past-one-batch-reads-by-parents.md) [307](307-include-attaches-what-the-database-matched-by-collation.md) [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md)
- `index`: [54](054-foreign-keys.md) [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md) [275](275-a-cursor-bounds-its-first-column.md)
- `inet`: [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md) [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md)
- `Insert`: [22](022-inserts-run-one-statement-per-row.md) [157](157-insert-validation-leaves-zero-default-fields-to-the-database.md) [273](273-a-save-refuses-to-lose-a-childs-values.md) [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md)
- `INSERT SELECT`: [170](170-insertfrom-takes-a-conflict-clause.md) [193](193-insertfrom-fills-maintained-columns.md)
- `InsertFrom`: [89](089-one-column-one-value.md) [170](170-insertfrom-takes-a-conflict-clause.md) [193](193-insertfrom-fills-maintained-columns.md) [200](200-an-enum-is-cast-only-where-it-is-a-type.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [291](291-an-upserts-conditions-are-read-before-its-update.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md)
- `InsertMany`: [22](022-inserts-run-one-statement-per-row.md) [38](038-bulk-writes.md) [103](103-an-upserts-update-stamps-updatedat.md) [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [124](124-a-conflict-target-repeats-a-partial-indexs-predicate.md) [186](186-insertmany-reads-back-what-the-database-fills.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [208](208-writes-by-key-carry-the-models-filters.md) [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) [240](240-bulk-writes-validate-by-default.md) [291](291-an-upserts-conditions-are-read-before-its-update.md) [306](306-mysql-batches-rows-with-generated-keys.md) [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md) [348](348-only-postgresql-writes-many-rows-with-no-transaction.md)
- `InSub`: [311](311-correlated-subqueries-follow-the-outer-alias.md) [353](353-a-required-column-is-read-as-a-nullable-one.md)
- `Interceptor`: [46](046-interceptors.md) [97](097-spans-name-the-database-the-dialect-talks-to.md) [226](226-transaction-controls-are-statements-to-interceptors.md) [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md)
- `interceptor`: [207](207-outcome-reported-when-rows-finish.md) [310](310-a-panic-inside-a-savepoint-is-rolled-back.md)
- `interval`: [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md)
- `InTx`: [154](154-the-ctx-carries-the-transaction.md) [155](155-a-bound-transaction-settles-what-its-contexts-did.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md)
- `Isolate`: [213](213-anttest-fails-a-test-on-diagnostics.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md) [278](278-test-containers-are-a-module-of-their-own.md)
- `IsRetryable`: [209](209-mysql-data-errors-and-lock-wait-timeouts.md) [280](280-a-statement-a-migration-made-stale-runs-again.md) [349](349-a-drivers-error-is-read-in-one-place.md)
- `IsUniqueViolation`: [45](045-errors-are-classified-not-wrapped.md) [210](210-a-violation-names-its-constraint.md)
- `Join`: [34](034-self-joins.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md)
- `join-on`: [39](039-global-filters-are-lazy.md) [203](203-wide-joins-filter-a-derived-table.md)
- `join-table`: [44](044-many-to-many.md) [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md)
- `JSON`: [42](042-converters-are-scanner-and-valuer.md) [109](109-numbers-inside-an-interface-read-as-json-number.md) [151](151-deletedat-is-a-time-or-null-in-json.md) [217](217-a-probe-reaches-inside-a-json-column.md) [218](218-json-conditions-work-on-every-database.md) [239](239-a-value-binds-as-what-its-column-holds.md) [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md)
- `json`: [176](176-ants-structs-have-camelcase-json-keys.md) [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [196](196-column-types-per-database.md)
- `jsonb`: [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md) [323](323-postgres-parameters-without-a-description.md)
- `keys`: [138](138-a-uint64-column-on-postgresql-is-numeric.md) [168](168-ids-uuidv7-makes-a-uuid-of-any-16-byte-type.md) [179](179-time-ordered-ids-increase-within-a-millisecond.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md)
- `keyset`: [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md) [275](275-a-cursor-bounds-its-first-column.md) [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md) [320](320-a-cursor-names-the-ordering-it-is-from.md)
- `KindOf`: [180](180-one-kind-tells-a-handler-what-an-error-is.md) [209](209-mysql-data-errors-and-lock-wait-timeouts.md) [242](242-the-core-holds-every-name-its-methods-need.md) [277](277-opentelemetry-metrics-use-the-conventions-names.md) [280](280-a-statement-a-migration-made-stale-runs-again.md) [349](349-a-drivers-error-is-read-in-one-place.md)
- `LastInsertId`: [75](075-generated-values-without-returning.md) [122](122-what-the-database-fills-is-read-back-by-key.md) [306](306-mysql-batches-rows-with-generated-keys.md)
- `Latest`: [65](065-scoped-relations-use-the-same-filter-path.md) [163](163-includejoined-applies-the-relations-own-conditions.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) [305](305-recursive-keeps-a-relations-own-conditions.md)
- `layout`: [77](077-layout-is-enforced-by-tools.md) [315](315-antnew-projects-are-laid-out-by-layer.md)
- `Lazy`: [243](243-a-filter-may-read-through-relations.md) [355](355-a-method-of-table-compiles-where-it-is-called.md)
- `LeftJoin`: [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md) [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md)
- `Like`: [145](145-helpers-take-a-field-of-any-type.md) [211](211-literal-matches-escape-with-their-own-character.md)
- `Link`: [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) [272](272-relations-filter-the-join-model.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md)
- `lint`: [77](077-layout-is-enforced-by-tools.md) [191](191-ci-runs-vet-before-the-rest.md)
- `Load`: [188](188-load-keeps-generated-keys-ahead.md) [307](307-include-attaches-what-the-database-matched-by-collation.md) [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md)
- `loadBatch`: [302](302-an-ordered-include-past-one-batch-reads-by-parents.md) [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md)
- `logging`: [68](068-sensitive-values-are-wrapped-when-bound.md) [206](206-driver-error-text-is-value-free-by-default.md) [207](207-outcome-reported-when-rows-finish.md) [300](300-development-logs-show-one-line-of-sql.md)
- `LogValues`: [46](046-interceptors.md) [68](068-sensitive-values-are-wrapped-when-bound.md) [206](206-driver-error-text-is-value-free-by-default.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [300](300-development-logs-show-one-line-of-sql.md)
- `many-to-many`: [33](033-include-shape-functions.md) [64](064-through-relations-are-read-only-pivots.md) [93](093-tracking-follows-what-a-save-wrote.md) [238](238-sql-server-refuses-a-self-reference-that-cascades.md) [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md)
- `ManyToMany`: [44](044-many-to-many.md) [125](125-open-refuses-a-model-it-would-misread.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) [272](272-relations-filter-the-join-model.md) [302](302-an-ordered-include-past-one-batch-reads-by-parents.md) [305](305-recursive-keeps-a-relations-own-conditions.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md)
- `MariaDB`: [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [271](271-upsert-reads-an-insert-back-by-its-primary-key.md) [287](287-a-canceled-write-is-rolled-back-on-request.md)
- `mariadb`: [13](013-mariadb-shares-the-mysql-package.md) [75](075-generated-values-without-returning.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [164](164-explain-reads-each-databases-plan-statement.md) [192](192-mysql-data-source-locations-use-a-fixed-utc-clock.md) [195](195-migrations-run-on-every-database.md) [198](198-mysql-ddl-files-run-without-a-transaction.md) [209](209-mysql-data-errors-and-lock-wait-timeouts.md) [249](249-mysql-expressions-are-read-back-from-the-server.md) [250](250-mysql-numbers-a-column-only-while-it-has-a-key.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) [260](260-mysql-stores-the-zero-time-as-the-first-of-january-of-year-one.md) [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md) [291](291-an-upserts-conditions-are-read-before-its-update.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [333](333-a-write-reads-the-rows-as-they-were.md)
- `MarkModified`: [96](096-a-forced-update-stamps-updatedat.md) [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [332](332-an-address-means-the-row-it-holds.md)
- `MaxOf`: [145](145-helpers-take-a-field-of-any-type.md) [160](160-sqlite-time-aggregates-read-text.md)
- `memory`: [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) [264](264-tracked-rows-get-entries-when-something-asks-for-one.md)
- `Merge`: [80](080-every-write-moves-the-version-on.md) [89](089-one-column-one-value.md) [90](090-merge-keeps-what-other-writes-keep.md) [166](166-find-reads-the-row-after-a-bulk-delete.md) [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) [240](240-bulk-writes-validate-by-default.md) [254](254-merge-has-the-guards-of-other-bulk-writes.md) [337](337-one-merge-action-picks-by-case.md) [358](358-antvet-judges-the-columns-a-write-names.md)
- `meta`: [87](087-an-embedded-field-must-be-a-struct-value.md) [185](185-an-unexported-embedded-struct-promotes-its-exported-fields.md)
- `metrics`: [176](176-ants-structs-have-camelcase-json-keys.md) [207](207-outcome-reported-when-rows-finish.md) [226](226-transaction-controls-are-statements-to-interceptors.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md) [277](277-opentelemetry-metrics-use-the-conventions-names.md)
- `migrate`: [11](011-migration-model.md) [50](050-three-layers-for-migrations.md) [60](060-one-program-two-jobs.md) [113](113-a-missing-versions-folder-is-an-error.md) [184](184-the-migrate-commands-name-their-database.md) [309](309-migrations-in-folders-run-in-place.md)
- `migrate-up`: [115](115-a-file-outside-a-transaction-is-recorded-before-it-runs.md) [116](116-code-files-rerun-after-versioned-migrations.md)
- `migrations`: [49](049-postgresql-first.md) [58](058-squashing-needs-no-coordination.md) [82](082-a-rename-must-land-on-a-name-the-models-have.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [172](172-an-enum-value-renames-in-place.md) [173](173-drift-names-the-types-the-models-use-and-do-not-create.md) [174](174-drift-checks-the-views-that-view-models-read.md) [195](195-migrations-run-on-every-database.md) [280](280-a-statement-a-migration-made-stale-runs-again.md)
- `Mixin`: [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md) [361](361-hooks-of-several-embedded-structs-each-run.md)
- `ModelBuilder`: [214](214-a-base-structs-configure-runs-on-every-model-that-embeds-it.md) [355](355-a-method-of-table-compiles-where-it-is-called.md) [363](363-a-base-structs-filter-is-moved-to-the-models-table.md)
- `MonthlyPartitions`: [72](072-partitions-are-not-migrations.md) [161](161-a-month-is-read-from-its-bounds.md)
- `Morph`: [65](065-scoped-relations-use-the-same-filter-path.md) [163](163-includejoined-applies-the-relations-own-conditions.md) [269](269-relations-refuse-plain-integer-to-text-keys.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) [305](305-recursive-keeps-a-relations-own-conditions.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md)
- `move-child`: [32](032-navigation-and-foreign-key-changes.md) [342](342-a-new-key-beats-an-emptied-pointer.md)
- `MySQL`: [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [186](186-insertmany-reads-back-what-the-database-fills.md) [271](271-upsert-reads-an-insert-back-by-its-primary-key.md) [287](287-a-canceled-write-is-rolled-back-on-request.md)
- `mysql`: [13](013-mariadb-shares-the-mysql-package.md) [75](075-generated-values-without-returning.md) [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [122](122-what-the-database-fills-is-read-back-by-key.md) [164](164-explain-reads-each-databases-plan-statement.md) [170](170-insertfrom-takes-a-conflict-clause.md) [192](192-mysql-data-source-locations-use-a-fixed-utc-clock.md) [195](195-migrations-run-on-every-database.md) [198](198-mysql-ddl-files-run-without-a-transaction.md) [209](209-mysql-data-errors-and-lock-wait-timeouts.md) [239](239-a-value-binds-as-what-its-column-holds.md) [249](249-mysql-expressions-are-read-back-from-the-server.md) [250](250-mysql-numbers-a-column-only-while-it-has-a-key.md) [252](252-a-write-and-its-read-back-are-one-transaction.md) [259](259-firstorcreate-shares-the-lock-innodb-already-took.md) [260](260-mysql-stores-the-zero-time-as-the-first-of-january-of-year-one.md) [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md) [276](276-what-reads-a-renamed-column-is-made-again.md) [291](291-an-upserts-conditions-are-read-before-its-update.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [306](306-mysql-batches-rows-with-generated-keys.md) [333](333-a-write-reads-the-rows-as-they-were.md)
- `N+1`: [212](212-n-plus-one-warns-by-default-and-counts-reads.md) [213](213-anttest-fails-a-test-on-diagnostics.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md)
- `naming`: [53](053-names-follow-postgresqls-defaults.md) [67](067-naming-and-conventions-are-global.md) [100](100-probes-are-named-after-their-model-in-the-plural.md) [117](117-the-migrate-program-takes-the-applications-options.md) [132](132-default-names-are-valid-and-distinct.md) [223](223-default-names-follow-go-initialisms-and-generic-models-drop-package-paths.md) [228](228-naming-callbacks-receive-the-default-name.md)
- `navigation`: [32](032-navigation-and-foreign-key-changes.md) [342](342-a-new-key-beats-an-emptied-pointer.md)
- `Ne`: [7](007-eq-with-a-nil-pointer.md) [146](146-ne-matches-null-as-go-does.md)
- `net.IP`: [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [317](317-a-value-fits-the-column-ant-made-for-it.md)
- `netip`: [125](125-open-refuses-a-model-it-would-misread.md) [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md) [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md)
- `nextval`: [114](114-an-identity-columns-default-is-not-ants-to-change.md) [158](158-drift-compares-two-explicit-serial-defaults.md)
- `no-transaction`: [115](115-a-file-outside-a-transaction-is-recorded-before-it-runs.md) [126](126-a-migration-runs-as-it-says-or-not-at-all.md) [144](144-script-stops-before-a-go-migration.md) [198](198-mysql-ddl-files-run-without-a-transaction.md)
- `NoIndex`: [54](054-foreign-keys.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md)
- `NoKey`: [122](122-what-the-database-fills-is-read-back-by-key.md) [316](316-open-refuses-models-written-for-another-tool.md) [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md) [340](340-a-unique-column-can-be-the-key.md)
- `not-null`: [52](052-new-not-null-columns-fill-existing-rows.md) [183](183-unique-not-null-column-defers-not-null-until-filled.md) [244](244-a-column-that-becomes-required-fills-null.md)
- `NotFoundError`: [224](224-not-found-names-the-model-and-key.md) [297](297-errors-print-a-sensitive-value-as-redacted.md)
- `NotGenerated`: [19](019-a-zero-generated-key-means-assign-one.md) [345](345-a-key-that-is-the-parents-is-not-generated.md)
- `NoTimestamps`: [41](041-automatic-timestamps.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md)
- `NotIn`: [95](095-in-means-eq-and-other-value-rules.md) [146](146-ne-matches-null-as-go-does.md)
- `Now`: [268](268-date-predicates-use-a-clock-with-matching-precision.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md)
- `NULL`: [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md) [271](271-upsert-reads-an-insert-back-by-its-primary-key.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md)
- `null`: [30](030-tracking-follows-keys-not-addresses.md) [95](095-in-means-eq-and-other-value-rules.md) [146](146-ne-matches-null-as-go-does.md)
- `Nullable`: [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) [353](353-a-required-column-is-read-as-a-nullable-one.md)
- `nullable`: [51](051-modeling-added-for-migrations.md) [145](145-helpers-take-a-field-of-any-type.md) [146](146-ne-matches-null-as-go-does.md)
- `NullsFirst`: [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md)
- `NullsLast`: [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md)
- `numeric`: [134](134-a-type-postgresql-has-a-column-for-maps-to-it-and-reads-back.md) [138](138-a-uint64-column-on-postgresql-is-numeric.md) [190](190-arithmetic-on-integers-stays-integer.md)
- `nvarchar`: [196](196-column-types-per-database.md) [239](239-a-value-binds-as-what-its-column-holds.md)
- `Offset`: [143](143-paging-arguments-out-of-range-are-errpaging.md) [169](169-a-join-and-a-projection-count-and-show-their-sql.md)
- `Oldest`: [65](065-scoped-relations-use-the-same-filter-path.md) [163](163-includejoined-applies-the-relations-own-conditions.md) [293](293-a-condition-on-a-picked-has-one-is-about-the-picked-row.md) [305](305-recursive-keeps-a-relations-own-conditions.md)
- `Omit`: [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md)
- `on-conflict`: [44](044-many-to-many.md) [103](103-an-upserts-update-stamps-updatedat.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md)
- `on-duplicate-key`: [75](075-generated-values-without-returning.md) [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [291](291-an-upserts-conditions-are-read-before-its-update.md)
- `OnConflict`: [124](124-a-conflict-target-repeats-a-partial-indexs-predicate.md) [170](170-insertfrom-takes-a-conflict-clause.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [242](242-the-core-holds-every-name-its-methods-need.md) [358](358-antvet-judges-the-columns-a-write-names.md)
- `OnDelete`: [54](054-foreign-keys.md) [365](365-a-many-to-many-relation-refuses-the-options-of-a-foreign-key.md)
- `OnPrimary`: [48](048-replicas.md) [187](187-reads-that-serve-a-write-use-the-primary.md)
- `Open`: [12](012-additions-to-the-dialect-contract.md) [21](021-configuration-runs-when-a-context-opens.md) [66](066-several-models-can-share-a-table.md) [67](067-naming-and-conventions-are-global.md) [125](125-open-refuses-a-model-it-would-misread.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) [152](152-open-refuses-values-the-driver-cannot-take.md) [269](269-relations-refuse-plain-integer-to-text-keys.md) [274](274-a-hook-with-another-signature-is-refused.md) [316](316-open-refuses-models-written-for-another-tool.md) [352](352-the-migrate-commands-take-a-pool.md)
- `optimistic-concurrency`: [80](080-every-write-moves-the-version-on.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [110](110-a-version-the-application-sets-is-the-one-checked.md) [364](364-a-touch-moves-the-parents-version.md)
- `order`: [165](165-sql-server-orders-only-where-it-counts.md) [309](309-migrations-in-folders-run-in-place.md)
- `OrderBy`: [1](001-ant-ordered-replaces-cmp-ordered.md) [20](020-queries-are-immutable.md) [145](145-helpers-take-a-field-of-any-type.md) [302](302-an-ordered-include-past-one-batch-reads-by-parents.md)
- `Ordered`: [1](001-ant-ordered-replaces-cmp-ordered.md) [145](145-helpers-take-a-field-of-any-type.md)
- `orphan`: [30](030-tracking-follows-keys-not-addresses.md) [149](149-a-has-one-pointer-is-the-truth-about-its-row.md) [341](341-a-save-goes-from-a-parent-to-what-it-holds.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md)
- `otel`: [46](046-interceptors.md) [97](097-spans-name-the-database-the-dialect-talks-to.md) [206](206-driver-error-text-is-value-free-by-default.md) [226](226-transaction-controls-are-statements-to-interceptors.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md) [277](277-opentelemetry-metrics-use-the-conventions-names.md)
- `outdated`: [116](116-code-files-rerun-after-versioned-migrations.md) [247](247-history-times-keep-the-order-migrations-ran-in.md)
- `Page`: [81](081-a-set-operations-members-keep-their-own-paging.md) [143](143-paging-arguments-out-of-range-are-errpaging.md) [176](176-ants-structs-have-camelcase-json-keys.md) [242](242-the-core-holds-every-name-its-methods-need.md) [321](321-a-page-of-a-table-is-in-the-order-of-its-key.md) [335](335-the-last-page-tells-the-total.md)
- `paging`: [165](165-sql-server-orders-only-where-it-counts.md) [171](171-after-pages-a-nullable-column-whose-order-places-its-nulls.md) [275](275-a-cursor-bounds-its-first-column.md) [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md) [320](320-a-cursor-names-the-ordering-it-is-from.md) [321](321-a-page-of-a-table-is-in-the-order-of-its-key.md) [335](335-the-last-page-tells-the-total.md)
- `panic`: [310](310-a-panic-inside-a-savepoint-is-rolled-back.md) [343](343-a-goroutine-that-ends-rolls-back.md)
- `parameters`: [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md) [325](325-a-case-of-bound-values-is-cast-on-postgresql.md)
- `parentKeys`: [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) [307](307-include-attaches-what-the-database-matched-by-collation.md)
- `partitions`: [72](072-partitions-are-not-migrations.md) [130](130-partitioning-is-part-of-the-table.md) [161](161-a-month-is-read-from-its-bounds.md)
- `Past`: [145](145-helpers-take-a-field-of-any-type.md) [235](235-sqlite-stores-what-its-own-functions-read.md) [268](268-date-predicates-use-a-clock-with-matching-precision.md) [270](270-date-predicates-refuse-unix-integer-columns.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md)
- `pg_dump`: [59](059-adopting-an-existing-database.md) [128](128-adopt-leaves-out-roles.md)
- `pgx`: [267](267-pgxext-runs-queries-on-pgx-itself.md) [280](280-a-statement-a-migration-made-stale-runs-again.md) [323](323-postgres-parameters-without-a-description.md) [325](325-a-case-of-bound-values-is-cast-on-postgresql.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md)
- `pgxext`: [71](071-dependencies-stay-out-of-the-root-package.md) [267](267-pgxext-runs-queries-on-pgx-itself.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md)
- `pivot`: [44](044-many-to-many.md) [64](064-through-relations-are-read-only-pivots.md) [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md)
- `placeholders`: [69](069-errors-carry-their-sql.md) [189](189-copies-of-a-grouped-expression-are-one-expression.md)
- `PlainValues`: [152](152-open-refuses-values-the-driver-cannot-take.md) [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md)
- `pointer`: [7](007-eq-with-a-nil-pointer.md) [87](087-an-embedded-field-must-be-a-struct-value.md)
- `pool`: [227](227-statements-name-their-table-for-spans-and-metrics.md) [277](277-opentelemetry-metrics-use-the-conventions-names.md)
- `postgres`: [26](026-feature-examples-run-on-postgresql-only.md) [43](043-database-specific-helpers.md) [49](049-postgresql-first.md) [50](050-three-layers-for-migrations.md) [72](072-partitions-are-not-migrations.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [114](114-an-identity-columns-default-is-not-ants-to-change.md) [137](137-stored-tsvector-columns-have-a-separate-match-helper.md) [158](158-drift-compares-two-explicit-serial-defaults.md) [161](161-a-month-is-read-from-its-bounds.md) [225](225-relation-subqueries-alias-by-depth.md) [263](263-include-sends-its-keys-as-one-array-on-postgresql.md) [265](265-changed-rows-of-one-model-share-an-update.md) [267](267-pgxext-runs-queries-on-pgx-itself.md) [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md) [280](280-a-statement-a-migration-made-stale-runs-again.md) [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [312](312-a-type-change-rebuilds-what-compares-the-column.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md)
- `Prepare`: [199](199-sql-server-defaults-dependents-and-identity.md) [276](276-what-reads-a-renamed-column-is-made-again.md)
- `primary-key`: [19](019-a-zero-generated-key-means-assign-one.md) [150](150-a-zero-key-nothing-fills-is-refused.md) [250](250-mysql-numbers-a-column-only-while-it-has-a-key.md) [330](330-numbers-become-uuids-by-their-value.md) [340](340-a-unique-column-can-be-the-key.md) [345](345-a-key-that-is-the-parents-is-not-generated.md)
- `probe`: [100](100-probes-are-named-after-their-model-in-the-plural.md) [101](101-probes-are-pinned.md) [217](217-a-probe-reaches-inside-a-json-column.md)
- `probes`: [4](004-conditions-are-not-tied-to-a-model.md) [18](018-wrong-model-detection.md) [21](021-configuration-runs-when-a-context-opens.md) [34](034-self-joins.md) [37](037-references-to-outer-queries.md) [231](231-probe-errors-name-the-call-and-the-fix.md)
- `Project`: [5](005-select-closures-run-client-side.md) [35](035-typed-expressions.md) [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) [189](189-copies-of-a-grouped-expression-are-one-expression.md)
- `PUT`: [111](111-a-replaced-entity-keeps-what-the-body-could-not-give.md) [322](322-update-on-a-table-writes-a-whole-entity.md) [342](342-a-new-key-beats-an-emptied-pointer.md)
- `qb`: [14](014-the-dialect-interface-exposes-an-internal-type.md) [62](062-the-statement-ast-is-public.md) [363](363-a-base-structs-filter-is-moved-to-the-models-table.md)
- `qb.Deferred`: [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [326](326-a-relation-condition-can-query-its-own-model.md)
- `qb.Secret`: [68](068-sensitive-values-are-wrapped-when-bound.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md)
- `Raw`: [24](024-raw-sql-arguments.md) [27](027-all-returns-t.md) [221](221-antvet-checks-raw-select-columns-against-the-models.md) [234](234-antvet-does-not-read-raw-sql.md)
- `raw-query`: [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md)
- `raw-sql`: [221](221-antvet-checks-raw-select-columns-against-the-models.md) [234](234-antvet-does-not-read-raw-sql.md)
- `RawFile`: [221](221-antvet-checks-raw-select-columns-against-the-models.md) [234](234-antvet-does-not-read-raw-sql.md)
- `read-back`: [186](186-insertmany-reads-back-what-the-database-fills.md) [252](252-a-write-and-its-read-back-are-one-transaction.md) [271](271-upsert-reads-an-insert-back-by-its-primary-key.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md)
- `read-write-split`: [48](048-replicas.md) [187](187-reads-that-serve-a-write-use-the-primary.md)
- `readonly`: [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [122](122-what-the-database-fills-is-read-back-by-key.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) [186](186-insertmany-reads-back-what-the-database-fills.md) [252](252-a-write-and-its-read-back-are-one-transaction.md)
- `RebuildTable`: [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) [295](295-a-rebuild-on-sqlite-stops-at-a-value-its-new-type-cannot-hold.md)
- `Recursive`: [36](036-derived-tables-keep-the-models-name.md) [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) [305](305-recursive-keeps-a-relations-own-conditions.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md)
- `RecursiveOne`: [305](305-recursive-keeps-a-relations-own-conditions.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md)
- `redacted`: [68](068-sensitive-values-are-wrapped-when-bound.md) [206](206-driver-error-text-is-value-free-by-default.md) [297](297-errors-print-a-sensitive-value-as-redacted.md)
- `reflection`: [87](087-an-embedded-field-must-be-a-struct-value.md) [185](185-an-unexported-embedded-struct-promotes-its-exported-fields.md)
- `RegisterErrors`: [74](074-dialects-state-their-differences.md) [349](349-a-drivers-error-is-read-in-one-place.md)
- `RegisterViolations`: [210](210-a-violation-names-its-constraint.md) [349](349-a-drivers-error-is-read-in-one-place.md)
- `relation-reconcile`: [30](030-tracking-follows-keys-not-addresses.md) [149](149-a-has-one-pointer-is-the-truth-about-its-row.md)
- `relation-slice`: [28](028-identity-and-relation-slices.md) [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) [332](332-an-address-means-the-row-it-holds.md)
- `relations`: [54](054-foreign-keys.md) [93](093-tracking-follows-what-a-save-wrote.md) [125](125-open-refuses-a-model-it-would-misread.md) [225](225-relation-subqueries-alias-by-depth.md) [273](273-a-save-refuses-to-lose-a-childs-values.md) [328](328-an-element-given-to-add-is-not-inserted-twice.md) [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md) [364](364-a-touch-moves-the-parents-version.md)
- `Reload`: [112](112-a-locking-read-puts-the-row-into-the-tracked-instance.md) [187](187-reads-that-serve-a-write-use-the-primary.md) [224](224-not-found-names-the-model-and-key.md)
- `Remove`: [40](040-soft-deletes-are-a-filter.md) [93](093-tracking-follows-what-a-save-wrote.md) [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [332](332-an-address-means-the-row-it-holds.md)
- `rename`: [55](055-renames.md) [82](082-a-rename-must-land-on-a-name-the-models-have.md) [94](094-migrations-keep-a-columns-dependents-working-while-it.md) [172](172-an-enum-value-renames-in-place.md) [276](276-what-reads-a-renamed-column-is-made-again.md)
- `Render`: [14](014-the-dialect-interface-exposes-an-internal-type.md) [126](126-a-migration-runs-as-it-says-or-not-at-all.md)
- `renumber`: [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [281](281-a-history-of-another-program-is-not-repaired.md)
- `repair`: [56](056-failure.md) [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [198](198-mysql-ddl-files-run-without-a-transaction.md) [281](281-a-history-of-another-program-is-not-repaired.md) [308](308-up-follows-search-path-and-failed-run-advice.md) [350](350-a-command-that-creates-nothing-needs-no-right-to-create.md)
- `repeatable`: [11](011-migration-model.md) [116](116-code-files-rerun-after-versioned-migrations.md) [247](247-history-times-keep-the-order-migrations-ran-in.md)
- `RepeatLimit`: [212](212-n-plus-one-warns-by-default-and-counts-reads.md) [286](286-the-n-plus-one-warning-leaves-out-ants-own-reads.md)
- `replaced-entity`: [111](111-a-replaced-entity-keeps-what-the-body-could-not-give.md) [341](341-a-save-goes-from-a-parent-to-what-it-holds.md)
- `replica`: [48](048-replicas.md) [187](187-reads-that-serve-a-write-use-the-primary.md)
- `reset`: [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [253](253-reset-drops-by-what-is-bound-to-what.md)
- `Resolve`: [101](101-probes-are-pinned.md) [217](217-a-probe-reaches-inside-a-json-column.md)
- `retry`: [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [233](233-a-retry-puts-back-what-was-tracked-before.md)
- `RETURNING`: [13](013-mariadb-shares-the-mysql-package.md) [122](122-what-the-database-fills-is-read-back-by-key.md) [186](186-insertmany-reads-back-what-the-database-fills.md) [207](207-outcome-reported-when-rows-finish.md) [252](252-a-write-and-its-read-back-are-one-transaction.md)
- `ROLLBACK`: [226](226-transaction-controls-are-statements-to-interceptors.md) [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md)
- `Rollback`: [57](057-drift-compares-what-the-server-stored.md) [70](070-dryrun-really-runs.md) [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [106](106-begin-inside-a-transaction-opens-a-savepoint.md)
- `rollback`: [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) [155](155-a-bound-transaction-settles-what-its-contexts-did.md) [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) [343](343-a-goroutine-that-ends-rolls-back.md)
- `round-trips`: [334](334-a-transaction-can-be-all-or-nothing.md) [335](335-the-last-page-tells-the-total.md) [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md) [348](348-only-postgresql-writes-many-rows-with-no-transaction.md)
- `rules`: [282](282-validate-checks-an-entity-before-any-write.md) [322](322-update-on-a-table-writes-a-whole-entity.md)
- `Runner`: [194](194-migration-support-is-made-of-replaceable-parts.md) [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [253](253-reset-drops-by-what-is-bound-to-what.md)
- `SameExpression`: [57](057-drift-compares-what-the-server-stored.md) [199](199-sql-server-defaults-dependents-and-identity.md)
- `SaveChanges`: [28](028-identity-and-relation-slices.md) [30](030-tracking-follows-keys-not-addresses.md) [31](031-failed-saves.md) [32](032-navigation-and-foreign-key-changes.md) [61](061-sessions-take-options.md) [63](063-savechanges-batches-inserts.md) [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [92](092-tracked-values-compare-as-stored.md) [93](093-tracking-follows-what-a-save-wrote.md) [96](096-a-forced-update-stamps-updatedat.md) [110](110-a-version-the-application-sets-is-the-one-checked.md) [111](111-a-replaced-entity-keeps-what-the-body-could-not-give.md) [123](123-an-after-hooks-edit-is-a-change-to-save.md) [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) [148](148-a-query-with-computed-fields-stays-tracked.md) [149](149-a-has-one-pointer-is-the-truth-about-its-row.md) [153](153-changes-saved-through-another-context-are-reported-by-antvet.md) [156](156-scoped-relation-saves-apply-target-eq-values.md) [208](208-writes-by-key-carry-the-models-filters.md) [265](265-changed-rows-of-one-model-share-an-update.md) [266](266-writes-by-shape-and-comparisons-in-one-allocation.md) [272](272-relations-filter-the-join-model.md) [273](273-a-save-refuses-to-lose-a-childs-values.md) [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md) [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [306](306-mysql-batches-rows-with-generated-keys.md) [310](310-a-panic-inside-a-savepoint-is-rolled-back.md) [318](318-a-save-loses-no-edit-and-blanks-no-linked-row.md) [324](324-include-splits-its-keys-by-the-values-a-statement-binds.md) [327](327-values-with-hidden-state-are-copied-through-value-and-scan.md) [328](328-an-element-given-to-add-is-not-inserted-twice.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) [334](334-a-transaction-can-be-all-or-nothing.md) [341](341-a-save-goes-from-a-parent-to-what-it-holds.md) [342](342-a-new-key-beats-an-emptied-pointer.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md) [360](360-a-hook-that-changes-a-relation-mid-save-is-refused.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md) [364](364-a-touch-moves-the-parents-version.md)
- `savepoint`: [31](031-failed-saves.md) [61](061-sessions-take-options.md) [106](106-begin-inside-a-transaction-opens-a-savepoint.md) [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) [154](154-the-ctx-carries-the-transaction.md) [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) [310](310-a-panic-inside-a-savepoint-is-rolled-back.md) [334](334-a-transaction-can-be-all-or-nothing.md) [343](343-a-goroutine-that-ends-rolls-back.md) [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md)
- `scan`: [25](025-scanning.md) [160](160-sqlite-time-aggregates-read-text.md) [267](267-pgxext-runs-queries-on-pgx-itself.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md)
- `Scanner`: [42](042-converters-are-scanner-and-valuer.md) [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md) [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md) [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md)
- `schema`: [16](016-test-schema-is-hand-written.md) [50](050-three-layers-for-migrations.md) [308](308-up-follows-search-path-and-failed-run-advice.md)
- `schema-diff`: [82](082-a-rename-must-land-on-a-name-the-models-have.md) [172](172-an-enum-value-renames-in-place.md)
- `schema.Dialect`: [50](050-three-layers-for-migrations.md) [194](194-migration-support-is-made-of-replaceable-parts.md)
- `SchemaOf`: [66](066-several-models-can-share-a-table.md) [117](117-the-migrate-program-takes-the-applications-options.md)
- `scope`: [163](163-includejoined-applies-the-relations-own-conditions.md) [305](305-recursive-keeps-a-relations-own-conditions.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md)
- `script`: [144](144-script-stops-before-a-go-migration.md) [195](195-migrations-run-on-every-database.md) [198](198-mysql-ddl-files-run-without-a-transaction.md) [199](199-sql-server-defaults-dependents-and-identity.md)
- `secure.Value`: [95](095-in-means-eq-and-other-value-rules.md) [109](109-numbers-inside-an-interface-read-as-json-number.md) [327](327-values-with-hidden-state-are-copied-through-value-and-scan.md) [338](338-an-encrypted-column-is-looked-up-by-equal-ciphertext.md)
- `security`: [208](208-writes-by-key-carry-the-models-filters.md) [336](336-a-transaction-carries-settings-from-the-context.md) [338](338-an-encrypted-column-is-looked-up-by-equal-ciphertext.md)
- `Select`: [5](005-select-closures-run-client-side.md) [9](009-owner-review-of-step-1.md) [136](136-an-outer-joins-side-reads-what-only-the-driver-converts.md)
- `self-read`: [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) [333](333-a-write-reads-the-rows-as-they-were.md)
- `Sensitive`: [68](068-sensitive-values-are-wrapped-when-bound.md) [206](206-driver-error-text-is-value-free-by-default.md) [224](224-not-found-names-the-model-and-key.md) [285](285-sensitive-keys-are-hidden-where-they-are-bound.md) [297](297-errors-print-a-sensitive-value-as-redacted.md) [300](300-development-logs-show-one-line-of-sql.md)
- `sequence`: [73](073-drift-compares-what-models-declare.md) [158](158-drift-compares-two-explicit-serial-defaults.md) [188](188-load-keeps-generated-keys-ahead.md)
- `serial`: [114](114-an-identity-columns-default-is-not-ants-to-change.md) [158](158-drift-compares-two-explicit-serial-defaults.md)
- `serialization-failure`: [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [233](233-a-retry-puts-back-what-was-tracked-before.md)
- `Session`: [29](029-sessions.md) [61](061-sessions-take-options.md) [120](120-the-root-does-not-track-and-a-session-does.md) [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) [148](148-a-query-with-computed-fields-stays-tracked.md) [153](153-changes-saved-through-another-context-are-reported-by-antvet.md) [154](154-the-ctx-carries-the-transaction.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md)
- `Set`: [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [240](240-bulk-writes-validate-by-default.md) [242](242-the-core-holds-every-name-its-methods-need.md)
- `SET NOT NULL`: [131](131-a-foreign-key-column-follows-its-target.md) [183](183-unique-not-null-column-defers-not-null-until-filled.md)
- `SetExpr`: [200](200-an-enum-is-cast-only-where-it-is-a-type.md) [333](333-a-write-reads-the-rows-as-they-were.md)
- `shape-cache`: [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [266](266-writes-by-shape-and-comparisons-in-one-allocation.md)
- `shared-key`: [341](341-a-save-goes-from-a-parent-to-what-it-holds.md) [345](345-a-key-that-is-the-parents-is-not-generated.md)
- `SkipLocked`: [335](335-the-last-page-tells-the-total.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md)
- `slice`: [152](152-open-refuses-values-the-driver-cannot-take.md) [341](341-a-save-goes-from-a-parent-to-what-it-holds.md)
- `slices.Delete`: [292](292-a-mark-belongs-to-the-row-not-to-its-address.md) [332](332-an-address-means-the-row-it-holds.md) [341](341-a-save-goes-from-a-parent-to-what-it-holds.md)
- `Snapshot`: [11](011-migration-model.md) [28](028-identity-and-relation-slices.md) [57](057-drift-compares-what-the-server-stored.md) [82](082-a-rename-must-land-on-a-name-the-models-have.md) [92](092-tracked-values-compare-as-stored.md) [108](108-kept-sql-by-shape-unboxed-keys-compact-snapshots-and.md) [264](264-tracked-rows-get-entries-when-something-asks-for-one.md)
- `snapshot`: [123](123-an-after-hooks-edit-is-a-change-to-save.md) [127](127-commands-refuse-to-guess-which-migration-is-meant.md) [177](177-drift-names-what-it-compared.md) [201](201-diff-writes-no-file-when-there-is-nothing-to-run.md) [327](327-values-with-hidden-state-are-copied-through-value-and-scan.md)
- `soft-delete`: [40](040-soft-deletes-are-a-filter.md) [80](080-every-write-moves-the-version-on.md) [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) [124](124-a-conflict-target-repeats-a-partial-indexs-predicate.md) [151](151-deletedat-is-a-time-or-null-in-json.md) [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) [272](272-relations-filter-the-join-model.md) [337](337-one-merge-action-picks-by-case.md)
- `Split`: [162](162-a-failed-migration-names-its-statement.md) [236](236-adopt-leaves-out-what-drops-tables.md) [237](237-go-lines-run-as-sql-servers-tools-run-them.md) [245](245-changes-that-refuse-a-transaction-get-their-own-file.md) [251](251-a-migration-file-runs-one-statement-at-a-time.md)
- `SQL-Server`: [38](038-bulk-writes.md) [337](337-one-merge-action-picks-by-case.md)
- `sql.Null`: [51](051-modeling-added-for-migrations.md) [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) [317](317-a-value-fits-the-column-ant-made-for-it.md) [353](353-a-required-column-is-read-as-a-nullable-one.md)
- `SQLite`: [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md) [235](235-sqlite-stores-what-its-own-functions-read.md)
- `sqlite`: [76](076-one-clock-for-times-without-a-zone.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [118](118-a-sqlite-dsn-says-whether-foreign-keys-are-on.md) [159](159-a-sqlite-dsn-names-its-lock-behavior.md) [160](160-sqlite-time-aggregates-read-text.md) [164](164-explain-reads-each-databases-plan-statement.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md) [170](170-insertfrom-takes-a-conflict-clause.md) [195](195-migrations-run-on-every-database.md) [197](197-sqlite-rebuilds-a-table-for-what-alter-cannot-change.md) [201](201-diff-writes-no-file-when-there-is-nothing-to-run.md) [265](265-changed-rows-of-one-model-share-an-update.md) [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md) [295](295-a-rebuild-on-sqlite-stops-at-a-value-its-new-type-cannot-hold.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md) [333](333-a-write-reads-the-rows-as-they-were.md)
- `sqlserver`: [76](076-one-clock-for-times-without-a-zone.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [88](088-sql-server-recurses-with-union-all-and-a-path-of-keys.md) [164](164-explain-reads-each-databases-plan-statement.md) [165](165-sql-server-orders-only-where-it-counts.md) [195](195-migrations-run-on-every-database.md) [199](199-sql-server-defaults-dependents-and-identity.md) [237](237-go-lines-run-as-sql-servers-tools-run-them.md) [238](238-sql-server-refuses-a-self-reference-that-cascades.md) [239](239-a-value-binds-as-what-its-column-holds.md) [251](251-a-migration-file-runs-one-statement-at-a-time.md) [276](276-what-reads-a-renamed-column-is-made-again.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md)
- `SQLState`: [45](045-errors-are-classified-not-wrapped.md) [206](206-driver-error-text-is-value-free-by-default.md) [209](209-mysql-data-errors-and-lock-wait-timeouts.md) [280](280-a-statement-a-migration-made-stale-runs-again.md) [349](349-a-drivers-error-is-read-in-one-place.md)
- `squash`: [58](058-squashing-needs-no-coordination.md) [309](309-migrations-in-folders-run-in-place.md)
- `stability`: [62](062-the-statement-ast-is-public.md) [230](230-the-core-query-api-changes-only-by-addition.md)
- `Statement`: [70](070-dryrun-really-runs.md) [227](227-statements-name-their-table-for-spans-and-metrics.md)
- `status`: [129](129-status-check-fails-a-deploy-gate.md) [180](180-one-kind-tells-a-handler-what-an-error-is.md) [261](261-up-refuses-tables-it-has-no-record-of.md) [281](281-a-history-of-another-program-is-not-repaired.md)
- `step-1`: [8](008-step-1-file-count.md) [9](009-owner-review-of-step-1.md)
- `subquery`: [37](037-references-to-outer-queries.md) [38](038-bulk-writes.md) [83](083-antvet-judges-only-what-it-can-see.md) [165](165-sql-server-orders-only-where-it-counts.md) [175](175-antvet-follows-a-query-built-up-in-a-variable.md) [225](225-relation-subqueries-alias-by-depth.md) [311](311-correlated-subqueries-follow-the-outer-alias.md) [326](326-a-relation-condition-can-query-its-own-model.md)
- `Sum`: [190](190-arithmetic-on-integers-stays-integer.md) [205](205-a-decimal-compared-with-an-expression-is-cast-to-numeric-on-sqlite.md)
- `SumOf`: [145](145-helpers-take-a-field-of-any-type.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md)
- `SumRelated`: [243](243-a-filter-may-read-through-relations.md) [333](333-a-write-reads-the-rows-as-they-were.md)
- `Table`: [152](152-open-refuses-values-the-driver-cannot-take.md) [227](227-statements-name-their-table-for-spans-and-metrics.md) [321](321-a-page-of-a-table-is-in-the-order-of-its-key.md) [322](322-update-on-a-table-writes-a-whole-entity.md) [355](355-a-method-of-table-compiles-where-it-is-called.md)
- `TableName`: [223](223-default-names-follow-go-initialisms-and-generic-models-drop-package-paths.md) [316](316-open-refuses-models-written-for-another-tool.md)
- `tags`: [125](125-open-refuses-a-model-it-would-misread.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md)
- `templates`: [298](298-antnew-writes-a-project-and-pins-no-versions.md) [315](315-antnew-projects-are-laid-out-by-layer.md)
- `tenant`: [39](039-global-filters-are-lazy.md) [203](203-wide-joins-filter-a-derived-table.md) [208](208-writes-by-key-carry-the-models-filters.md) [336](336-a-transaction-carries-settings-from-the-context.md) [361](361-hooks-of-several-embedded-structs-each-run.md) [363](363-a-base-structs-filter-is-moved-to-the-models-table.md)
- `terminal-call`: [18](018-wrong-model-detection.md) [37](037-references-to-outer-queries.md)
- `testing`: [213](213-anttest-fails-a-test-on-diagnostics.md) [256](256-a-session-is-a-diagnostics-scope-of-its-own.md) [343](343-a-goroutine-that-ends-rolls-back.md) [351](351-what-a-program-does-with-migrations-is-a-function.md)
- `text`: [168](168-ids-uuidv7-makes-a-uuid-of-any-16-byte-type.md) [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md)
- `time`: [1](001-ant-ordered-replaces-cmp-ordered.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [92](092-tracked-values-compare-as-stored.md) [160](160-sqlite-time-aggregates-read-text.md) [196](196-column-types-per-database.md) [235](235-sqlite-stores-what-its-own-functions-read.md) [260](260-mysql-stores-the-zero-time-as-the-first-of-january-of-year-one.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md)
- `time-zone`: [76](076-one-clock-for-times-without-a-zone.md) [268](268-date-predicates-use-a-clock-with-matching-precision.md) [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md)
- `timestamp`: [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md)
- `timestamps`: [25](025-scanning.md) [41](041-automatic-timestamps.md) [182](182-modelled-join-tables-get-pair-unique-and-full-rows.md) [193](193-insertfrom-fills-maintained-columns.md) [216](216-unix-milliseconds.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md)
- `Today`: [270](270-date-predicates-refuse-unix-integer-columns.md) [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md)
- `Toggle`: [44](044-many-to-many.md) [272](272-relations-filter-the-join-model.md)
- `token`: [122](122-what-the-database-fills-is-read-back-by-key.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md)
- `Touch`: [63](063-savechanges-batches-inserts.md) [364](364-a-touch-moves-the-parents-version.md)
- `tracing`: [97](097-spans-name-the-database-the-dialect-talks-to.md) [207](207-outcome-reported-when-rows-finish.md)
- `tracker`: [29](029-sessions.md) [99](099-a-retried-attempt-leaves-nothing-in-the-tracker.md) [121](121-a-rollback-forgets-what-its-transaction-began-tracking.md) [153](153-changes-saved-through-another-context-are-reported-by-antvet.md) [155](155-a-bound-transaction-settles-what-its-contexts-did.md) [233](233-a-retry-puts-back-what-was-tracked-before.md) [264](264-tracked-rows-get-entries-when-something-asks-for-one.md)
- `TrackGraph`: [96](096-a-forced-update-stamps-updatedat.md) [273](273-a-save-refuses-to-lose-a-childs-values.md) [341](341-a-save-goes-from-a-parent-to-what-it-holds.md)
- `tracking`: [6](006-return-shapes-and-tracking.md) [142](142-chunk-lets-go-of-a-group-that-has-nothing-to-save.md) [148](148-a-query-with-computed-fields-stays-tracked.md) [166](166-find-reads-the-row-after-a-bulk-delete.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md)
- `transaction`: [22](022-inserts-run-one-statement-per-row.md) [47](047-hooks-run-inside-the-write.md) [56](056-failure.md) [226](226-transaction-controls-are-statements-to-interceptors.md) [251](251-a-migration-file-runs-one-statement-at-a-time.md) [252](252-a-write-and-its-read-back-are-one-transaction.md) [255](255-useexecutor-joins-a-transaction-through-any-handle.md) [257](257-a-rollback-after-its-context-ended-is-not-a-failed-rollback.md) [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md) [347](347-with-pgxext-begin-goes-with-the-first-statement.md) [348](348-only-postgresql-writes-many-rows-with-no-transaction.md)
- `transactions`: [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [167](167-sqlite-row-locks-in-a-transaction-that-holds-the-write-lock.md)
- `trigger`: [122](122-what-the-database-fills-is-read-back-by-key.md) [306](306-mysql-batches-rows-with-generated-keys.md) [348](348-only-postgresql-writes-many-rows-with-no-transaction.md)
- `Tx`: [2](002-tx-is-a-generic-method-on-context.md) [106](106-begin-inside-a-transaction-opens-a-savepoint.md) [154](154-the-ctx-carries-the-transaction.md) [242](242-the-core-holds-every-name-its-methods-need.md) [310](310-a-panic-inside-a-savepoint-is-rolled-back.md) [334](334-a-transaction-can-be-all-or-nothing.md) [343](343-a-goroutine-that-ends-rolls-back.md)
- `Type`: [131](131-a-foreign-key-column-follows-its-target.md) [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md)
- `Types`: [194](194-migration-support-is-made-of-replaceable-parts.md) [196](196-column-types-per-database.md)
- `uint`: [138](138-a-uint64-column-on-postgresql-is-numeric.md) [317](317-a-value-fits-the-column-ant-made-for-it.md)
- `Unfiltered`: [23](023-guarding-bulk-writes.md) [241](241-a-name-says-what-it-lifts-runs-and-closes.md) [339](339-a-rename-is-rewritten-by-a-tool.md)
- `Union`: [36](036-derived-tables-keep-the-models-name.md) [81](081-a-set-operations-members-keep-their-own-paging.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md) [356](356-a-row-lock-that-would-hold-nothing-is-refused.md)
- `unique`: [149](149-a-has-one-pointer-is-the-truth-about-its-row.md) [183](183-unique-not-null-column-defers-not-null-until-filled.md) [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md) [265](265-changed-rows-of-one-model-share-an-update.md) [338](338-an-encrypted-column-is-looked-up-by-equal-ciphertext.md) [340](340-a-unique-column-can-be-the-key.md)
- `unit-of-work`: [29](029-sessions.md) [61](061-sessions-take-options.md) [120](120-the-root-does-not-track-and-a-session-does.md)
- `UnixMilli`: [216](216-unix-milliseconds.md) [270](270-date-predicates-refuse-unix-integer-columns.md)
- `UnixTime`: [92](092-tracked-values-compare-as-stored.md) [95](095-in-means-eq-and-other-value-rules.md) [216](216-unix-milliseconds.md) [270](270-date-predicates-refuse-unix-integer-columns.md)
- `unlink`: [30](030-tracking-follows-keys-not-addresses.md) [32](032-navigation-and-foreign-key-changes.md) [149](149-a-has-one-pointer-is-the-truth-about-its-row.md) [342](342-a-new-key-beats-an-emptied-pointer.md) [362](362-a-partly-loaded-relation-loses-rows-as-a-whole-one-does.md)
- `untyped`: [344](344-the-work-is-not-generic.md) [354](354-a-package-that-names-the-context-compiles-little.md)
- `up`: [126](126-a-migration-runs-as-it-says-or-not-at-all.md) [261](261-up-refuses-tables-it-has-no-record-of.md) [281](281-a-history-of-another-program-is-not-repaired.md) [308](308-up-follows-search-path-and-failed-run-advice.md)
- `Update`: [23](023-guarding-bulk-writes.md) [38](038-bulk-writes.md) [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [240](240-bulk-writes-validate-by-default.md) [322](322-update-on-a-table-writes-a-whole-entity.md) [333](333-a-write-reads-the-rows-as-they-were.md)
- `UPDATE FROM`: [265](265-changed-rows-of-one-model-share-an-update.md) [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md) [289](289-a-save-that-missed-a-row-runs-again-row-by-row.md)
- `UpdatedAt`: [41](041-automatic-timestamps.md) [80](080-every-write-moves-the-version-on.md) [96](096-a-forced-update-stamps-updatedat.md) [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) [103](103-an-upserts-update-stamps-updatedat.md) [111](111-a-replaced-entity-keeps-what-the-body-could-not-give.md) [216](216-unix-milliseconds.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) [357](357-a-null-managed-timestamp-needs-a-backfill.md) [364](364-a-touch-moves-the-parents-version.md)
- `UpdateMany`: [89](089-one-column-one-value.md) [98](098-an-explicit-write-refuses-the-columns-ant-keeps.md) [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [240](240-bulk-writes-validate-by-default.md) [265](265-changed-rows-of-one-model-share-an-update.md) [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md) [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md) [348](348-only-postgresql-writes-many-rows-with-no-transaction.md) [358](358-antvet-judges-the-columns-a-write-names.md)
- `upgrade`: [135](135-a-column-ant-made-for-an-earlier-default-is-converted-as-ant-stored-it.md) [339](339-a-rename-is-rewritten-by-a-tool.md)
- `Upsert`: [47](047-hooks-run-inside-the-write.md) [75](075-generated-values-without-returning.md) [80](080-every-write-moves-the-version-on.md) [85](085-mysql-reads-the-table-it-writes-through-a-derived-table.md) [89](089-one-column-one-value.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [103](103-an-upserts-update-stamps-updatedat.md) [123](123-an-after-hooks-edit-is-a-change-to-save.md) [124](124-a-conflict-target-repeats-a-partial-indexs-predicate.md) [157](157-insert-validation-leaves-zero-default-fields-to-the-database.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [208](208-writes-by-key-carry-the-models-filters.md) [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) [271](271-upsert-reads-an-insert-back-by-its-primary-key.md) [291](291-an-upserts-conditions-are-read-before-its-update.md) [333](333-a-write-reads-the-rows-as-they-were.md) [358](358-antvet-judges-the-columns-a-write-names.md)
- `upsert`: [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [170](170-insertfrom-takes-a-conflict-clause.md) [252](252-a-write-and-its-read-back-are-one-transaction.md)
- `UseConn`: [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [336](336-a-transaction-carries-settings-from-the-context.md)
- `UseTx`: [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [141](141-a-statement-inside-an-each-loop-on-one-connection-is-refused.md) [255](255-useexecutor-joins-a-transaction-through-any-handle.md) [336](336-a-transaction-carries-settings-from-the-context.md)
- `utc`: [41](041-automatic-timestamps.md) [76](076-one-clock-for-times-without-a-zone.md) [84](084-every-time-is-bound-in-utc-where-columns-keep-no-zone.md) [192](192-mysql-data-source-locations-use-a-fixed-utc-clock.md) [268](268-date-predicates-use-a-clock-with-matching-precision.md) [284](284-today-is-the-utc-date-on-mysql-and-mariadb.md) [303](303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md) [304](304-a-date-is-the-day-a-time-shows-on-every-database.md)
- `UTCTimes`: [74](074-dialects-state-their-differences.md) [76](076-one-clock-for-times-without-a-zone.md)
- `uuid`: [131](131-a-foreign-key-column-follows-its-target.md) [145](145-helpers-take-a-field-of-any-type.md) [150](150-a-zero-key-nothing-fills-is-refused.md) [168](168-ids-uuidv7-makes-a-uuid-of-any-16-byte-type.md) [179](179-time-ordered-ids-increase-within-a-millisecond.md) [196](196-column-types-per-database.md) [312](312-a-type-change-rebuilds-what-compares-the-column.md) [330](330-numbers-become-uuids-by-their-value.md)
- `Validate`: [47](047-hooks-run-inside-the-write.md) [157](157-insert-validation-leaves-zero-default-fields-to-the-database.md) [240](240-bulk-writes-validate-by-default.md) [274](274-a-hook-with-another-signature-is-refused.md) [282](282-validate-checks-an-entity-before-any-write.md) [361](361-hooks-of-several-embedded-structs-each-run.md)
- `ValidationError`: [181](181-a-validation-error-names-the-json-field-and-check-audits-stored-rows.md) [240](240-bulk-writes-validate-by-default.md) [282](282-validate-checks-an-entity-before-any-write.md)
- `Valuer`: [258](258-netip-values-convert-as-text-where-the-driver-converts-nothing.md) [294](294-a-cursor-holds-a-value-in-a-form-that-gives-it-back.md)
- `valuer`: [42](042-converters-are-scanner-and-valuer.md) [92](092-tracked-values-compare-as-stored.md)
- `VALUES`: [265](265-changed-rows-of-one-model-share-an-update.md) [279](279-a-table-named-like-a-type-is-read-for-its-columns-types.md)
- `Values`: [200](200-an-enum-is-cast-only-where-it-is-a-type.md) [313](313-an-enum-on-a-slice-is-an-array-of-the-enum.md)
- `varbinary`: [239](239-a-value-binds-as-what-its-column-holds.md) [317](317-a-value-fits-the-column-ant-made-for-it.md)
- `varchar`: [196](196-column-types-per-database.md) [262](262-a-key-innodb-cannot-hold-is-refused-by-diff.md)
- `version`: [80](080-every-write-moves-the-version-on.md) [90](090-merge-keeps-what-other-writes-keep.md) [91](091-an-upsert-checks-a-copys-version-on-mysql-and-mariadb.md) [93](093-tracking-follows-what-a-save-wrote.md) [102](102-updatemany-keeps-what-a-bulk-update-keeps.md) [110](110-a-version-the-application-sets-is-the-one-checked.md) [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) [140](140-an-update-that-changed-nothing-is-checked-against-the-row.md) [193](193-insertfrom-fills-maintained-columns.md) [291](291-an-upserts-conditions-are-read-before-its-update.md) [331](331-a-rollback-puts-back-what-the-save-wrote-to-memory.md) [364](364-a-touch-moves-the-parents-version.md)
- `versions`: [11](011-migration-model.md) [309](309-migrations-in-folders-run-in-place.md)
- `warning`: [52](052-new-not-null-columns-fill-existing-rows.md) [55](055-renames.md) [244](244-a-column-that-becomes-required-fills-null.md) [246](246-migrations-say-what-they-lock-and-do-not-queue.md) [330](330-numbers-become-uuids-by-their-value.md)
- `Where`: [18](018-wrong-model-detection.md) [37](037-references-to-outer-queries.md) [65](065-scoped-relations-use-the-same-filter-path.md) [156](156-scoped-relation-saves-apply-target-eq-values.md) [163](163-includejoined-applies-the-relations-own-conditions.md) [305](305-recursive-keeps-a-relations-own-conditions.md) [314](314-a-relations-condition-is-built-once-its-models-are-configured.md) [326](326-a-relation-condition-can-query-its-own-model.md)
- `Wipe`: [202](202-ensuredeleted-drops-children-first-and-wipe-runs-on-one-connection.md) [253](253-reset-drops-by-what-is-bound-to-what.md)
- `With`: [148](148-a-query-with-computed-fields-stays-tracked.md) [319](319-derived-queries-read-computed-columns-and-recursive-its-keys.md)
- `WithConflict`: [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [124](124-a-conflict-target-repeats-a-partial-indexs-predicate.md) [170](170-insertfrom-takes-a-conflict-clause.md) [204](204-an-upsert-on-a-discriminated-model-updates-only-its-own-kind.md) [229](229-upsert-and-merge-keep-soft-deletes-and-kinds.md) [291](291-an-upserts-conditions-are-read-before-its-update.md) [346](346-a-bulk-write-of-one-statement-opens-no-transaction.md)
- `WithConvention`: [67](067-naming-and-conventions-are-global.md) [117](117-the-migrate-program-takes-the-applications-options.md) [221](221-antvet-checks-raw-select-columns-against-the-models.md)
- `WithLogger`: [46](046-interceptors.md) [61](061-sessions-take-options.md)
- `WithNaming`: [67](067-naming-and-conventions-are-global.md) [117](117-the-migrate-program-takes-the-applications-options.md) [221](221-antvet-checks-raw-select-columns-against-the-models.md) [228](228-naming-callbacks-receive-the-default-name.md)
- `WithoutAutoTx`: [31](031-failed-saves.md) [63](063-savechanges-batches-inserts.md)
- `WithReplicas`: [48](048-replicas.md) [61](061-sessions-take-options.md) [187](187-reads-that-serve-a-write-use-the-primary.md)
- `WithRetry`: [31](031-failed-saves.md) [280](280-a-statement-a-migration-made-stale-runs-again.md)
- `WithTracking`: [29](029-sessions.md) [61](061-sessions-take-options.md) [79](079-a-tracking-context-serves-one-operation-at-a-time.md) [120](120-the-root-does-not-track-and-a-session-does.md)
- `writeonly`: [139](139-a-field-can-not-ask-for-two-things-ant-can-not-both-do.md) [322](322-update-on-a-table-writes-a-whole-entity.md)
- `wsl_v5`: [77](077-layout-is-enforced-by-tools.md) [191](191-ci-runs-vet-before-the-rest.md)
- `zero-value`: [19](019-a-zero-generated-key-means-assign-one.md) [52](052-new-not-null-columns-fill-existing-rows.md) [119](119-an-upserts-update-writes-the-zero-a-default-field-holds.md) [147](147-a-projection-reads-null-into-a-plain-field-as-zero.md) [150](150-a-zero-key-nothing-fills-is-refused.md) [157](157-insert-validation-leaves-zero-default-fields-to-the-database.md) [178](178-a-zero-key-names-a-generator-of-its-own-type.md) [183](183-unique-not-null-column-defers-not-null-until-filled.md)

<!-- end of index -->
