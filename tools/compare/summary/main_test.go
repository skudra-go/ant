package main

import (
	"os"
	"strings"
	"testing"
)

// Each run is ant and the others in one row, in the order of columns.
func TestWinner(t *testing.T) {
	for name, test := range map[string]struct {
		cells [][]float64
		want  int
	}{
		"clear": {
			[][]float64{{90, 90}, {80, 80}, {70, 70}, {100, 100}, {95, 95}, {99, 99}, {60, 60}, {50, 50}},
			2,
		},
		"another library": {
			[][]float64{{90, 90}, nil, nil, {100, 100}, {50, 50}, {99, 99}, {60, 60}, nil},
			4,
		},
		"under 5% ahead": {
			[][]float64{{100, 100}, nil, nil, {120, 120}, {150, 150}, {104, 104}, {90, 90}, nil},
			-1,
		},
		"ahead on average, but not in every run": {
			[][]float64{{100, 100}, nil, nil, {120, 120}, {150, 150}, {99, 200}, {90, 90}, nil},
			-1,
		},
		"close to its own other column": {
			[][]float64{{71, 69}, {70, 70}, nil, {100, 100}, {95, 95}, {99, 99}, {60, 60}, nil},
			0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := winner(test.cells); got != test.want {
				t.Errorf("winner is column %d, want %d", got, test.want)
			}
		})
	}
}

func TestMedians(t *testing.T) {
	read := func(text string) samples {
		s, err := parse(strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}

		return s
	}

	runs := []run{
		{
			pgx: read(`goos: linux
BenchmarkFindOne/ant-notrack-4 	 100	 3000 ns/op	 2048 B/op	 5 allocs/op
BenchmarkFindOne/ant-notrack-4 	 100	 1000 ns/op	 2048 B/op	 5 allocs/op
BenchmarkFindOne/ant-notrack-4 	 100	 9000 ns/op	 2048 B/op	 5 allocs/op
PASS`),
		},
		{
			pgx: read(
				`BenchmarkFindOne/ant-notrack-4 	 100	 4000 ns/op	 2048 B/op	 5 allocs/op
BenchmarkFindOne/ant-notrack-4 	 100	 6000 ns/op	 2048 B/op	 5 allocs/op`,
			),
		},
	}

	notrack := columns[2]

	if got := medians(
		runs,
		"FindOne",
		notrack,
		metrics[0],
	); len(got) != 2 || got[0] != 3 ||
		got[1] != 5 {
		t.Errorf("medians are %v, want [3 5]", got)
	}

	if got := medians(runs, "FindOne", columns[0], metrics[0]); got != nil {
		t.Errorf("a column that was not measured gives %v", got)
	}
}

// The README's tables are the ones this command prints for the committed results.
func TestReadmeShowsTheResults(t *testing.T) {
	runs, err := readRuns("../results")
	if err != nil {
		t.Fatal(err)
	}

	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}

	text := strings.ReplaceAll(string(readme), "\r\n", "\n")

	for _, m := range metrics {
		if !strings.Contains(text, table(runs, m)) {
			t.Errorf(
				"tools/compare/README.md: %q is not what go run ./summary results prints",
				m.title,
			)
		}
	}
}
