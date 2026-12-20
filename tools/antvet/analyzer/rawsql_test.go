package analyzer

import (
	"os"
	"path/filepath"
	"testing"
)

// write makes the files of a module under a fresh directory, by their paths.
func write(t *testing.T, files map[string]string) string {
	t.Helper()

	root := t.TempDir()

	for name, text := range files {
		path := filepath.Join(root, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

// TestNamesIn finds WithNaming and WithConvention anywhere in a module's own
// code, as in main, which the package of a raw query does not import (#522).
func TestNamesIn(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{
			name: "naming in main",
			files: map[string]string{
				"go.mod":       "module app\n",
				"main.go":      "package main\n\nvar _ = ant.WithNaming(ant.Naming{})\n",
				"store/raw.go": "package store\n",
			},
			want: true,
		},
		{
			name: "convention in a package",
			files: map[string]string{
				"go.mod":        "module app\n",
				"wire/wire.go":  "package wire\n\nvar _ = ant.WithConvention(rule)\n",
				"store/raw.go":  "package store\n",
				"store/doc.txt": "WithNaming(\n",
			},
			want: true,
		},
		{
			name: "none",
			files: map[string]string{
				"go.mod":       "module app\n",
				"main.go":      "package main\n\nvar _ = ant.Open\n",
				"store/raw.go": "package store\n",
			},
		},
		{
			name: "only in what the module leaves out",
			files: map[string]string{
				"go.mod":                 "module app\n",
				"main.go":                "package main\n",
				"main_test.go":           "package main\n\nvar _ = ant.WithNaming(n)\n",
				"testdata/x/x.go":        "package x\n\nvar _ = ant.WithNaming(n)\n",
				"vendor/v/v.go":          "package v\n\nvar _ = ant.WithNaming(n)\n",
				".hidden/h.go":           "package h\n\nvar _ = ant.WithNaming(n)\n",
				"tools/nested/go.mod":    "module nested\n",
				"tools/nested/nested.go": "package nested\n\nvar _ = ant.WithNaming(n)\n",
			},
		},
	}

	for _, c := range cases {
		if got := namesIn(write(t, c.files)); got != c.want {
			t.Errorf("%s: namesIn = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestModuleDir finds the go.mod above a package, and none for a package
// under testdata, which the go command keeps out of the module above it.
func TestModuleDir(t *testing.T) {
	root := write(t, map[string]string{
		"go.mod":                    "module app\n",
		"store/raw.go":              "package store\n",
		"store/testdata/src/p/p.go": "package p\n",
	})

	if got := moduleDir(filepath.Join(root, "store")); got != root {
		t.Errorf("moduleDir(store) = %q, want %q", got, root)
	}

	if got := moduleDir(filepath.Join(root, "store", "testdata", "src", "p")); got != "" {
		t.Errorf("moduleDir(testdata) = %q, want none", got)
	}
}
