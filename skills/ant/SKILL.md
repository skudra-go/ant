---
name: ant
description: Writes, reviews and debugs Go code that uses ant (github.com/skudra-go/ant), a typed ORM where columns are field pointers such as &Users.Age instead of strings. Use it whenever a Go file imports github.com/skudra-go/ant, a go.mod requires it, or the user mentions ant models, ant.Table, ant.Fields, SaveChanges, ant migrations or anttest. ant is not GORM, Bun or ent, and their APIs do not work here.
---

# Writing Go with ant

ant is a Go ORM. Models are plain structs, and there is no code generation. Columns are
pointers into a field probe, a copy of the struct that never holds data: after
`var Users = ant.Fields[User]()`, `&Users.Age` names the `age` column. It needs Go 1.27
or later, for generic methods.

Your training data probably has little or no ant in it. **Do not guess from GORM, Bun,
ent or sqlx.** Calls such as `db.Where("age > ?", 18)`, `Preload("Posts")`,
`AutoMigrate`, `db.Model(&u).Updates(...)` or `First(&u)` do not exist. When you are
unsure of a name, check before you write it:

- `go doc github.com/skudra-go/ant <Name>`, or `go doc github.com/skudra-go/ant.Query`
  for a type's methods. This matches the version in the user's `go.mod`.
- <https://antorm.dev/llms.txt> lists every docs page as Markdown, and
  <https://antorm.dev/llms-full.txt> is all of them in one file. Fetch the page for
  the feature you are using.
- The feature tests in the ant repo, `tests/features/<section>/`, are small,
  runnable examples of every feature.

## The shape of an ant program

```go
type User struct {
	ant.Base // ID int64, CreatedAt, UpdatedAt; optional
	Name     string
	Email    string `ant:"unique"`
	Age      int
	Bio      *string // nullable
	Posts    []Post  // a relation: one-to-many through Post.UserID
}

type Post struct {
	ant.Base
	UserID    int64
	Title     string
	Published bool
	User      *User // a relation: many-to-one through Post.UserID
}

// The database: embeds ant.Context and holds one ant.Table per model. Tables
// can also sit in an embedded or named struct field that groups a domain's
// tables. A Table field must be exported, and neither a Table, a group nor
// ant.Context can be a pointer.
type AppDB struct {
	ant.Context
	Users ant.Table[User]
	Posts ant.Table[Post]
}

// Probes: one per model, at package level. &Users.Age names the users.age column.
var (
	Users = ant.Fields[User]()
	Posts = ant.Fields[Post]()
)
```

```go
db, err := ant.Open[AppDB](ctx, postgres.Dialect, dsn)
if err != nil {
	return err
}

defer db.Close()

adults, err := db.Users.
	Where(ant.Gt(&Users.Age, 18)).
	Include(&Users.Posts).
	OrderBy(&Users.Name).
	Limit(10).
	All(ctx)
```

- `ant.Open` fills in every `ant.Table` field and fails at startup if a model can't
  be mapped: an unknown tag key, two fields on one column, a relation with no
  foreign key, or `[]*Post` where `[]Post` is meant. It reports every broken model
  at once, and each error says what to write instead: GORM's `primaryKey`,
  `size:100` and `column:name` are refused with ant's equivalent. Open once per
  process, as `ant.Open[AppDB]`, never `ant.Open[*AppDB]`. Never construct `AppDB`
  yourself.
- The application imports the driver: `_ "github.com/jackc/pgx/v5/stdlib"` for
  PostgreSQL, `_ "modernc.org/sqlite"`, `_ "github.com/go-sql-driver/mysql"` or
  `_ "github.com/microsoft/go-mssqldb"`. With pgx, also importing
  `_ "github.com/skudra-go/ant/dialect/postgres/pgxext"` makes reads and saves
  faster and changes nothing else.
- Dialects: `postgres.Dialect`, `mysql.Dialect`, `mysql.MariaDB`, `sqlite.Dialect`,
  `sqlserver.Dialect`, from `github.com/skudra-go/ant/dialect/<name>`.
- DSN settings that matter: MySQL and MariaDB need `parseTime=true`
  and a fixed UTC `loc`. Omit `loc` to use the driver's UTC default.
  `ant.Open` refuses `loc=Local` even on a UTC host. It also refuses
  locations with seasonal offsets, such as `loc=Europe%2FLondon`.
  SQLite wants
  `_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate`,
  and `ant.Open` refuses a DSN that does not set all three. The driver's
  `_busy_timeout` / `_timeout` shorthand is also accepted; empty values are not
  choices. `foreign_keys(0)`, `busy_timeout(0)`, and `_txlock=deferred` are
  explicit opt-outs.

## Columns are field pointers

Every place that names a column takes `&Probe.Field`, never a string. The compiler
checks the field name and that the value has the field's type:

```go
db.Users.Where(ant.Eq(&Users.Name, "Ada"))     // fine
db.Users.Where(ant.Gt(&Users.Age, 18))         // fine: 18 is an int, like Age
db.Users.Where(ant.Eq(&Users.Bio, nil))        // IS NULL
db.Posts.Where(ant.Eq(&Posts.Published, true)) // each model has its own probe
```

Mistakes the compiler can't see, which return an error when the query runs:

- A pointer from another model's probe: `db.Posts.Where(ant.Gt(&Users.Age, 18))`
  gives `ant.ErrWrongModel`. In a join, conditions on either model are fine.
- A pointer that isn't from a probe, such as `&age` or `&user.Age`, gives
  `ant.ErrNotProbe`. Probes are only for naming columns; they never hold data.
- A key of the wrong type: `db.Users.Find(ctx, "1")` gives `ant.ErrKeyType`.

Calls that take columns of mixed types take `ant.FieldRef`, made with
`ant.F(&Users.Name)`.

A field pointer reaches inside an `ant.JSON[T]` column through its `V`, and names
the value at its `json` keys, read as its Go type on every database: numbers and
times compare and sort as numbers and times. It works in conditions, `Col`,
`OrderBy`, `GroupBy`, aggregates, `Pluck` and `Into`; it is never written, so
`Set`, `Inc`, `Omit`, `ant.F` and `Configure` refuse it with `ant.ErrJSONPath`.
A missing key and a JSON null are both `NULL`; `ant.JSONHas` asks if the key is
there. A type that writes its own JSON (a decimal, a uuid) is text: `Eq` and `In`
work, `Gt`/`Lt`/`Between` are refused. `After` cannot order by such a probe; `Page`
and `Chunk` can. A json key with `<`, `>`, `&` or a leading `-` is refused. An object, array or map inside is for the JSON conditions and `IsNull`;
read a map's key with `ant.JSONText`:

