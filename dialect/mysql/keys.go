package mysql

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/skudra-go/ant/schema"
)

// maxKeyBytes is the most bytes InnoDB keeps of one key, over all its columns.
const maxKeyBytes = 3072

// keyKind is what a key is for, since MariaDB takes some that MySQL refuses.
type keyKind int

const (
	primaryKey keyKind = iota
	uniqueKey
	plainKey
)

// keyLengths refuses a key the server would: one on a text or blob column, which
// it indexes only by a prefix (error 1170), and one longer than it keeps (error
// 1071). DDL here runs outside a transaction, so up failed after it had made the
// table, and left it without the key (#476).
//
// MariaDB keeps a unique key of any length as a hash, and cuts a column of a plain
// index, a text one too, to the length it can keep.
func (p parts) keyLengths(changes []schema.Change, to *schema.Schema) error {
	var problems []error

	check := func(table *schema.Table, kind keyKind, name string, columns []string) {
		if table != nil {
			problems = append(problems, p.keyLength(table, kind, name, columns))
		}
	}

	index := func(table *schema.Table, i *schema.Index) {
		kind := plainKey

		if i.Unique {
			kind = uniqueKey
		}

		var columns []string

		for _, part := range i.Parts {
			if part.Column != "" {
				columns = append(columns, part.Column)
			}
		}

		check(table, kind, i.Name, columns)
	}

	keys := func(table *schema.Table, with func(columns []string) bool) {
		if k := table.PrimaryKey; k != nil && with(k.Columns) {
			check(table, primaryKey, k.Name, k.Columns)
		}

		for _, k := range table.Uniques {
			if with(k.Columns) {
				check(table, uniqueKey, k.Name, k.Columns)
			}
		}
	}

	for _, c := range changes {
		switch c := c.(type) {
		case schema.CreateTable:
			// Its indexes come as changes of their own.
			keys(c.Table, func([]string) bool { return true })
		case schema.AddPrimaryKey:
			check(to.Table(c.Table), primaryKey, c.Key.Name, c.Key.Columns)
		case schema.AddUnique:
			check(to.Table(c.Table), uniqueKey, c.Key.Name, c.Key.Columns)
		case schema.CreateIndex:
			index(to.Table(c.Table), c.Index)
		case schema.AlterColumn:
			table := to.Table(c.Table)
			if table == nil || c.From.Type == c.To.Type && c.From.Collation == c.To.Collation {
				continue
			}

			has := func(columns []string) bool { return slices.Contains(columns, c.To.Name) }
			keys(table, has)

			for _, i := range table.Indexes {
				if slices.ContainsFunc(i.Parts, func(part schema.IndexPart) bool {
					return part.Column == c.To.Name
				}) {
					index(table, i)
				}
			}
		}
	}

	return errors.Join(problems...)
}

func (p parts) keyLength(
	table *schema.Table,
	kind keyKind,
	name string,
	columns []string,
) error {
	if p.maria && kind == uniqueKey {
		return nil
	}

	server := "MySQL"

	if p.maria {
		server = "MariaDB"
	}

	total := 0

	for _, column := range columns {
		c := table.Column(column)
		if c == nil {
			continue
		}

		size, whole := keyBytes(c)
		if !whole && p.maria && kind == plainKey {
			size, whole = maxKeyBytes, true
		}

		if !whole {
			return fmt.Errorf(
				"%w: %s keeps only a prefix of a %s column in a key, so %s cannot be on %s.%s: "+
					"give the column a length, as Length(255), or take the key off the model",
				schema.ErrUnsupported,
				server,
				c.Type,
				name,
				table.Ref(),
				column,
			)
		}

		if p.maria && kind == plainKey {
			size = min(size, maxKeyBytes)
		}

		total += size
	}

	if total <= maxKeyBytes {
		return nil
	}

	return fmt.Errorf(
		"%w: %s keeps at most %d bytes of a key, and %s on %s (%s) can take %d, at up to four "+
			"bytes a character in utf8mb4: give the columns a shorter Length, or a Collation "+
			"with fewer bytes a character",
		schema.ErrUnsupported,
		server,
		maxKeyBytes,
		name,
		table.Ref(),
		strings.Join(columns, ", "),
		total,
	)
}

// keyBytes returns the most bytes a column takes in a key, or 0 for a type too
// short to matter, and whether a key can hold the whole column.
func keyBytes(c *schema.Column) (size int, whole bool) {
	kind := strings.ToLower(strings.TrimSpace(c.Type))
	name, rest, _ := strings.Cut(kind, "(")
	name, _, _ = strings.Cut(strings.TrimSpace(name), " ")

	switch name {
	case "tinytext", "text", "mediumtext", "longtext",
		"tinyblob", "blob", "mediumblob", "longblob", "json":
		return 0, false
	case "varchar", "char", "varbinary", "binary":
	default:
		return 0, true
	}

	digits, options, _ := strings.Cut(rest, ")")

	n, err := strconv.Atoi(strings.TrimSpace(digits))
	if err != nil {
		return 0, true
	}

	if strings.HasSuffix(name, "binary") {
		return n, true
	}

	return n * charBytes(c.Collation, options), true
}

// charBytes returns the most bytes a character takes in a collation, or in the
// character set a type's options name. A column with neither has the database's,
// which is utf8mb4 unless someone chose another. One ant does not know counts as
// one byte, so that no key the server would take is refused.
func charBytes(collation, options string) int {
	set := strings.ToLower(collation)

	if set == "" {
		words := strings.Fields(options)

		for i, word := range words {
			if (word == "set" || word == "charset" || word == "collate") && i+1 < len(words) {
				set = words[i+1]
			}
		}
	}

	switch {
	case set == "", strings.HasPrefix(set, "utf8mb4"), strings.HasPrefix(set, "uca1400"):
		return 4
	case strings.HasPrefix(set, "utf8"):
		return 3
	default:
		return 1
	}
}
