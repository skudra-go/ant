package schema

import (
	"fmt"
	"slices"
	"strings"
)

// Change is one step of a plan. Dialect.Statements turns it into SQL.
type Change interface {
	// String says what the change does, in a few words.
	String() string
	// Warning says what could go wrong, or is "".
	Warning() string
}

// Online is implemented by changes that cannot run in a transaction.
type Online interface {
	RunsOnline() bool
}

type quiet struct{}

func (quiet) Warning() string { return "" }

// CreateSchema creates a database schema.
type CreateSchema struct {
	quiet
	Name string
}

// String implements Change.
func (c CreateSchema) String() string { return "create schema " + c.Name }

// CreateTable creates a table with its columns, primary key, unique
// constraints, and checks. Its indexes and foreign keys are separate changes.
// IfMissing creates it only if no table of the name exists, as the history
// table is.
type CreateTable struct {
	quiet
	Table     *Table
	IfMissing bool
}

// String implements Change.
func (c CreateTable) String() string { return "create table " + c.Table.Ref().String() }

// DropTable removes a table.
type DropTable struct {
	Table    Ref
	IfExists bool // no error if it is missing
	Cascade  bool // remove what depends on it too
}

// String implements Change.
func (c DropTable) String() string { return "drop table " + c.Table.String() }

// Warning implements Change.
func (c DropTable) Warning() string {
	return fmt.Sprintf("this drops table %s and all of its data.", c.Table)
}

// RenameTable renames a table.
type RenameTable struct {
	quiet
	Table Ref
	To    string
}

// String implements Change.
func (c RenameTable) String() string { return fmt.Sprintf("rename table %s to %s", c.Table, c.To) }

// MoveTable moves a table to another schema, and gives it a new name there if To
// is set. Its indexes and constraints move with it.
type MoveTable struct {
	quiet
	Table  Ref
	Schema string
	To     string
}

// String implements Change.
func (c MoveTable) String() string {
	return fmt.Sprintf("move table %s to %s", c.Table, Ref{c.Schema, c.name()})
}

// name returns the table's name in its new schema.
func (c MoveTable) name() string {
	if c.To == "" {
		return c.Table.Name
	}

	return c.To
}

// AddColumn adds a column. Backfill is a literal that fills existing rows of a
// NOT NULL column. References is the table a foreign key the plan adds on a NOT
// NULL column points at: no literal names one of its rows, so the column is
// added NULL and made NOT NULL after, for the rows to be filled in between.
// DeferNotNull is the same shape for a unique NOT NULL column: the zero value
// would give every existing row the same duplicate, so the column is added
// NULL and SET NOT NULL is emitted after the caller fills distinct values.
type AddColumn struct {
	Table        Ref
	Column       *Column
	Backfill     string
	References   *Ref
	DeferNotNull bool
}

// String implements Change.
func (c AddColumn) String() string {
	return fmt.Sprintf("add column %s.%s", c.Table, c.Column.Name)
}

// Warning implements Change.
func (c AddColumn) Warning() string {
	switch {
	case c.Column.Nullable || c.Column.Default != "" || c.Column.Identity || c.Column.Generated != "":
		return ""
	case c.References != nil:
		return fmt.Sprintf(
			"existing rows of %s need a %s that refers to a row of %s, which no default gives. "+
				"Fill it before SET NOT NULL below, as UPDATE ... SET %s = ...; or the file fails on a table with rows.",
			c.Table,
			c.Column.Name,
			c.References,
			c.Column.Name,
		)
	case c.DeferNotNull:
		return fmt.Sprintf(
			"existing rows of %s need distinct values for the unique column %s, which a zero DEFAULT would duplicate. "+
				"The column is added NULL and made NOT NULL below; fill it first with a distinct value per row, as "+
				"UPDATE %s SET %s = ...; or the file fails on a table with rows.",
			c.Table,
			c.Column.Name,
			c.Table,
			c.Column.Name,
		)
	case c.Backfill == "":
		return fmt.Sprintf(
			"%s.%s is NOT NULL with no default, so this fails if the table has rows. Add a default, or fill the column in steps.",
			c.Table,
			c.Column.Name,
		)
	}

	return fmt.Sprintf(
		"existing rows of %s get %s in %s. Change the DEFAULT below to fill them differently.",
		c.Table,
		c.Backfill,
		c.Column.Name,
	)
}