```go
type Meta struct {
	Address struct {
		City string `json:"city"`
	} `json:"address"`
	Level int      `json:"level"`
	Tags  []string `json:"tags"`
}

type Account struct {
	ID   int64
	Meta ant.JSON[Meta]
}

var Accounts = ant.Fields[Account]()

// accounts is a Table[Account] field of the database struct.
func vips(ctx context.Context, accounts *ant.Table[Account]) ([]string, error) {
	return ant.Pluck(ctx, accounts.Where(
		ant.Eq(&Accounts.Meta.V.Address.City, "Riga"),
		ant.Gt(&Accounts.Meta.V.Level, 10),
		ant.JSONContains(&Accounts.Meta.V.Tags, []string{"vip"}),
		ant.JSONHasKey(&Accounts.Meta, "address"),
		ant.JSONLength(&Accounts.Meta.V.Tags).Gt(0),
	).OrderBy(&Accounts.Meta.V.Level), &Accounts.Meta.V.Address.City)
}
```

## Models

- Table names are the struct name in snake case, plural: `OrderItem` is
  `order_items`. Columns are snake case: `UserID` is `user_id`, `MediaIDs` is
  `media_ids`, `IPv4Address` is `ipv4_address`. A generic model drops the
  packages of its type arguments: `Revision[models.Order]` is
  `revision_orders`.
  To prefix tables, pass `ant.WithNaming(ant.Naming{Table: func(_, defaultName string) string { return "tbl_" + defaultName }})`
  to the first `ant.Open`. This maps `OrderItem` to `tbl_order_items`.
  Both callbacks receive the Go name and its conventional database name.
  For embedded fields, ant adds the embedded prefix after the column callback.
- A field named `ID` is the primary key. `Id` is not: `Open` refuses a model with one
  and no key, so name it `ID`, or call `b.Key(&Docs.Id)` or `b.NoKey()`. A zero
  integer key means "generate one", and the database's key is copied back after an
  insert. A key of another type, such as `uuid.UUID` or `string`, is yours to fill:
  set it, generate it in `Configure` with `ant.GenerateKey(b, &Docs.ID, uuid.New)`, or
  give it a default (`ant:"default=gen_random_uuid()"`). Inserting one at its zero
  value returns `ant.ErrZeroKey`. So does inserting a row whose key is also the foreign
  key to its parent (`b.Key(&Profiles.UserID)`) with neither that key nor the parent
  set: save it through the relation, or set the key. For keys that sort by time, even within one
  millisecond, generate with `ids.UUIDv7[uuid.UUID]` (package `ant/ids`): a
  `uuid.UUID` key is a `uuid` column, while a `string` key, such as one `ids.UUID`
  fills, is a `text` column. An app's own base struct, embedded in every model, can
  carry the generator in its own `Configure(b *ant.ModelBuilder[Entity])`: it runs on
  each model that embeds it, before the model's own `Configure`.
- Don't use a type `protoc` generated as a model, or `*timestamppb.Timestamp` as a
  field: `Open` refuses it. Keep a model with `time.Time`, and convert to and from the
  message in one function each way. GORM's method that names a table is not called either:
  name the table with `b.Table("...")` in `Configure`.
- `time.Time`, `ant.UnixTime` and `ant.UnixMilli` fields named `CreatedAt` and
  `UpdatedAt` are maintained by ant unless `b.NoTimestamps()` opts out. `ant.Base`
  is just `ID`, `CreatedAt` and `UpdatedAt`. A zero `UpdatedAt`, as in a struct
  decoded from a request body, is stamped on every save. Before mapping an
  existing nullable column to `time.Time`, backfill NULL timestamps and make
  the column `NOT NULL`. `*time.Time` and `sql.Null[time.Time]` can keep legacy
  NULLs; ant does not stamp them. To let a database default supply an unset
  value on insert, declare it on the model, for example
  `ant:"default=CURRENT_TIMESTAMP"`. A default on the database column alone
  does not take effect when ant sends an explicit NULL.
- A nullable column is a pointer or `sql.Null[T]` field. A plain field can't read
  `NULL`. Zero values are always written, never skipped.
- Tags: `ant:"-"` (not a column), `column=name`, `unique`, `default=expr` (a zero
  value means "use the database default" on insert, so `Active bool` with
  `default=true` never inserts `false`: make it `*bool` with `.NotNull()` where the
  zero must be stored; updates, including an upsert's, write the zero; field rules
  skip the zero on Insert and SaveChanges inserts, but still check updates and
  upserts), `readonly` (filled by the database:
  a generated column or one a trigger keeps, read back after every insert and
  update), `writeonly`, `immutable`,
  `computed` (filled by `Query.With`), `version` (optimistic concurrency, a signed
  integer field),
  `embedded` / `embedded,prefix=x_`. Combine with commas. Keys that contradict
  each other, such as `readonly,writeonly` or `version,immutable`, and two
  `version` or `ant.DeletedAt` fields in one model, fail at `Open` with
  `ant.ErrBadSchema`.
- A field of type `ant.DeletedAt` turns on soft deletes. In JSON it is `null` for
  a live row and the deletion time otherwise, as a `*time.Time` is. `ant.JSON[T]`
  stores a value as JSON. A number read into an interface (`map[string]any`)
  is a `json.Number`, not a `float64`.
- Encrypted columns: `secure.Value[T]`, or `secure.Exact[T]` for one that rows are
  looked up by. `ant.Eq(&Users.Email, secure.NewExact(email))` and a unique index work
  on an `Exact` and never on a `Value`. Lower the case of an email before both. Call
  `secure.SetKeys` at startup; after a rotation, look up with
  `ant.In(&Users.Email, secure.EachKey(email)...)`. In JSON they show as
  `"[encrypted]"`. Decode a request body onto the loaded row and call `SaveChanges`:
  writing a new struct that holds only that text fails with `secure.ErrPlaceholder`.
- ant's own structs have camelCase JSON keys: `ant.Base` is `id`, `createdAt`,
  `updatedAt`, `ant.Page` is `items`, `total`, `number`, `size`, and
  `ant.CursorPage` is `items`, `next`, so a handler can return them as they are.
