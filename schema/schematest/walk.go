package schematest

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/skudra-go/ant/schema"
)

// walkTable is the table the walk from seed changes. Each seed has its own, as
// pgx caches what a statement's parameters are by its text, and the same
// column of another seed's table may have had another type.
func walkTable(seed uint64) string { return fmt.Sprintf("%swalk_%d", prefix, seed) }

// walkSeeds are the seeds walk starts from. Each is a different sequence of
// changes, and the same one on every run, so a failure is repeated by its seed.
var walkSeeds = []uint64{1, 2, 3, 4, 5}

// walkSteps is how many changes one walk makes.
const walkSteps = 20

// walks runs a walk for each seed.
func (k *kit) walks() {
	for _, seed := range walkSeeds {
		k.t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) { k.with(t).walk(seed) })
	}
}

// walk takes a table with rows through changes picked at random: a column added,
// nullable or not, of one of the common Go types, a column dropped, a column
// made nullable, an index added or dropped. After each it writes the migration
// as diff does, runs it as up does, checks that drift finds nothing, and that
// no row was lost. It finds what a list of scenarios does not: a change that
// works alone, but not after another.
func (k *kit) walk(seed uint64) {
	r := rand.New(rand.NewPCG(seed, seed))
	walked := walkTable(seed)

	id := column[int64](k, "id")
	id.Identity = true

	table := &schema.Table{
		Name:       walked,
		Columns:    []*schema.Column{id},
		PrimaryKey: &schema.Key{Name: schema.PrimaryKeyName(k.d, walked), Columns: []string{"id"}},
	}

	// kinds holds the Go value each column is written with.
	kinds := map[string]func(step int) any{}

	current := &schema.Schema{}

	defer k.drop(&schema.Schema{Tables: []*schema.Table{table}})

	rows := int64(0)
	added := 0

	for step := range walkSteps {
		next := cloneTable(table)
		what := "create the table"

		if step > 0 {
			what = k.change(r, next, kinds, &added)
		}

		to := &schema.Schema{Tables: []*schema.Table{next}}

		script, err := k.script(current, to)
		k.fatal(err, "seed %d, step %d (%s): diff", seed, step, what)
		k.fatal(k.apply(script), "seed %d, step %d (%s): up\n%s", seed, step, what, script)
		k.matches(to)
		k.count(walked, rows)

		values := row{}

		for _, c := range next.Columns {
			if write := kinds[c.Name]; write != nil {
				values[c.Name] = write(step)
			}
		}

		if len(values) == 0 {
			// A table of only its key: let the database fill it.
			_, err := k.db.ExecContext(k.t.Context(), insertDefaults(k.d, walked))
			k.fatal(err, "seed %d, step %d: insert", seed, step)
		} else {
			k.insert(walked, values)
		}

		rows++

		table, current = next, to
	}
}

// insertDefaults writes a row of defaults alone, as each database spells it.
func insertDefaults(d *schema.Dialect, table string) string {
	if d.Name == "mysql" || d.Name == "mariadb" {
		return "INSERT INTO " + d.Quote(table) + " () VALUES ()"
	}

	return "INSERT INTO " + d.Quote(table) + " DEFAULT VALUES"
}

// change makes one change to t, picked by r among those that apply, and says
// which.
func (k *kit) change(
	r *rand.Rand,
	t *schema.Table,
	kinds map[string]func(step int) any,
	added *int,
) string {
	var others []*schema.Column

	for _, c := range t.Columns {
		if c.Name != "id" {
			others = append(others, c)
		}
	}

	for {
		switch r.IntN(5) {
		case 0, 1:
			*added++
			name := fmt.Sprintf("c%d", *added)
			c, write := k.walkColumn(r.IntN(5), name)
			c.Nullable = r.IntN(2) == 0
			t.Columns = append(t.Columns, c)
			kinds[name] = write

			return fmt.Sprintf("add %s %s, nullable %v", name, c.Type, c.Nullable)
		case 2:
			if len(others) == 0 {
				continue
			}

			c := others[r.IntN(len(others))]
			t.Columns = slices.DeleteFunc(t.Columns, func(o *schema.Column) bool {
				return o.Name == c.Name
			})

			t.Indexes = slices.DeleteFunc(t.Indexes, func(i *schema.Index) bool {
				return i.Parts[0].Column == c.Name
			})

			delete(kinds, c.Name)

			return "drop " + c.Name
		case 3:
			var required []*schema.Column

			for _, c := range others {
				if !c.Nullable {
					required = append(required, c)
				}
			}

			if len(required) == 0 {
				continue
			}

			c := required[r.IntN(len(required))]
			c.Nullable = true

			return "make " + c.Name + " nullable"
		case 4:
			var free []*schema.Column

			for _, c := range others {
				if !slices.ContainsFunc(t.Indexes, func(i *schema.Index) bool {
					return i.Parts[0].Column == c.Name
				}) {
					free = append(free, c)
				}
			}

			if len(free) == 0 || len(t.Indexes) > 0 && r.IntN(2) == 0 {
				if len(t.Indexes) == 0 {
					continue
				}

				i := t.Indexes[r.IntN(len(t.Indexes))]
				t.Indexes = slices.DeleteFunc(t.Indexes, func(o *schema.Index) bool {
					return o == i
				})

				return "drop index " + i.Name
			}

			c := free[r.IntN(len(free))]
			t.Indexes = append(t.Indexes, &schema.Index{
				Name:  schema.IndexName(k.d, t.Name, c.Name),
				Parts: []schema.IndexPart{{Column: c.Name}},
			})

			return "index " + c.Name
		}
	}
}

// walkColumn returns a column of one of the common Go types, and how a row
// writes it.
func (k *kit) walkColumn(kind int, name string) (*schema.Column, func(step int) any) {
	switch kind {
	case 0:
		return column[int64](k, name), func(step int) any { return int64(step) }
	case 1:
		return column[string](k, name, schema.Facets{Length: 50}),
			func(step int) any { return fmt.Sprintf("row %d", step) }
	case 2:
		return column[bool](k, name), func(step int) any { return step%2 == 0 }
	case 3:
		return column[float64](k, name), func(step int) any { return float64(step) + 0.5 }
	}

	return column[time.Time](k, name), func(step int) any {
		return time.Date(2026, 1, 1, step, 0, 0, 0, time.UTC)
	}
}

// cloneTable copies the parts of t a walk changes.
func cloneTable(t *schema.Table) *schema.Table {
	out := *t
	out.Columns = make([]*schema.Column, len(t.Columns))

	for i, c := range t.Columns {
		copied := *c
		out.Columns[i] = &copied
	}

	out.Indexes = slices.Clone(t.Indexes)

	return &out
}