// DropColumn removes a column. Again is set when the plan adds the column back
// later, as it does for a generated column that it rebuilds.
type DropColumn struct {
	Table  Ref
	Column *Column
	Again  *Column
}

// String implements Change.
func (c DropColumn) String() string {
	return fmt.Sprintf("drop column %s.%s", c.Table, c.Column.Name)
}

// Warning implements Change.
func (c DropColumn) Warning() string {
	name := c.Table.String() + "." + c.Column.Name

	switch {
	case c.Again == nil:
		return fmt.Sprintf("this drops column %s and its data.", name)
	case c.Column.Generated == "":
		return fmt.Sprintf(
			"%s becomes generated, so it is dropped and added again further down: its stored values are replaced by computed ones, and its indexes and constraints are rebuilt.",
			name,
		)
	case c.Column.Generated != c.Again.Generated:
		return fmt.Sprintf(
			"%s gets a new expression, so it is dropped and added again further down, which rewrites the table and rebuilds its indexes and constraints.",
			name,
		)
	}

	return fmt.Sprintf(
		"%s is computed from a column this plan drops or changes the type of, so it is dropped and added again further down, which rewrites the table and rebuilds its indexes and constraints.",
		name,
	)
}

// RenameColumn renames a column.
type RenameColumn struct {
	quiet
	Table    Ref
	From, To string
}

// String implements Change.
func (c RenameColumn) String() string {
	return fmt.Sprintf("rename column %s.%s to %s", c.Table, c.From, c.To)
}

// AlterColumn changes a column from one definition to another. FromEnum says
// From.Type is a native enum or an array of one, which can cast through text.
// Fill is the expression that replaces NULL in existing rows of a column that
// becomes NOT NULL, which Backfill takes from the column's default.
type AlterColumn struct {
	Table    Ref
	From, To *Column
	FromEnum bool
	Fill     string
}

// Replaces reports whether the column is dropped and added again, which is how
// it becomes generated or gets a new expression. PostgreSQL before 17 can do
// neither in place, and a migration cannot know which version it will run on.
// Indexes and constraints on the column go with it, so the plan drops and makes
// them around this change. A dialect must replace the column exactly when this
// is true.
func (c AlterColumn) Replaces() bool {
	return c.To.Generated != "" && c.From.Generated != c.To.Generated
}

// String implements Change.
func (c AlterColumn) String() string {
	var what []string

	if c.From.Type != c.To.Type {
		what = append(what, fmt.Sprintf("type %s to %s", c.From.Type, c.To.Type))
	}

	if c.From.Nullable != c.To.Nullable {
		what = append(
			what,
			map[bool]string{true: "allow NULL", false: "require a value"}[c.To.Nullable],
		)
	}

	if c.Fill != "" {
		what = append(what, fmt.Sprintf("fill NULL with %s", c.Fill))
	}

	if c.From.Default != c.To.Default {
		what = append(
			what,
			fmt.Sprintf("default %s to %s", orNone(c.From.Default), orNone(c.To.Default)),
		)
	}

	if c.From.Identity != c.To.Identity {
		what = append(
			what,
			map[bool]string{true: "add identity", false: "drop identity"}[c.To.Identity],
		)
	}

	if c.From.Generated != c.To.Generated {
		what = append(
			what,
			fmt.Sprintf(
				"generated expression %s to %s",
				orNone(c.From.Generated),
				orNone(c.To.Generated),
			),
		)
	}

	if c.From.Collation != c.To.Collation {
		what = append(
			what,
			fmt.Sprintf(
				"collation %s to %s",
				orDefault(c.From.Collation),
				orDefault(c.To.Collation),
			),
		)
	}

	return fmt.Sprintf("change column %s.%s: %s", c.Table, c.To.Name, strings.Join(what, ", "))
}