- On PostgreSQL, a standard type takes PostgreSQL's own column: `time.Duration` is
  `interval`, `net.IP` and `netip.Addr` are `inet`, `netip.Prefix` is `cidr`,
  `json.RawMessage` and `map[string]any` are `jsonb`, `decimal.Decimal` is `numeric`, `uint64` is
  `numeric(20,0)` (a key the database generates stays `bigint`), and a plain slice
  is an array, as `[]string` is `text[]`, or an array of the enum with
  `.Enum("tag_kind", "a", "b")`. For `type Tag string`, use `[]Tag` for labels
  or `[]*Tag` if individual elements can be `NULL`. A type with no column type fails with
  `ant.ErrNoColumnType` until `b.Column(&...).Type("...")` names one.
  In pgx's `exec` and `simple_protocol` modes ant uses the model field to write
  a map with string keys as JSON and a slice of Google UUIDs as `uuid[]`.
  A raw SQL argument has no such field.
- A nullable column is a pointer or an `sql.Null[T]`; for a slice or a map use the
  plain type, whose nil is `NULL`. `Open` refuses an `sql.Null` of one.
- Only pgx converts slices, maps and plain structs. On MySQL, MariaDB, SQLite and
  SQL Server, `Open` refuses such a field with `ant.ErrNoColumnType`, naming it:
  wrap it as `ant.JSON[T]`, or give the type a `driver.Valuer` and `sql.Scanner`.
  `netip.Addr` and `netip.Prefix` are the exception ant converts itself: they bind
  as text and read back as text on those databases, with the zero value as `NULL`.
- Declare each table as a value, `Users ant.Table[User]`; `Open` refuses a
  `*ant.Table[User]` field.
- Everything else is configured in typed Go, with a `Configure` method on the model:

```go
func (Post) Configure(b *ant.ModelBuilder[Post]) {
	b.Table("articles")
	b.Index(&Posts.Title)
	b.BelongsTo(&Posts.User).OnDelete(ant.Cascade)
}
```

Relations are found by name: `[]Post` on `User` with `UserID` on `Post` is
one-to-many, `*User` on `Post` is many-to-one. Relation slices hold values (`[]Post`),
not pointers. When the names don't fit, declare it with `b.HasMany`, `b.HasOne`,
`b.BelongsTo` or `b.ManyToMany` and `.ForeignKey(&Posts.AuthorID)`. Two relations to
the same model (`Posts []Article` and `Edited []Article`) are `ErrNoForeignKey` until
one sets `.ForeignKey`, because both would be guessed onto one key. `Open` rejects
a relation between a plain integer key and a plain text key. A relation is not
a column, so it can't go in `Where` or `OrderBy`.

The join table ant makes for a `ManyToMany` has two foreign keys, both
`ON DELETE CASCADE`. `OnDelete`, `OnUpdate`, `ConstraintName`, `NoForeignKey`,
`NoIndex`, `ForeignKey` and `References` on the relation are `ErrBadSchema`,
`OnDelete(ant.Cascade)` too. `PivotColumns` names the two columns. To set the others,
make the join table a model with an `ant.Table` in the context and a
`BelongsTo` to each side, and keep `Through` with its table name: its keys then do
what those relations say. A `HasManyThrough` or `HasOneThrough` refuses the same
options: it has no key of its own, so set them on the relations it reads through.

For a self-reference, use `HasOne(...).ForeignKey(...)` when the key is on the
related row. Use `BelongsTo(...).ForeignKey(...)` when the key is on the owner
such as a folder with `ParentID`.

## Queries

A query is built from a table (`db.Users`) and runs at the call that takes `ctx`.
Builder methods never return errors; the terminal call returns everything collected.

The methods of a table and of a query have a type parameter that Go infers, as in
`All[Ctx context.Context](ctx Ctx)` and `AllRows[L ant.Lazy](_ ...L)`. Never write it in a
call: `db.Users.AllRows()` is the whole call, and `q := db.Users.Where(...)` is a value to
keep and build on as usual. Two uses need more than the name. Neither a table nor a query
implements an interface, so where one is wanted, pass a small type of your own whose method
runs the query. A method used as a value is `db.Users.All[context.Context]`, or a func that
calls it. A nil `ctx` doesn't compile: use `context.TODO()`. A `text/template` can't call
these methods, so run the query first and give the template its rows.

| Call | Returns |
| --- | --- |
| `All(ctx)` | `[]*T`; no rows is an empty slice, not an error |
| `First(ctx)` | `*T` or `ant.ErrNotFound`; order the query first |
| `Single(ctx)` | `*T`, `ant.ErrNotFound` or `ant.ErrMultipleRows` |
| `Find(ctx, key)` | `*T` by primary key, or `ant.ErrNotFound` |
| `Count(ctx)`, `Exists(ctx)` | `int64`, `bool` |
| `Each(ctx)` | an `iter.Seq2[T, error]` that streams; no `Include`, not tracked; in a transaction, no other statement inside the loop (`ant.ErrQueryInEach`) |
| `Page(ctx, page, size)`, `After(ctx, cursor, size)` | numbered pages, cursor pages; on a table, `db.Users.Page(ctx, 1, 20)` goes in key order, and a query needs an `OrderBy` for its pages not to overlap; `After` over a column that can be NULL needs `.NullsFirst()` or `.NullsLast()`; newest first, end with `ThenByDesc` on the key so one index serves it; a cursor works only with the ordering it came from, and gives `ErrCursor` with another |
| `Chunk(ctx, size, fn)` | batches; `ChunkByKey` if `fn` changes the rows; a session stops tracking each batch once `fn` leaves nothing to save, so save inside `fn` |
| `ant.Pluck(ctx, query, &Users.Name)` | one column as `[]string` |

Conditions: `ant.Eq`, `Ne`, `Gt`, `Gte`, `Lt`, `Lte`, `Between`, `In`, `NotIn`,
`Like`, `ILike`, `IsNull`, `IsNotNull`, `EqCol` (column to column), `EqColNullable`, `And`, `Or`, `Not`,
`InTuples`, `AnyOf`. Several conditions in one `Where`, or several `Where` calls, are
joined with `AND`. `ant.In(&Users.Age)` with no values matches nothing. For a
search box, use `ant.Contains(&Users.Name, term)` (or `StartsWith`, `EndsWith`, and
`IContains` to ignore case), never `ant.Like(field, "%"+term+"%")`: `Contains`
matches the term as written, while `Like` reads a `%` or `_` in it as a wildcard.

A `*V` field and a `V` field are two types to the compiler. Compare the columns with
`ant.EqColNullable(&Posts.EditorID, &Users.ID)`, and elsewhere give the required side
the other's type: `ant.InSub(&Posts.EditorID, ant.SubExpr(admins, ant.NullablePtr(ant.Col(&Users.ID))))`,
or `ant.Nullable` for an `sql.Null[V]` field.

