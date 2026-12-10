package main

import (
	"fmt"
	"strings"
)

// context is how many unchanged lines a hunk shows around a change, as diff -u.
const context = 3

// op is one line of an edit script: kept (' '), deleted ('-') or inserted ('+').
type op struct {
	kind byte
	line string
	a    int // line index in the old text, for ' ' and '-'
	b    int // line index in the new text, for ' ' and '+'
}

// hunk is one @@ block of a unified diff.
type hunk struct {
	aStart int // first old line, 1-based
	aLen   int
	bStart int
	bLen   int
	ops    []op
}

// unified returns a unified diff from old to new, with name in the headers, and
// the hunks it holds. Both are empty when the texts are equal.
func unified(name string, old, new []byte) (string, []hunk) {
	hunks := makeHunks(edits(lines(old), lines(new)))
	if len(hunks) == 0 {
		return "", nil
	}

	var out strings.Builder

	fmt.Fprintf(&out, "--- %s\n+++ %s (formatted)\n", name, name)

	for _, h := range hunks {
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", h.aStart, h.aLen, h.bStart, h.bLen)

		for _, o := range h.ops {
			out.WriteByte(o.kind)
			out.WriteString(o.line)
			out.WriteByte('\n')
		}
	}

	return out.String(), hunks
}

// lines splits text into lines without their newlines. A final newline does not
// make an empty last line.
func lines(text []byte) []string {
	s := strings.TrimSuffix(string(text), "\n")
	if s == "" && len(text) <= 1 {
		if len(text) == 0 {
			return nil
		}

		return []string{""}
	}

	return strings.Split(s, "\n")
}

// edits is Myers' shortest edit script from a to b.
func edits(a, b []string) []op {
	n, m := len(a), len(b)
	maxD := n + m
	offset := maxD + 1
	v := make([]int, 2*maxD+3)

	var trace [][]int

	for d := 0; d <= maxD; d++ {
		trace = append(trace, append([]int(nil), v...))

		for k := -d; k <= d; k += 2 {
			var x int

			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}

			y := x - k

			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}

			v[offset+k] = x

			if x >= n && y >= m {
				return backtrack(a, b, trace, d, offset)
			}
		}
	}

	return nil
}

// backtrack walks the saved frontiers back from the end to recover the script.
func backtrack(a, b []string, trace [][]int, d, offset int) []op {
	x, y := len(a), len(b)

	var rev []op

	for ; d >= 0; d-- {
		v := trace[d]
		k := x - y

		var prevK int

		if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}

		prevX := v[offset+prevK]
		prevY := prevX - prevK

		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, op{
				kind: ' ',
				line: a[x],
				a:    x,
				b:    y,
			})
		}

		if d == 0 {
			break
		}

		if x == prevX {
			y--
			rev = append(rev, op{
				kind: '+',
				line: b[y],
				a:    x,
				b:    y,
			})
		} else {
			x--
			rev = append(rev, op{
				kind: '-',
				line: a[x],
				a:    x,
				b:    y,
			})
		}
	}

	out := make([]op, len(rev))

	for i, o := range rev {
		out[len(rev)-1-i] = o
	}

	return out
}

// makeHunks groups the changes of a script with up to context kept lines around
// them, merging changes whose context would touch.
func makeHunks(script []op) []hunk {
	var hunks []hunk

	i := 0

	for i < len(script) {
		if script[i].kind == ' ' {
			i++

			continue
		}

		start := max(i-context, 0)
		end := i

		// Extend over changes until a run of more than 2*context kept lines.
		for end < len(script) {
			if script[end].kind != ' ' {
				end++

				continue
			}

			run := end
			for run < len(script) && script[run].kind == ' ' {
				run++
			}

			if run == len(script) || run-end > 2*context {
				end = min(end+context, len(script))

				break
			}

			end = run
		}

		hunks = append(hunks, newHunk(script[start:end]))
		i = end
	}

	return hunks
}

func newHunk(ops []op) hunk {
	h := hunk{
		ops:    ops,
		aStart: ops[0].a + 1,
		bStart: ops[0].b + 1,
	}

	for _, o := range ops {
		if o.kind != '+' {
			h.aLen++
		}

		if o.kind != '-' {
			h.bLen++
		}
	}

	// diff -u numbers an empty side by the line before it.
	if h.aLen == 0 {
		h.aStart--
	}

	if h.bLen == 0 {
		h.bStart--
	}

	return h
}