// storedAs says what a value of a column ant made for an earlier default type
// holds, when a change to the type ant maps that Go type to now converts it so,
// and is "" for any other change. PostgreSQL's dialect writes the conversion.
func storedAs(from, to string) string {
	switch from, to = strings.ToLower(from), strings.ToLower(to); {
	case from == "bigint" && to == "interval":
		return "a time.Duration's nanoseconds"
	case from == "bytea" && to == "inet":
		return "a net.IP's bytes"
	case from == "bytea" && (to == "jsonb" || to == "json"):
		return "a json.RawMessage's UTF-8 text"
	}

	return ""
}

// numbersToUUIDs reports whether a change between the two types makes a UUID of
// each whole number, as PostgreSQL's and MySQL's dialects write it: ant keeps a
// UUID in char(36) on MySQL.
func numbersToUUIDs(from, to string) bool {
	from, _, _ = strings.Cut(strings.ToLower(from), "(")
	from = strings.TrimSuffix(from, " unsigned")

	switch from {
	case "smallint", "int", "integer", "bigint":
		to = strings.ToLower(to)

		return to == "uuid" || to == "char(36)"
	}

	return false
}

// Warning implements Change.
func (c AlterColumn) Warning() string {
	var out []string

	switch stored := storedAs(c.From.Type, c.To.Type); {
	case numbersToUUIDs(c.From.Type, c.To.Type):
		out = append(
			out,
			fmt.Sprintf(
				"changing %s.%s from %s to %s makes a UUID of each number: 42 becomes 00000000-0000-0000-0000-00000000002a, here and in the columns of other tables that change with it.",
				c.Table,
				c.To.Name,
				c.From.Type,
				c.To.Type,
			),
		)
	case stored != "":
		out = append(
			out,
			fmt.Sprintf(
				"changing %s.%s from %s to %s reads each value as %s, as ant stored them before it mapped that type to %s: check that the column holds those.",
				c.Table,
				c.To.Name,
				c.From.Type,
				c.To.Type,
				stored,
				c.To.Type,
			),
		)
	case c.From.Type != c.To.Type:
		out = append(
			out,
			fmt.Sprintf(
				"changing %s.%s from %s to %s may fail or lose data, depending on existing values.",
				c.Table,
				c.To.Name,
				c.From.Type,
				c.To.Type,
			),
		)
	}

	if c.From.Nullable && !c.To.Nullable && c.Fill == "" {
		out = append(
			out,
			fmt.Sprintf(
				"%s.%s becomes NOT NULL, which fails if any row holds NULL.",
				c.Table,
				c.To.Name,
			),
		)
	}

	switch {
	case c.Replaces() && c.From.Generated == "":
		out = append(
			out,
			fmt.Sprintf(
				"%s.%s becomes generated, so it is dropped and added again: its stored values are replaced by computed ones, and its indexes and constraints are rebuilt.",
				c.Table,
				c.To.Name,
			),
		)
	case c.Replaces():
		out = append(
			out,
			fmt.Sprintf(
				"%s.%s gets a new expression, so it is dropped and added again, which rewrites the table and rebuilds its indexes and constraints.",
				c.Table,
				c.To.Name,
			),
		)
	}

	return strings.Join(out, " ")
}

// AddPrimaryKey adds a primary key.
type AddPrimaryKey struct {
	quiet
	Table Ref
	Key   *Key
}

// String implements Change.
func (c AddPrimaryKey) String() string { return "add primary key on " + c.Table.String() }

// DropPrimaryKey removes a primary key.
type DropPrimaryKey struct {
	quiet
	Table Ref
	Key   *Key
}

// String implements Change.
func (c DropPrimaryKey) String() string { return "drop primary key on " + c.Table.String() }

// AddUnique adds a unique constraint.
type AddUnique struct {
	Table Ref
	Key   *Key
}

// String implements Change.
func (c AddUnique) String() string {
	return fmt.Sprintf("add unique %s on %s", c.Key.Name, c.Table)
}