NULL reads as Go: `ant.Eq(&Users.Bio, nil)` is `IS NULL`, and on a nullable column
`ant.Ne(&Users.Bio, &x)`, `NotIn` and `ant.Not(ant.Eq(...))` with a value also match
the NULL rows (`bio <> $1 OR bio IS NULL`). Ordering comparisons stay SQL's:
`Gt`, `Lt` and `ant.Not(ant.Gt(...))` never match NULL.

Every helper takes a field of any type, and the database checks that it can
order, compare or add it up: `OrderBy`, `ThenBy`, `Latest`, `Gt` to `Between`,
`Like`, `ILike`, `Lower`, `Past`, `Future`, `Today`, `DatePart`, `Sum`, `Avg`, `Min`,
`Max`, `SumOf`, `MaxOf`, `SumRelated` and `Inc` work on a `*time.Time`, `*string`,
`*int`, `sql.Null[T]`, `uuid.UUID`, `decimal.Decimal` or `ant.DeletedAt` field as
on a plain one. Model money as `decimal.Decimal`. A comparison with a nil pointer
matches nothing, as in SQL: only `Eq`, `Ne` and `In` turn nil into `IS NULL`.
`Past` and `Future` compare to a UTC clock on MySQL, MariaDB and SQL Server.
SQLite binds the host time when it renders each statement.
`Today` is the UTC date on MySQL and MariaDB, and the session's on PostgreSQL. A
PostgreSQL column declared `.Type("timestamp")` uses the UTC clock for all three.
On MySQL and MariaDB, a column the server fills (`default=CURRENT_TIMESTAMP`)
needs a session in UTC for all three: set `time_zone` in the DSN.
`Past`, `Future`, and `Today` refuse `UnixTime` and `UnixMilli` columns: use
`Lt` or `Gt` with a cutoff of the field's type, or `Gte` and `Lt` for a day range.
Times are stored in UTC on every database, also in a PostgreSQL `timestamp`
column, which keeps no zone. For a column declared
`b.Column(&T.Day).Type("date")`, a time stands for the day it shows in its own
zone, on every database, in writes, conditions and keys. `SaveChanges` compares it by
that day: moving a loaded date to a zone west of UTC and saving stores the day before, so
convert a copy to show it. An argument of raw SQL has no column, so give a `date`
there a time in UTC.
`ant.Inc(&Posts.Votes, 1)` on a `Votes *int` counts a NULL from 0, and
`SumOf` over no rows returns the zero value (nil for a pointer field).

The helpers named `Of` run a query: `ant.SumOf(ctx, q, &Orders.Total)`, and `AvgOf`,
`MinOf`, `MaxOf` and `CountOf`, which counts the rows where the column is not NULL.
`Sum`, `Avg`, `Min`, `Max` and `CountNonNull` are the expressions, for a projection or
a `Having`.

On PostgreSQL, `postgres.Match(&Posts.Title, "english", query)` converts a text
column with `to_tsvector`, writing the configuration into the SQL, so an index on
`to_tsvector('english', title)` serves it. For a stored `tsvector` column, use
`postgres.MatchVector(&Posts.SearchVector, "english", query)`, which applies the
full-text operator directly and can use the vector's index.

```go
users, err := db.Users.
	Where(
		ant.Or(
			ant.Lt(&Users.Age, 18),
			ant.Like(&Users.Name, "A%"),
		),
		ant.Not(ant.Eq(&Users.Name, "Bob")),
	).
	OrderBy(&Users.Age).
	ThenByDesc(&Users.Name).
	All(ctx)
```

To sort by a column a request names, list the names it may use in a
`map[string]ant.FieldRef` and order by the entry's `Asc()` or `Desc()`. Refuse a
name that isn't in the map: its zero `FieldRef` makes the query fail with
`ant.ErrNotProbe`.

```go
sorts := map[string]ant.FieldRef{
	"name": ant.F(&Users.Name),
	"age":  ant.F(&Users.Age),
}

users, err := db.Users.Order(sorts["age"].Desc(), sorts["name"].Asc()).All(ctx)
```

Relations load only when asked. An unloaded relation is `nil`; a loaded one with no
rows is an empty slice. There is no lazy loading. `Include` (for `[]T`) and
`IncludeOne` (for `*T`) add one query per relation, however many parents:

```go
users, err := db.Users.
	Include(&Users.Posts, func(q *ant.Query[Post]) *ant.Query[Post] {
		return q.Where(ant.Eq(&Posts.Published, true)).OrderByDesc(&Posts.CreatedAt)
	}).
	All(ctx)

posts, err := db.Posts.IncludeOne(&Posts.User).All(ctx)
```

Filter by a relation without loading it with `ant.Has(&Users.Posts, conds...)`,
`ant.HasNone` and `ant.HasOne`. Typed relation reads also apply a modeled join
table's global filters, including soft delete, to decide which links count.
Ignoring filters on the owner or target does not lift the join model's filters.
`ant.Link` of a pair whose join row was soft-deleted restores that row, and one that
another filter hides returns `ant.ErrConcurrency`. The link functions refuse a
`HasManyThrough` relation with `ant.ErrReadOnly`.
Joins return pairs through `Select`; results in your
own struct come from `ant.Project`:

```go
titles, err := db.Posts.
	Join(&Posts.User).
	Where(ant.Eq(&Users.Name, "Alice")).
	Select(func(p *Post, u *User) string { return u.Name + ": " + p.Title }).
	All(ctx)
```

A join and a projection have `Count`, `Exists`, `ToSQL` and `Debug`, as a query
does, so a page of joined rows can show its total.

In `ant.Project`, a NULL from a left join's side or an aggregate over no rows
reads into a plain field as its zero value, as `MaxOf` returns one. Wrap the
expression in `ant.Nullable` and use an `sql.Null[V]` field to tell "no row"
from a stored zero: `ant.IntoExpr(&R.Newest, ant.Nullable(ant.Max(&Posts.ID)))`.

Expressions compute with columns: `ant.Col(&Items.Price).TimesExpr(ant.Col(&Items.Quantity))`,
with `PlusExpr`, `MinusExpr` and `DivExpr`, and `Plus(v)`, `Minus(v)`, `Times(v)` and
`Div(v)` for a value. `ant.SumExpr`, `AvgExpr`, `MinExpr` and `MaxExpr` aggregate one, as
`ant.Sum(&Items.Price)` does a column. They go in `ant.IntoExpr`, `ant.SetExpr`,
`Order(e.Desc())`, and conditions such as `e.Gt(10)`.

Raw SQL scans into models, any struct or a single value. Use `?` placeholders on
every database, and pass values as arguments, never in the text:

```go
rows, err := ant.Raw[User](db, `SELECT * FROM users WHERE age > ?`, 18).All(ctx) // []User
countPtr, err := ant.Raw[int](db, `SELECT count(*) FROM users`).First(ctx)       // *int
```

A slice fills `IN (?)`, one placeholder for each element. `sql.Named("ages", ages)` is
`@ages` in the text, and may appear more than once.

## Writes

On MySQL and MariaDB, an `Upsert` that inserts a row with a NULL or defaulted
conflict column reads it back by its supplied or auto-increment primary key.

```go
alice := &User{Name: "Alice", Email: "alice@example.com"}
err := db.Users.Insert(ctx, alice) // fills alice.ID, CreatedAt, UpdatedAt

// The whole entity, by its key: for a PUT, or an entity loaded whole and edited.
// Zeros are written too, so a field left out is cleared. No session needed.
err = db.Users.Update(ctx, alice)

// Bulk update: explicit assignments, so zeros and nil are written.
n, err := db.Users.
	Where(ant.Eq(&Users.ID, alice.ID)).
	Update(ctx, ant.Set(&Users.Bio, nil), ant.Inc(&Users.Age, 1))

n, err = db.Users.Where(ant.Lt(&Users.Age, 18)).Delete(ctx)
err = db.Users.DeleteByID(ctx, alice.ID)

// Insert, or update on a unique conflict.
wrote, err := db.Users.Upsert(ctx, alice, ant.OnConflict(&Users.Email))
```

- An upsert leaves a soft-deleted row deleted; name `DeletedAt` in `DoUpdate` to bring
  it back. `Merge` sees only the rows the model's queries see, and its `Delete` is a
  soft delete for a model with `DeletedAt`.
- On a model with `DeletedAt`, `Delete` sets the time and queries leave the row out.
  `WithDeleted()` on a query includes such rows, `Restore(ctx)` brings back the ones it
  matches, and `ForceDelete(ctx)` removes rows for good; after `WithDeleted()`, the
  soft-deleted ones too. For a tree, `WithDeleted()` goes before `Recursive`, or
  `Restore` returns an error.
- `InsertFrom` and `Merge` need a `GenerateKey` key mapped, since one statement
  inserts every row.

- `db.Users.Update(ctx, user)` writes every column of the entity to the row with its key.
  Use it for a PUT, never for a PATCH: name the columns there, with
  `db.Users.Where(...).Update(ctx, ant.Set(...))`, or load, edit and `SaveChanges`. It
  returns `ant.ErrNotFound` if the row is not there, soft-deleted or hidden by a filter,
  `ant.ErrConcurrency` if the entity carries an older `Version`, and `ant.ErrZeroKey` if
  its generated key was never set (`user.ID = id`). `CreatedAt`, immutable fields and a zero
  `writeonly` field, such as a password hash, are left alone, and relations are
  ignored. It takes several entities, in one transaction, and runs the hooks.
- Bulk `Update` and `Delete` hang off a query, not the table: `db.Users.Where(...).Update`.
  With no condition they return `ant.ErrNoCondition`, as `Merge` does; `db.Users.AllRows()` opts out
  on purpose, and keeps the model's filters, which `IgnoreFilters` lifts. One assignment per field: `Set` and `Inc` on the same field is an error.
- `Insert` also inserts the new entities a struct points at, parents first, and fills
  in foreign keys. `InsertOnly` leaves relations alone. `InsertMany` is for
  thousands of rows.
- **From a request body**, decode into an input struct of the fields the client may
  set, and copy them into the model. A body decoded straight into a model can set
  its key (a non-zero key is inserted as given), `CreatedAt`, `Version`,
  `DeletedAt`, and its relations, which `Insert` inserts too. `InsertOnly` drops
  the relations, not the rest. Decoded into a tracked entity loaded with its posts,
  `"Posts": []` deletes them at `SaveChanges`.
- To set a tracked entity's many-to-many links from ids, give the slice elements
  with only the key set, `post.Tags = []Tag{{ID: 1}, {ID: 9}}`: `SaveChanges` links
  those rows and changes nothing in them. An element with other values set is an edit.
- An edited row of a model without a key is `ant.ErrNoKey` at `SaveChanges`: write
  it with `Update` and a condition.
- Bulk `Update` and `Delete` run no hooks and don't change tracked structs.
- `ant.SaveInterceptor` and `ant.Observer` run for `SaveChanges`, `Insert`,
  `InsertOnly`, `Update` of an entity and `FirstOrCreate` (when it inserts). `Upsert`,
  `DeleteByID`, bulk writes and raw SQL bypass them (though `Upsert` still runs
  `Validate`, `BeforeInsert` and `AfterInsert`).
- Every write checks the model's rules (`b.Validate`) first and sends nothing if one
  fails. `Update` checks the values given with `ant.Set`, but has no entity for the
  `Validate` method. `UpdateMany` checks the columns it names and then runs `Validate`
  on each entity, so give it whole ones. `ant.WithoutValidation(ctx)` opts out, for a
  backfill, and keeps the hooks; `ant.WithoutHooks(ctx)` skips both.
- `ant.Validate(&signup)` runs the same rules with no database, for a handler that must
  refuse a bad request before it calls another service or opens a transaction. It returns
  the error `Insert` would, and doesn't run the model's own `Validate` method.
- `FirstOrCreate(ctx, entity, conds...)` reads or inserts, safely under races when
  the condition is on a unique column. In a transaction, a row another writer
  inserted first is read `FOR UPDATE`, so changing it next cannot deadlock. On MySQL
  and MariaDB it is read with a shared lock, so a transaction that then changes it
  can: give it `ant.Attempts(n)`.
- Constraint errors are the same on every database: `ant.IsUniqueViolation(err)`,
  `ant.IsForeignKeyViolation(err)`, `ant.IsRetryable(err)`. `ant.ConstraintName(err)`
  says which constraint, such as `users_email_key`, so a handler can answer "email
  already taken"; SQLite names no unique constraint, and `ant.ConstraintColumns(err)`
  gives its columns there. Never show the driver's message to a client: it quotes
  the row's values. For a log or a trace, `ant.SafeErrorText(err)` describes the error
  without them.
- For a handler that maps errors to statuses, `ant.KindOf(err)` returns one of
  `ant.KindNotFound`, `ant.KindInvalid`, `ant.KindConflict`, `ant.KindRetry`,
  `ant.KindUnavailable`, `ant.KindCanceled` or `ant.KindInternal`, from the
  SQLSTATE or the sentinel:

```go
switch ant.KindOf(err) {
case ant.KindNotFound: // 404
case ant.KindInvalid: // 400, and for an Update with nothing to set
case ant.KindConflict: // 409
case ant.KindRetry, ant.KindUnavailable: // 503
case ant.KindCanceled: // the client stopped waiting
default: // ant.KindInternal: log it as a server bug, 500
}
```

ant reads the errors of the drivers above, and of `ncruces/go-sqlite3` and `lib/pq`. An
error of any other driver is `ant.KindInternal`, and no constraint check knows it, until
an `init` function calls `dialect.RegisterErrors` with a func that returns the SQLSTATE for
it, such as `"23505"` for a duplicate key, and `""` for an error it doesn't know.

On MySQL and MariaDB, a lock wait timeout (1205) gives `ant.KindRetry`.
`ant.IsRetryable` stays false, so `ant.Attempts` leaves the retry to the caller.

On PostgreSQL, a migration that changes a column's type makes each open connection
refuse its prepared statements once. ant runs a statement outside a transaction
again by itself. In a transaction the error is retryable: give it `ant.Attempts(n)`.

Also on MySQL and MariaDB, a write of one statement can still commit after its
context ended and ant returned the error, because the server finishes it. Run a
write that must not happen twice in `db.Tx`, where it is rolled back, or open with
`ant.WithRollbackOnCancel()`, which does it for every write but `ant.Raw` and `Truncate`.
The context cannot interrupt `BEGIN` or `COMMIT`, so set `readTimeout` and `writeTimeout`
in the DSN. `Prune` commits each batch of 1,000 rows; use a `Tx` to undo them all. Do not
use `ant.UseConn` with a transaction begun in raw SQL, which ant's own would commit: pass
a `*sql.Tx` to `ant.UseTx`.

## Change tracking and sessions

The context from `ant.Open` does not track: share it between requests, and read
and write through it directly. A session, `ant.Session(db)`, tracks: entities its
`All`, `First`, `Single`, `Find`, `Include` and `Insert` return are tracked.
Change the struct and call `SaveChanges`, which writes only the changed columns,
in one transaction:

```go
session := ant.Session(db) // one per request, job or goroutine

user, err := session.Users.Find(ctx, id)
if err != nil {
	return err
}

user.Age++

err = session.SaveChanges(ctx)
// UPDATE "users" SET "age" = $1, "updated_at" = $2 WHERE "users"."id" = $3
```

- A tracking context serves **one operation at a time**. Two goroutines or two
  requests on it get `ant.ErrConcurrentUse`. Call `ant.Session(db)` per request.
- Load and save through the **same session**. `SaveChanges` saves only what its own
  context tracks: an entity loaded through `db`, the root, or through another
  session is not saved, and `SaveChanges` still returns nil. Load it through the
  session, or `ant.Attach` it first. `HasChanges(ctx)` reports whether there is
  anything to save. antvet reports the slip.
- On a context that does not track, such as the root, `SaveChanges`, `ant.Add`,
  `ant.Attach`, `ant.MarkModified`, `ant.Remove` and `ant.TrackGraph` return
  `ant.ErrNoTracking`. `ant.WithTracking(true)` on `Open` makes the root track,
  for a script that does one thing at a time.
- Close only the root from `Open`. A session or a transaction needs no closing, and
  its `Close` does nothing.
- `ant.Add(ctx, session, entity)` queues an insert and `ant.Remove(ctx, session, entity)` a
  delete, for the next `SaveChanges`. For a new graph, call `Add` only on the root.
  For a tracked parent, just append the new child to its writable relation slice.
  Calling `Add` on `&user.Posts[i]` as well isn't needed, and `SaveChanges` returns
  `ant.ErrAddedTwice` if an `append` moved the slice in between. `Remove` on the same unsaved child cancels its
  explicit `Add`. Take it out of `user.Posts` too, or `SaveChanges` will still
  insert it through the parent.
- **On a loaded relation, the slice is the truth.** Removing a post from
  `user.Posts` and calling `SaveChanges` deletes that post (or clears its foreign key
  if the key is nullable). Appending inserts. A relation that was never loaded (`nil`)
  is left alone, but an existing child put into it, as from a request body, gets only
  its foreign key written: `SaveChanges` returns `ant.ErrNotTracked` if the child
  carries values that differ from its row. `Include` the relation before the edit. A
  loaded has-one pointer works the same way: replacing or clearing
  `user.Profile` deletes the old profile (or clears its key), unless another parent
  holds it now. A struct put in place of a loaded row with the same key, in a slice or a
  has-one, is an edit of that row, zero values included; a key that holds the parent's
  may leave that part out. A has-one with `Latest` or `Oldest` is a view of many rows, so
  replacing or clearing it deletes nothing, and `HasOne` and `Join` on it read the row
  it picks. A soft-deleted old row keeps its key,
  so a unique index on that key must leave deleted rows out
  (`WHERE deleted_at IS NULL`). A target-side `Eq` in a relation `Where` assigns its
  value when the relation gains a row; other scope conditions only filter reads.
  An unmoved loaded relation does not reapply the scope over explicit edits. A relation
  `Where` may use `ant.Has`, `ant.CountRelated` or a subquery on any model, its own too;
  a query for it starts from a zero table, as `var drawers ant.Table[Drawer]` in
  `ant.InSub(&Drawers.ID, ant.SubOf(drawers.Where(...), &Drawers.ID))`. One that leads back to the same relation is `ErrBadSchema` at `Open`.
- `NoTracking()` on a query skips tracking for read-only work and is faster. `Each`,
  `Column`, `Omit`, `Raw`, `Select` and `Project` results are never tracked, so
  changing them saves nothing. In an `Include` they are still the parent's rows: taking one
  out of a tracked parent's relation deletes or unlinks it on save. If such an `Include`
  reads only some columns of a row that is tracked itself, saving an edit of the tracked one is
  `ErrNotTracked`: include the row whole. `With` rows are tracked; their computed fields are
  never compared or written.
- A context holds one instance per row: a second query for the same row returns the
  same pointer, unsaved changes included. `db.Users.Reload(ctx, e)` rereads it. A locking
  read (`ForUpdate`, `ForShare`) puts the row into that instance, or returns
  `ErrConcurrency` if the instance has unsaved changes and the row has moved.
- That one instance can make a loaded graph a **cycle**: with users' posts and the
  posts' authors included, `user.Posts[0].User` is `user`, and `json.Marshal`
  fails with "encountered a cycle". A context that does not track returns a tree.
  To encode, read with `NoTracking()`, map to a DTO, or tag the back reference
  `json:"-"`.
