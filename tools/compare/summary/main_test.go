package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// The cells are in the order of columns, one number for each run.
func TestWinners(t *testing.T) {
	for name, test := range map[string]struct {
		cells [][]float64
		want  []int
	}{
		"ant, in its lowest column only": {
			[][]float64{{90, 90}, {80, 80}, {70, 70}, {100, 100}, {95, 95}, {99, 99}, {60, 60}, {50, 50}},
			[]int{2},
		},
		"another library": {
			[][]float64{{90, 90}, nil, nil, {100, 100}, {50, 50}, {99, 99}, {60, 60}, nil},
			[]int{4},
		},
		"by the average of the runs": {
			[][]float64{{100, 110}, nil, nil, {99, 120}, {150, 150}, {130, 130}, {90, 90}, nil},
			[]int{0},
		},
		"two that show the same number": {
			[][]float64{{133, 133}, {126, 126}, {120.6, 120.6}, {136, 136}, {121.4, 121.4}, {131, 131}, {117, 117}, nil},
			[]int{2, 4},
		},
		"two columns of one library that show the same number": {
			[][]float64{{120.6, 120.6}, {121.4, 121.4}, nil, {136, 136}, {140, 140}, {131, 131}, {117, 117}, nil},
			[]int{0},
		},
		"nothing but the baseline": {
			[][]float64{nil, nil, nil, nil, nil, nil, {60, 60}, {50, 50}},
			nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := winners(test.cells, metrics[0]); !slices.Equal(got, test.want) {
				t.Errorf("marked columns %v, want %v", got, test.want)
			}
		})
	}
}

func TestMeans(t *testing.T) {
	var runs []samples

	for _, text := range []string{
		`goos: linux
BenchmarkFindOne/ant-notrack-pgxext-4 	 100	 3000 ns/op	 2048 B/op	 5 allocs/op
BenchmarkFindOne/ant-notrack-pgxext-4 	 100	 1000 ns/op	 2048 B/op	 5 allocs/op
BenchmarkFindOne/ant-notrack-pgxext-4 	 100	 8000 ns/op	 2048 B/op	 5 allocs/op
PASS`,
		`BenchmarkFindOne/ant-notrack-pgxext-4 	 100	 4000 ns/op	 2048 B/op	 5 allocs/op
BenchmarkFindOne/ant-notrack-pgxext-4 	 100	 6000 ns/op	 2048 B/op	 5 allocs/op`,
	} {
		run, err := parse(strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}

		runs = append(runs, run)
	}

	if got := means(runs, "FindOne", columns[2], metrics[0]); !slices.Equal(got, []float64{4, 5}) {
		t.Errorf("the means are %v, want [4 5]", got)
	}

	if got := means(runs, "FindOne", columns[0], metrics[0]); got != nil {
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