// Warning implements Change.
func (c AddUnique) Warning() string {
	return fmt.Sprintf(
		"this fails if %s already holds duplicates of (%s).",
		c.Table,
		strings.Join(c.Key.Columns, ", "),
	)
}

// AddCheck adds a check constraint.
type AddCheck struct {
	Table Ref
	Check *Check
}

// String implements Change.
func (c AddCheck) String() string {
	return fmt.Sprintf("add check %s on %s", c.Check.Name, c.Table)
}

// Warning implements Change.
func (c AddCheck) Warning() string {
	return fmt.Sprintf("this fails if any row of %s breaks the check.", c.Table)
}

// DropConstraint removes a unique or check constraint.
type DropConstraint struct {
	quiet
	Table Ref
	Name  string
}

// String implements Change.
func (c DropConstraint) String() string {
	return fmt.Sprintf("drop constraint %s on %s", c.Name, c.Table)
}

// RenameConstraint renames a constraint.
type RenameConstraint struct {
	quiet
	Table    Ref
	From, To string
}

// String implements Change.
func (c RenameConstraint) String() string {
	return fmt.Sprintf("rename constraint %s on %s to %s", c.From, c.Table, c.To)
}

// CreateIndex adds an index. New means its table is created by the same plan.
// Atomic means the plan must run in one transaction, as a plan that replaces a
// column must, so the index is built in it even if it asks to be concurrent.
type CreateIndex struct {
	Table  Ref
	Index  *Index
	New    bool
	Atomic bool
}

// String implements Change.
func (c CreateIndex) String() string {
	return fmt.Sprintf("create index %s on %s", c.Index.Name, c.Table)
}

// Warning implements Change.
func (c CreateIndex) Warning() string {
	var out []string

	if c.Index.Unique && !c.New {
		out = append(
			out,
			fmt.Sprintf(
				"this fails if %s already holds duplicates for %s.",
				c.Table,
				c.Index.Name,
			),
		)
	}

	if c.Index.Concurrent && !c.New && c.Atomic {
		out = append(
			out,
			fmt.Sprintf(
				"%s is built without CONCURRENTLY, which blocks writes to %s while it builds, because this migration replaces a column and must run in one transaction. To build it online, move it to a migration of its own.",
				c.Index.Name,
				c.Table,
			),
		)
	}

	return strings.Join(out, " ")
}

// RunsOnline reports whether the index builds without blocking writes, which
// PostgreSQL does not allow in a transaction. An index on a new table has no
// writes to block.
func (c CreateIndex) RunsOnline() bool { return c.Index.Concurrent && !c.New && !c.Atomic }

// DropIndex removes an index. Atomic means the plan must run in one
// transaction, as for CreateIndex.
type DropIndex struct {
	quiet
	Table  Ref
	Index  *Index
	Atomic bool
}

// String implements Change.
func (c DropIndex) String() string {
	if c.Index.Invalid {
		return fmt.Sprintf(
			"drop invalid index %s on %s, which a failed CREATE INDEX CONCURRENTLY left",
			c.Index.Name,
			c.Table,
		)
	}

	return fmt.Sprintf("drop index %s on %s", c.Index.Name, c.Table)
}

// RunsOnline reports whether the index goes without blocking writes.
func (c DropIndex) RunsOnline() bool { return c.Index.Concurrent && !c.Atomic }

// RenameIndex renames an index.
type RenameIndex struct {
	quiet
	Table    Ref
	From, To string
}

// String implements Change.
func (c RenameIndex) String() string {
	return fmt.Sprintf("rename index %s on %s to %s", c.From, c.Table, c.To)
}

// AddForeignKey adds a foreign key. New means its table is created by the same
// plan.
type AddForeignKey struct {
	Table Ref
	Key   *ForeignKey
	New   bool
}

// String implements Change.
func (c AddForeignKey) String() string {
	return fmt.Sprintf("add foreign key %s on %s", c.Key.Name, c.Table)
}

// Warning implements Change.
func (c AddForeignKey) Warning() string {
	if c.New {
		return ""
	}

	return fmt.Sprintf("this fails if a row of %s refers to a row that does not exist.", c.Table)
}