- `SaveChanges` returns `ant.ErrConcurrency` when the row was deleted, or its
  version changed, since it was loaded. A version set on a loaded entity, such
  as the one a client sent back, is the one checked. Global filters hold for its
  updates and deletes too, so a key for a row the filter hides, such as another
  tenant's, also gives `ErrConcurrency`, and an upsert's update skips that row.
- `b.BelongsTo(&Comments.Article).Touch()` makes a write of a comment an edit of its
  article: `UpdatedAt` is set and the version moves on, once for each save. An article
  loaded before someone else's comment is then stale, and saving it is `ErrConcurrency`.
- A filter does not reach raw SQL. For PostgreSQL's row-level security, open with
  `ant.WithTxSetting("app.tenant_id", func(ctx context.Context) (string, error) {...})`:
  each transaction gets the setting, which a policy reads with `current_setting`. A
  statement outside a `Tx` then takes a transaction of its own, so use `Tx` for several.
  The application must not connect as a superuser, whom policies do not hold back.
- Hooks are methods on the model: `BeforeInsert(ctx context.Context) error`,
  `AfterLoad`, `BeforeUpdate`, `BeforeDelete` and the rest. `Open` refuses a model
  with one of another signature, and only `Validate() error` is quietly never
  called: give it the `ctx` too. Embedded structs bring their hooks: if several have the
  same one, each runs, in order, but a hook on the model itself hides them, so call them in
  it. A query made in a hook
  must use the hook's `ctx`, or it fails with `ErrConcurrentUse`. That `ctx` is
  bound to the write's transaction, so a query or write through any context on
  the pool, even a global `db`, runs in it and rolls back with it. For a write
  that must stay, use `ant.InTx(ctx, db)` with `db` in no transaction. A `Tx` in
  a hook is a savepoint: no `Isolation`, and `Attempts` does not retry. A hook can't add
  or drop a row in a relation of what is being saved (the save fails): write that row
  with the hook's `ctx`.

## Transactions

```go
err := db.Tx(ctx, func(tx *AppDB) error {
	bob := &User{Name: "Bob", Email: "bob@example.com"}
	if err := tx.Users.Insert(ctx, bob); err != nil {
		return err
	}

	return tx.Posts.Insert(ctx, &Post{UserID: bob.ID, Title: "First"})
})
```

- Inside the function use `tx`, not `db`; work on `db` runs outside the transaction.
  `tx` is your own `*AppDB` type. Code that holds `db`, such as a repository built
  at startup, or a session, runs in the transaction when given
  `ctx := ant.InTx(ctx, tx)`: its writes, and its `SaveChanges` and `Tx` as a
  savepoint. Once the transaction ends, a kept bound `ctx` runs nothing.
- It commits on `nil` and rolls back on an error or panic. A `Tx` inside a `Tx` is a
  savepoint. `SaveChanges` inside one uses a savepoint, and a rollback undoes the
  tracker's view of the save too: it forgets what the transaction began tracking,
  and an entity loaded before it keeps its changes, pending. Load inside the
  transaction what it changes.
- Options go after the function: `ant.Isolation(sql.LevelSerializable)`,
  `ant.ReadOnly()`, `ant.Attempts(3)` to rerun after a deadlock or serialization
  failure. Before a rerun, an entity loaded before the transaction gets back the
  values it had. `ant.AllOrNothing()` suits a function that returns the first error
  it gets: saves take no savepoint, which spares two round trips each, and a write
  that fails, `ant.Raw(...).Exec` and `Truncate` included, fails the whole transaction,
  even if the function returns nil.
- `ForUpdate()` on a query locks the rows it reads. SQL Server returns
  `ant.ErrUnsupported`, and so does SQLite, except in a writable transaction on a
  DSN with `_txlock=immediate`, which already holds the write lock. `Count`,
  `Exists` and the aggregates of a locked query run without the lock. On
  `Recursive`, `FromCTE` and set operations it is `ant.ErrUnsupported`, and on
  `From` too except on PostgreSQL, as it would lock nothing: lock the inner query,
  `From(q.ForUpdate())`, or read the keys, then `Where(ant.In(...)).ForUpdate()`.
- A transaction is one connection: use it from one goroutine at a time.
- Interceptors see the whole top-level transaction: synthetic `BEGIN`, `COMMIT`
  and `ROLLBACK` statements around its SQL, including a failed commit. Nested
  transactions stay visible as their real savepoint statements. `UseTx` reports
  only savepoints ant opens, not the outer transaction its caller owns.
- A transaction another library began: `ant.UseTx(db, sqlTx)` joins a `*sql.Tx`,
  and `ant.UseExecutor(db, handle)` joins a handle that only runs statements
  (`ExecContext`, `QueryContext`), as frameworks give libraries in a transaction
  callback. ant begins and commits nothing there; its owner ends it.

## Errors

