// Command summary turns the raw benchmark output in results into the tables of
// the README: go run ./summary results.
//
// Each run-N.txt is one run, on a machine of its own, and run-N-database-sql.txt
// is ant without pgxext in the same run. A run gives the median of its rounds for
// each benchmark, and the tables show the mean of the runs.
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

// lead is how far ahead of the next library the best one must be, on average, to
// be marked. It must also be the best in every run. Without either, a row is too
// close to call, and nobody is marked.
const lead = 1.05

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
	plain    bool   // read from the database-sql file
	baseline bool
}

var columns = []column{
	{library: "ant", name: "ant", plain: true},
	{library: "ant", name: "ant-notrack", plain: true},
	{library: "ant", name: "ant-notrack"},
	{library: "gorm", name: "gorm"},
	{library: "bun", name: "bun"},
	{library: "ent", name: "ent"},
	{library: "sql", name: "sql", baseline: true},
	{library: "pgx", name: "pgx", baseline: true},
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
}

// samples holds the values of each benchmark and unit in one file.
type samples map[string]map[string][]float64

// run is one run: with pgxext, and ant without it.
type run struct{ pgx, plain samples }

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

func readRuns(dir string) ([]run, error) {
	var runs []run

	for i := 1; ; i++ {
		name := filepath.Join(dir, fmt.Sprintf("run-%d", i))

		pgx, err := readFile(name + ".txt")
		if os.IsNotExist(err) && len(runs) > 0 {
			return runs, nil
		}

		if err != nil {
			return nil, err
		}

		plain, err := readFile(name + "-database-sql.txt")
		if err != nil {
			return nil, err
		}

		runs = append(runs, run{pgx, plain})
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

// medians returns the median of row in c for each run, or nil if it was not
// measured in all of them.
func medians(runs []run, row string, c column, m metric) []float64 {
	out := make([]float64, 0, len(runs))

	for _, r := range runs {
		from := r.pgx

		if c.plain {
			from = r.plain
		}

		values := slices.Sorted(slices.Values(from[row+"/"+c.name][m.unit]))
		if len(values) == 0 {
			return nil
		}

		half := len(values) / 2

		median := values[half]

		if len(values)%2 == 0 {
			median = (values[half-1] + values[half]) / 2
		}

		out = append(out, median/m.scale)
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

// winner returns the column of the library that is clearly the best in a row, or
// -1 if the row is too close to call. cells holds the medians of each column.
func winner(cells [][]float64) int {
	best := -1

	for i, c := range columns {
		if !c.baseline && cells[i] != nil && (best < 0 || mean(cells[i]) < mean(cells[best])) {
			best = i
		}
	}

	if best < 0 {
		return -1
	}

	for i, c := range columns {
		if c.baseline || cells[i] == nil || c.library == columns[best].library {
			continue
		}

		if mean(cells[i]) < mean(cells[best])*lead {
			return -1
		}

		for n, value := range cells[i] {
			if value <= cells[best][n] {
				return -1
			}
		}
	}

	return best
}

func table(runs []run, m metric) string {
	var out strings.Builder

	fmt.Fprintf(&out, "%s:\n\n", m.title)

	out.WriteString("| | ant | ant<br><sub>NoTracking</sub> | " +
		"ant<br><sub>NoTracking,<br>pgxext</sub> | GORM | Bun | ent | | " +
		"Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |\n")

	out.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |\n")

	for _, row := range rows {
		cells := make([][]float64, len(columns))

		for i, c := range columns {
			cells[i] = medians(runs, row, c, m)
		}

		best := winner(cells)

		out.WriteString("| " + row)

		if best < 0 {
			out.WriteString("<br><sub>too close to call</sub>")
		}

		out.WriteString(" |")

		for i, c := range columns {
			if c.library == "sql" {
				out.WriteString(" |")
			}

			switch {
			case cells[i] == nil:
				out.WriteString(" – |")
			case i == best:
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