// DropForeignKey removes a foreign key.
type DropForeignKey struct {
	quiet
	Table Ref
	Key   *ForeignKey
}

// String implements Change.
func (c DropForeignKey) String() string {
	return fmt.Sprintf("drop foreign key %s on %s", c.Key.Name, c.Table)
}

// CreateEnum creates a native enum type.
type CreateEnum struct {
	quiet
	Enum *Enum
}

// String implements Change.
func (c CreateEnum) String() string { return "create enum " + c.Enum.Name }

// AddEnumValue adds a value to an enum, before value Before if it is set, and
// last otherwise, so that the enum sorts as the models list it. Used says the
// same plan uses the value, which PostgreSQL allows only once the value is
// committed, so the plan cannot run in one transaction.
type AddEnumValue struct {
	Enum   string
	Value  string
	Before string
	Used   bool
}

// String implements Change.
func (c AddEnumValue) String() string {
	return fmt.Sprintf("add value %s to enum %s", c.Value, c.Enum)
}

// Warning implements Change.
func (c AddEnumValue) Warning() string {
	if !c.Used {
		return ""
	}

	return fmt.Sprintf(
		"this migration uses the new value %s of enum %s, which PostgreSQL allows only once the value is committed, so the file runs without a transaction. To keep one, add the value in a migration of its own.",
		c.Value,
		c.Enum,
	)
}

// RunsOnline reports whether the value must be committed before the rest of the
// plan runs.
func (c AddEnumValue) RunsOnline() bool { return c.Used }

// RenameEnumValue renames a value of an enum. The rows that hold it, and the
// defaults and checks that name it, read the new name.
type RenameEnumValue struct {
	quiet
	Enum     string
	From, To string
}

// String implements Change.
func (c RenameEnumValue) String() string {
	return fmt.Sprintf("rename value %s of enum %s to %s", c.From, c.Enum, c.To)
}

// RebuildEnum makes an enum's type again, with the values the models list, and
// moves the columns that have it over, as PostgreSQL can neither remove a value
// nor change the order of those there are.
type RebuildEnum struct {
	// Enum is the enum as the models have it, and Was the values it had.
	Enum *Enum
	Was  []string
	// Columns are the columns that have the type and keep their place, as they
	// are before the plan changes them, and as it leaves them.
	Columns []EnumUse
}

// EnumUse is a column of an enum's type that RebuildEnum moves over.
type EnumUse struct {
	Table    Ref
	From, To *Column
}

// removed returns the values that the enum loses.
func (c RebuildEnum) removed() []string {
	return slices.DeleteFunc(slices.Clone(c.Was), func(value string) bool {
		return slices.Contains(c.Enum.Values, value)
	})
}

// String implements Change.
func (c RebuildEnum) String() string {
	if gone := c.removed(); len(gone) > 0 {
		return fmt.Sprintf("rebuild enum %s without %s", c.Enum.Name, strings.Join(gone, ", "))
	}

	return fmt.Sprintf(
		"rebuild enum %s in the order %s",
		c.Enum.Name,
		strings.Join(c.Enum.Values, ", "),
	)
}

// Warning implements Change.
func (c RebuildEnum) Warning() string {
	gone := c.removed()
	if len(gone) == 0 || len(c.Columns) == 0 {
		return ""
	}

	columns := make([]string, len(c.Columns))

	for i, use := range c.Columns {
		columns[i] = use.Table.String() + "." + use.To.Name
	}

	return fmt.Sprintf(
		"this fails if a row still holds %s in %s. Give those rows another value first, with an UPDATE above it.",
		strings.Join(gone, " or "),
		strings.Join(columns, " or "),
	)
}

// ReorderEnum reports an enum whose values sort in another order than the models
// list, for a person to change. Diff makes a RebuildEnum instead.
type ReorderEnum struct {
	Enum   string
	Values []string // as the models list them
}

// String implements Change.
func (c ReorderEnum) String() string { return "reorder the values of enum " + c.Enum }

