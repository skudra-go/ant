// Command summary turns the raw benchmark output in results into the tables of
// the README: go run ./summary results.
//
// Each run-N.txt is one run, on a machine of its own, of several rounds. A run gives
// the mean of its rounds for each benchmark, and the tables show the mean of the runs.
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// metric is one number of a benchmark line, by its unit there.
type metric struct {
	title string
	unit  string
	scale float64
}

var metrics = []metric{
	{"Time per operation, in µs", "ns/op", 1e3},
	{"Memory per operation, in KiB", "B/op", 1 << 10},
	{"Allocations per operation", "allocs/op", 1},
}

// column is one column of the tables. The ant columns are one library.
type column struct {
	library  string
	name     string // the sub-benchmark
	title    string
	sub      string // under the title
	baseline bool
}

var columns = []column{
	{
		library: "ant",
		name:    "ant",
		title:   "ant",
		sub:     "tracking,<br>SaveChanges",
	},
	{
		library: "ant",
		name:    "ant-notrack",
		title:   "ant",
		sub:     "plain",
	},
	{
		library: "ant",
		name:    "ant-notrack-pgxext",
		title:   "ant",
		sub:     "plain,<br>pgxext",
	},
	{library: "gorm", name: "gorm", title: "GORM"},
	{library: "bun", name: "bun", title: "Bun"},
	{library: "ent", name: "ent", title: "ent"},
	{
		library:  "sql",
		name:     "sql",
		title:    "Plain SQL",
		sub:      "database/sql",
		baseline: true,
	},
	{
		library:  "pgx",
		name:     "pgx",
		title:    "Plain SQL",
		sub:      "pgx",
		baseline: true,
	},
}

var rows = []string{
	"Read1000",
	"FindOne",
	"FindVaried",
	"FilteredQuery",
	"Include100",
	"Insert",
	"UpdateOneColumn",
	"LoadEditSave",
	"InsertMany",
	"UpsertMany",
	"Reprice",
	"OrderList",
	"OrderListVaried",
	"OrderPage",
	"OrderPageBusy",
	"Checkout",
	"EditOrder",
	"BestSellers",
}

// notes are marks on a row, which the README explains under the tables.
var notes = map[string]string{"OrderPage": "¹", "OrderPageBusy": "¹"}

// samples holds the values of each benchmark and unit in one file.
type samples map[string]map[string][]float64

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./summary <directory>")
		os.Exit(2)
	}

	runs, err := readRuns(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	for _, m := range metrics {
		fmt.Println(table(runs, m))
	}
}

func readRuns(dir string) ([]samples, error) {
	var runs []samples

	for i := 1; ; i++ {
		name := filepath.Join(dir, fmt.Sprintf("run-%d", i))

		run, err := readFile(name + ".txt")
		if os.IsNotExist(err) && len(runs) > 0 {
			return runs, nil
		}

		if err != nil {
			return nil, err
		}

		runs = append(runs, run)
	}
}

func readFile(name string) (samples, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	return parse(f)
}

// parse reads lines such as
//
//	BenchmarkFindOne/ant-4  10000  108050 ns/op  3362 B/op  46 allocs/op
func parse(r io.Reader) (samples, error) {
	out := samples{}

	lines := bufio.NewScanner(r)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) < 4 || !strings.HasPrefix(fields[0], "Benchmark") {
			continue
		}

		// What follows the last dash is GOMAXPROCS.
		name := strings.TrimPrefix(fields[0], "Benchmark")
		if at := strings.LastIndex(name, "-"); at >= 0 {
			name = name[:at]
		}

		if out[name] == nil {
			out[name] = map[string][]float64{}
		}

		for i := 2; i+1 < len(fields); i += 2 {
			value, err := strconv.ParseFloat(fields[i], 64)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}

			unit := fields[i+1]
			out[name][unit] = append(out[name][unit], value)
		}
	}

	return out, lines.Err()
}

// means returns the mean of row in c for each run, or nil if it was not measured in
// all of them.
func means(runs []samples, row string, c column, m metric) []float64 {
	out := make([]float64, 0, len(runs))

	for _, run := range runs {
		values := run[row+"/"+c.name][m.unit]
		if len(values) == 0 {
			return nil
		}

		out = append(out, mean(values)/m.scale)
	}

	return out
}

func mean(values []float64) float64 {
	sum := 0.0

	for _, v := range values {
		sum += v
	}

	return sum / float64(len(values))
}

// winners returns the columns to mark in a row: the lowest number, and the
// lowest of any other library that shows the same one. cells holds the means of
// each column.
func winners(cells [][]float64, m metric) []int {
	lowest := -1
	best := map[string]int{} // each library's own lowest column

	for i, c := range columns {
		if c.baseline || cells[i] == nil {
			continue
		}

		if at, ok := best[c.library]; !ok || mean(cells[i]) < mean(cells[at]) {
			best[c.library] = i
		}

		if lowest < 0 || mean(cells[i]) < mean(cells[lowest]) {
			lowest = i
		}
	}

	var marked []int

	for i, c := range columns {
		at, ok := best[c.library]

		if ok && at == i && format(mean(cells[i]), m) == format(mean(cells[lowest]), m) {
			marked = append(marked, i)
		}
	}

	return marked
}

func table(runs []samples, m metric) string {
	var out strings.Builder

	fmt.Fprintf(&out, "%s:\n\n", m.title)

	out.WriteString("| |")

	for _, c := range columns {
		if c.library == "sql" {
			out.WriteString(" |")
		}

		out.WriteString(" " + c.title)

		if c.sub != "" {
			out.WriteString("<br><sub>" + c.sub + "</sub>")
		}

		out.WriteString(" |")
	}

	out.WriteString("\n| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |\n")

	for _, row := range rows {
		cells := make([][]float64, len(columns))

		for i, c := range columns {
			cells[i] = means(runs, row, c, m)
		}

		marked := winners(cells, m)

		out.WriteString("| " + row + notes[row] + " |")

		for i, c := range columns {
			if c.library == "sql" {
				out.WriteString(" |")
			}

			switch {
			case cells[i] == nil:
				out.WriteString(" – |")
			case slices.Contains(marked, i):
				out.WriteString(" 🟢 **" + format(mean(cells[i]), m) + "** |")
			default:
				out.WriteString(" " + format(mean(cells[i]), m) + " |")
			}
		}

		out.WriteString("\n")
	}

	return out.String()
}

// format writes three digits or more, with commas, and allocations whole.
func format(v float64, m metric) string {
	if v < 100 && m.unit != "allocs/op" {
		return strconv.FormatFloat(v, 'f', 1, 64)
	}

	text := strconv.FormatFloat(v, 'f', 0, 64)
	if len(text) > 3 {
		text = text[:len(text)-3] + "," + text[len(text)-3:]
	}

	return text
}