Match with `errors.Is` and `errors.As`, never by text or `==`. The common ones:
`ErrNotFound` (returned as a `*ant.NotFoundError` naming the model and key, such
as `ant: not found: User 42`), `ErrMultipleRows`, `ErrNoCondition`, `ErrConcurrency`,
`ErrConcurrentUse`, `ErrUnsupported` (the database can't do it; ant refuses before
sending SQL), `ErrNotProbe`, `ErrWrongModel`, `ErrJSONPath`, `ErrKeyType`, `ErrNoForeignKey`,
`ErrPaging` (a page number or size below 1, or a negative `Limit` or `Offset`: a
client's mistake when it comes from a request), `ErrCursor`, and `ErrQueryInEach`.
`ant.FailedSQL(err)` returns the statement behind an error, without values. A table
that does not exist gives `ant.SQLState(err) == "42P01"` on every database.

## Logging

`ant.WithLogger(logger)` sends structured statements to a `*slog.Logger`.
For readable SQL in development, pass `ant.WithDevelopmentLogger` to `Open`,
`Wrap` or `Session`. It prints the call site, duration and row count when known. Use a
`*slog.LevelVar` in place of `nil` to change the level at runtime.
`ant.LogValues()` opts into showing bound values. Development logs put supported
values into the displayed SQL; sensitive arguments still show `[redacted]`.

```go
session := ant.Session(db,
	ant.WithDevelopmentLogger(os.Stdout, nil, ant.SlowThreshold(150*time.Millisecond)))
```

## Databases

PostgreSQL has everything. MySQL, MariaDB, SQLite and SQL Server have queries,
writes, relations, tracking, transactions and migrations. Some features vary:
SQL Server has no upsert (use `ant.Merge`), `MERGE` needs PostgreSQL or SQL Server,
`UpdateReturning` is not on MySQL or MariaDB. When unsure, fetch
<https://antorm.dev/reference/databases.md>.

## Migrations

Structs are the source of truth. `diff` writes a plain SQL file from what changed;
`up` applies it. There are no down migrations: undo with a new migration. The tool is
a small program in the user's module:

```go
package main

import (
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/migrate"

	"example.com/app/models"
)

func main() {
	migrate.Main[models.AppDB](postgres.Dialect)
}
```

Pass the dialect the application uses: `mysql.Dialect`, `sqlite.Dialect` and the rest
work the same way. If the application opens with `ant.WithNaming`, `ant.WithConvention`
or `ant.WithMigrations`, pass the same options in `migrate.Config{Options: ...}`, or the
migrations use the default names and types.

What a database lacks, `diff` refuses with `schema.ErrUnsupported` and the reason. On
MySQL and MariaDB a file that changes tables runs without a transaction (`diff` marks
it `-- ant:no-transaction`): if it fails partway, finish it by hand and run
`migrate baseline <version>`, or undo what ran and run `migrate repair` to run it again. A
database that has the tables of the first migration and no history needs
`migrate baseline <version>`: `up` refuses it with `migrate.ErrNotBaselined`. On SQLite most column changes rebuild the table; that long file is
expected.

`migrate.ErrMissing` from `up` is an applied migration with no file, which most often
means that this program is older than the database: deploy the newer one, and don't run
`repair`.

Two programs that migrate one database each need a `HistoryTable` of their own in
`migrate.Config`, and `Ignore` with the other's tables and its history table. `reset`
drops the tables of both.

When adopting a SQLite database, `drift` treats an `INTEGER PRIMARY KEY` that
aliases the rowid as non-nullable. A model that expects `AUTOINCREMENT` still
reports `add identity` if the table has a plain rowid key.

```bash
go run ./cmd/migrate diff add_bio   # writes migrations/versions/0002_add_bio.up.sql
go run ./cmd/migrate up             # connects using --dsn, DATABASE_URL, or Config.DSN
go run ./cmd/migrate check          # in CI: fails if a struct changed without a migration
```

The migrate program can build its DSN from the same application configuration and
pass it as `migrate.Config{DSN: appDSN}`. A non-empty `--dsn` wins, followed by
`DATABASE_URL`, then `Config.DSN`. Load `.env` in the application before calling
`Main` or export its values beforehand. `up`, `status`, `baseline`, `repair` and
`seed` print the connected database and a fixed source label. With PostgreSQL
and pgx they also show the server address. `up --dry-run` keeps its existing
output. Call `migrate.Up(ctx, db, config)` at startup to use the application's
existing connection. An application that opens its own pool for `ant.Wrap`, with another
driver or a connector, gives the same pool to the commands with `migrate.Config{Connect:
func(ctx context.Context, dsn string) (*sql.DB, error)}`.

`migrate.Baseline(ctx, db, version, config)` is `baseline` for a program: when `Up`
returns `ErrNotBaselined`, call it with the version the old databases have, then `Up`
again. It refuses a database without the first migration's tables. In a test of the
migrations, call `migrate.Up`, `migrate.Check` (the models have no change without a
migration) and `migrate.Drift` (the database is what the models describe) on one
context; their errors list what differs.

`up` gives up on a lock after 5 seconds in a transaction, and the migration rolls back:
run it again, or pass `--lock-timeout 1m` (`0` for no limit). `diff` writes an index with
`.Concurrently()` in a second file, and a new enum value the same change uses in a first
one, so review every file it lists. A nullable column that becomes required needs a
`.Default(...)` for its NULL rows, or the migration fails on them. On SQL Server a unique
column that can be NULL takes one NULL: `diff` warns, and names the index to declare in
place of the `unique` tag. Removing a value from
a PostgreSQL enum rebuilds its type, and fails while a row holds the value: add an
`UPDATE` above the rebuild.

`migrations/versions` may have folders inside it. A folder runs whole at its place among
the entries next to it, by leading number or else by name, and a version is used once
across all of them. `diff` writes next to the last migration to run. Folders that start
with `.` or `_` are left out.

After changing a model, run `diff` and show the user the SQL; don't hand-write the
migration it would generate. `db.EnsureCreated(ctx)` creates tables straight from the
structs, for experiments and tests only.

## Tests

Test against a real database; ant has no fake. `anttest.Isolate` gives each test a
context in a transaction that rolls back when the test ends:

```go
var shared *AppDB // opened once, in TestMain

func TestSignup(t *testing.T) {
	db := anttest.Isolate(t, shared)

	err := db.Users.Insert(t.Context(), &User{Name: "Ann", Email: "ann@example.com"})
	if err != nil {
		t.Fatal(err)
	}
}
```

`anttest/containers`, a module of its own, starts that database in Docker for a
package: `os.Exit(containers.Run(m, containers.Postgres("17"),
containers.Migrate[AppDB](migrations.Files)))` in `TestMain`, and
`anttest.Isolate(t, containers.Open[AppDB](t))` in a test.

Isolate also fails the test on a read that repeats more than 10 times (N+1), not
counting what `anttest.Load`, one `Chunk` or a write repeats itself, or a join of several one-to-many relations: load relations with `Include`, or pass
`anttest.NoDiagnostics()` for a test that reads row by row on purpose. Each
`ant.Session` counts by itself, so a test may send many requests.

`anttest.NewFactory` builds valid entities, and `q.ToSQL(ctx)` returns a query's SQL
without a database.

## Before you finish

- Every column is a `&Probe.Field` from that model's probe, declared with
  `ant.Fields[T]()`.
- Every query ends in a terminal call that takes `ctx`, and its error is checked.
- Each request or goroutine that tracks has its own `ant.Session`.
- Code inside `db.Tx` uses `tx`.
- Names you weren't sure of were checked with `go doc` or the docs.
- If the project uses antvet, run it: `go vet -vettool=$(which antvet) ./...`. It
  catches wrong-model and non-probe pointers, wrong key types, and changes
  saved through a context that did not load them. Add it to a module with
  `go get -tool github.com/skudra-go/ant/tools/antvet/cmd/antvet@latest`
  and run `go vet -vettool="$(go tool -n antvet)" ./...` (Go 1.24+), or install
  it with
  `go install github.com/skudra-go/ant/tools/antvet/cmd/antvet@latest`. A
  project whose `.golangci.yml` enables `antvet` runs it with its `custom-gcl`
  (`./custom-gcl run ./...`) instead.
- After upgrading ant, `go fix ./...` and then
  `go fix -fixtool="$(go tool -n antvet)" ./...` replace the names ant has renamed.
