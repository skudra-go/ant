// Package property tests ant with random steps against a plain Go model of what
// the database should hold. A run is named by its seed, and one that fails is cut
// down to the fewest steps that still fail and printed as a Go test.
//
// ANT_PROPERTY_RUNS sets how many seeds each test takes, and ANT_PROPERTY_SEED
// the first of them. The nightly workflow gives a high count and a new first
// seed each night.
package property

import (
	"os"
	"strconv"
	"testing"
	"time"
)

// seeds returns the seeds to run: runs of them unless ANT_PROPERTY_RUNS says how
// many.
func seeds(t *testing.T, runs uint64) []uint64 {
	t.Helper()

	number := func(name string, otherwise uint64) uint64 {
		text := os.Getenv(name)
		if text == "" {
			return otherwise
		}

		n, err := strconv.ParseUint(text, 10, 64)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		return n
	}

	first := number("ANT_PROPERTY_SEED", 1)

	out := make([]uint64, number("ANT_PROPERTY_RUNS", runs))
	for i := range out {
		out[i] = first + uint64(i)
	}

	return out
}

// shrink returns the fewest steps it finds that still fail, and how they fail.
// It leaves out runs of steps, long ones first, and then puts simpler steps in
// place of single ones. It stops after a while, with what it has by then.
func shrink[S any](
	steps []S,
	failure error,
	simpler func(S) [][]S,
	run func([]S) error,
) ([]S, error) {
	deadline := time.Now().Add(time.Minute)

	try := func(candidate []S) bool {
		if time.Now().After(deadline) {
			return false
		}

		err := run(candidate)
		if err == nil {
			return false
		}

		steps, failure = candidate, err

		return true
	}

	// replaced is steps with those from i to j taken out and others put in.
	replaced := func(i, j int, others []S) []S {
		out := make([]S, 0, len(steps)-(j-i)+len(others))
		out = append(out, steps[:i]...)
		out = append(out, others...)

		return append(out, steps[j:]...)
	}

	for again := true; again; {
		again = false

		for size := max(len(steps)/2, 1); size > 0; size /= 2 {
			for i := 0; i+size <= len(steps); {
				if try(replaced(i, i+size, nil)) {
					again = true
				} else {
					i++
				}
			}
		}

		for i := 0; i < len(steps); i++ {
			for _, others := range simpler(steps[i]) {
				if try(replaced(i, i+1, others)) {
					again = true

					break
				}
			}
		}
	}

	return steps, failure
}
