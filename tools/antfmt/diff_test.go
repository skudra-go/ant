package main

import (
	"strings"
	"testing"
)

func TestUnified(t *testing.T) {
	tests := []struct {
		name string
		old  string
		new  string
		want string
	}{
		{
			name: "equal",
			old:  "a\nb\n",
			new:  "a\nb\n",
			want: "",
		},
		{
			name: "one line split",
			old:  "a\nb\nc\nd\ne\n",
			new:  "a\nb\nC1\nC2\nd\ne\n",
			want: "--- f\n+++ f (formatted)\n" +
				"@@ -1,5 +1,6 @@\n a\n b\n-c\n+C1\n+C2\n d\n e\n",
		},
		{
			name: "insert only",
			old:  "a\nb\n",
			new:  "a\n\nb\n",
			want: "--- f\n+++ f (formatted)\n" +
				"@@ -1,2 +1,3 @@\n a\n+\n b\n",
		},
		{
			name: "two hunks far apart",
			old:  "x\n1\n2\n3\n4\n5\n6\n7\n8\ny\n",
			new:  "X\n1\n2\n3\n4\n5\n6\n7\n8\nY\n",
			want: "--- f\n+++ f (formatted)\n" +
				"@@ -1,4 +1,4 @@\n-x\n+X\n 1\n 2\n 3\n" +
				"@@ -7,4 +7,4 @@\n 6\n 7\n 8\n-y\n+Y\n",
		},
		{
			name: "close changes merge",
			old:  "x\n1\n2\n3\ny\n",
			new:  "X\n1\n2\n3\nY\n",
			want: "--- f\n+++ f (formatted)\n" +
				"@@ -1,5 +1,5 @@\n-x\n+X\n 1\n 2\n 3\n-y\n+Y\n",
		},
		{
			name: "from empty",
			old:  "",
			new:  "a\n",
			want: "--- f\n+++ f (formatted)\n" +
				"@@ -0,0 +1,1 @@\n+a\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := unified("f", []byte(tt.old), []byte(tt.new))
			if got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

// TestEditsRebuildBothSides checks the script on inputs with many changes: the
// kept and deleted lines must give the old text, the kept and inserted the new.
func TestEditsRebuildBothSides(t *testing.T) {
	pairs := [][2]string{
		{"a b c a b b a", "c b a b a c"},
		{"", "a b"},
		{"a b", ""},
		{"a a a", "a"},
		{"x y z", "p q r"},
	}

	for _, p := range pairs {
		a := strings.Fields(p[0])
		b := strings.Fields(p[1])

		var gotA, gotB []string

		for _, o := range edits(a, b) {
			if o.kind != '+' {
				gotA = append(gotA, o.line)
			}

			if o.kind != '-' {
				gotB = append(gotB, o.line)
			}
		}

		if strings.Join(gotA, " ") != p[0] || strings.Join(gotB, " ") != p[1] {
			t.Errorf("%q -> %q: rebuilt %q and %q", p[0], p[1], gotA, gotB)
		}
	}
}