// Warning implements Change.
func (c ReorderEnum) Warning() string {
	return fmt.Sprintf(
		"PostgreSQL cannot reorder the values of enum %s to %s. Rebuild the type by hand: create a new one, move the columns over, and drop the old one.",
		c.Enum,
		strings.Join(c.Values, ", "),
	)
}

// AlterSequence changes how a sequence counts. Its current value is kept.
type AlterSequence struct {
	From, To *Sequence
}

// String implements Change. It names both sides of what changed, as a column's
// summary does.
func (c AlterSequence) String() string {
	var what []string

	if c.From.start() != c.To.start() {
		what = append(what, fmt.Sprintf("start %d to %d", c.From.start(), c.To.start()))
	}

	if c.From.increment() != c.To.increment() {
		what = append(what, fmt.Sprintf("increment %d to %d", c.From.increment(), c.To.increment()))
	}

	return fmt.Sprintf("change sequence %s: %s", c.To.Name, strings.Join(what, ", "))
}

// Warning implements Change.
func (c AlterSequence) Warning() string {
	if c.From.start() == c.To.start() {
		return ""
	}

	return fmt.Sprintf(
		"a new start for sequence %s does not move its current value. Run ALTER SEQUENCE ... RESTART by hand if you mean that.",
		c.To.Name,
	)
}

// DropEnum removes an enum.
type DropEnum struct {
	quiet
	Enum string
}

// String implements Change.
func (c DropEnum) String() string { return "drop enum " + c.Enum }

// RemoveEnumValue reports a value gone from an enum, for a person to change.
// Diff makes a RebuildEnum instead.
type RemoveEnumValue struct {
	Enum  string
	Value string
}

// String implements Change.
func (c RemoveEnumValue) String() string {
	return fmt.Sprintf("remove value %s from enum %s", c.Value, c.Enum)
}

// Warning implements Change.
func (c RemoveEnumValue) Warning() string {
	return fmt.Sprintf(
		"PostgreSQL cannot remove value %s from enum %s. Rebuild the type by hand: create a new one, move the columns over, and drop the old one.",
		c.Value,
		c.Enum,
	)
}

// Repartition reports a table whose partitioning changed: added, removed, or
// by another method or key. PostgreSQL cannot change it in place, so it needs a
// person, and has no statements of its own.
type Repartition struct {
	Table    Ref
	From, To *Partition
}

// String implements Change.
func (c Repartition) String() string {
	return fmt.Sprintf(
		"repartition %s: %s to %s",
		c.Table,
		partitioning(c.From),
		partitioning(c.To),
	)
}

// Warning implements Change.
func (c Repartition) Warning() string {
	return fmt.Sprintf(
		"PostgreSQL cannot change how %s is partitioned. Do it by hand: create the new table %s, "+
			"copy the rows over, and swap the names.",
		c.Table,
		partitioning(c.To),
	)
}

// CreateSequence creates a sequence.
type CreateSequence struct {
	quiet
	Sequence *Sequence
}

// String implements Change.
func (c CreateSequence) String() string { return "create sequence " + c.Sequence.Name }

// DropSequence removes a sequence.
type DropSequence struct {
	quiet
	Sequence string
}

// String implements Change.
func (c DropSequence) String() string { return "drop sequence " + c.Sequence }

// SetTableComment changes a table's comment.
type SetTableComment struct {
	quiet
	Table   Ref
	Comment string
}

// String implements Change.
func (c SetTableComment) String() string { return "set comment on table " + c.Table.String() }

// SetColumnComment changes a column's comment.
type SetColumnComment struct {
	quiet
	Table   Ref
	Column  string
	Comment string
}

// String implements Change.
func (c SetColumnComment) String() string {
	return fmt.Sprintf("set comment on column %s.%s", c.Table, c.Column)
}

// orNone names an absent SQL expression, so a summary reads "default true to
// none" rather than dropping the side that has nothing.
func orNone(expr string) string {
	if expr == "" {
		return "none"
	}

	return expr
}

// orDefault names an absent collation, which is the database's default.
func orDefault(collation string) string {
	if collation == "" {
		return "default"
	}

	return collation
}
