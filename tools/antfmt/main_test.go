package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	// crowded has an if right below a statement it does not check.
	crowded = "package p\n\nfunc f(a, b int) int {\n\ta++\n\tif b > 1 {\n\t\treturn a\n\t}\n\n\treturn b\n}\n"
	airy    = "package p\n\nfunc f(a, b int) int {\n\ta++\n\n\tif b > 1 {\n\t\treturn a\n\t}\n\n\treturn b\n}\n"
)

// tree writes files under a new folder and returns it.
func tree(t *testing.T, files map[string]string) string {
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

func content(t *testing.T, root, name string) string {
	t.Helper()

	text, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}

	return string(text)
}

// TestRunRewrites checks that the files that need it are written again, that the
// folders antfmt skips are left alone, and that a second run changes nothing.
func TestRunRewrites(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "")

	root := tree(t, map[string]string{
		"a.go":            crowded,
		"sub/b.go":        crowded,
		"notes.txt":       crowded,
		"testdata/c.go":   crowded,
		"vendor/d.go":     crowded,
		".hidden/e.go":    crowded,
		"sub/vendor/f.go": crowded,
	})

	for range 2 {
		var stdout, stderr bytes.Buffer

		if status := run([]string{root}, &stdout, &stderr); status != 0 {
			t.Fatalf("status %d: %s", status, &stderr)
		}

		if stdout.Len()+stderr.Len() > 0 {
			t.Errorf("printed %q and %q", &stdout, &stderr)
		}

		for _, name := range []string{"a.go", "sub/b.go"} {
			if got := content(t, root, name); got != airy {
				t.Errorf("%s is\n%s", name, got)
			}
		}
	}

	for _, name := range []string{
		"notes.txt", "testdata/c.go", "vendor/d.go", ".hidden/e.go", "sub/vendor/f.go",
	} {
		if content(t, root, name) != crowded {
			t.Errorf("%s was changed", name)
		}
	}
}

// TestRunSkipsOnlyBelowTheRoot checks that a root of a name that is skipped is
// still read, as the user named it.
func TestRunSkipsOnlyBelowTheRoot(t *testing.T) {
	root := tree(t, map[string]string{"testdata/a.go": crowded})

	if status := run(
		[]string{filepath.Join(root, "testdata")},
		&bytes.Buffer{},
		&bytes.Buffer{},
	); status != 0 {
		t.Fatalf("status %d", status)
	}

	if got := content(t, root, "testdata/a.go"); got != airy {
		t.Errorf("the file is\n%s", got)
	}
}

// TestRunChecks checks that -l and -d report what would change, fail, and write
// nothing.
func TestRunChecks(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "")

	root := tree(t, map[string]string{"a.go": crowded, "b.go": airy})
	path := filepath.Join(root, "a.go")

	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"-l"}, path + "\n"},
		{[]string{"-d"}, "--- " + path + "\n+++ " + path + " (formatted)\n"},
		{[]string{"-l", "-d"}, path + "\n--- " + path + "\n"},
	} {
		var stdout, stderr bytes.Buffer

		if status := run(append(tt.args, root), &stdout, &stderr); status != 1 {
			t.Errorf("%v: status %d", tt.args, status)
		}

		if !strings.HasPrefix(stdout.String(), tt.want) {
			t.Errorf("%v printed\n%s\nwant it to begin with\n%s", tt.args, &stdout, tt.want)
		}

		if strings.Contains(stdout.String(), "b.go") {
			t.Errorf("%v names a file that needs nothing:\n%s", tt.args, &stdout)
		}

		if !strings.Contains(stderr.String(), "1 file(s) need formatting") {
			t.Errorf("%v: stderr %q", tt.args, &stderr)
		}

		if content(t, root, "a.go") != crowded {
			t.Fatalf("%v changed the file", tt.args)
		}
	}

	if status := run(
		[]string{"-l", filepath.Join(root, "b.go")},
		&bytes.Buffer{},
		&bytes.Buffer{},
	); status != 0 {
		t.Errorf("a file that needs nothing: status %d", status)
	}
}

// TestRunAnnotates checks the line and the escaping of the errors GitHub Actions
// shows beside the code.
func TestRunAnnotates(t *testing.T) {
	root := tree(t, map[string]string{
		"sub/a.go": strings.Replace(crowded, "a++", "a %= 2", 1),
	})

	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_WORKSPACE", root)

	var stdout bytes.Buffer

	if status := run([]string{"-l", root}, &stdout, &bytes.Buffer{}); status != 1 {
		t.Errorf("status %d", status)
	}

	_, got, _ := strings.Cut(stdout.String(), "\n")

	if !strings.HasPrefix(got, "::error file=sub/a.go,line=5,title=Needs formatting::") {
		t.Errorf("the annotation is %q", got)
	}

	if !strings.Contains(got, "%0AExpected:%0A") || strings.Count(got, "\n") != 1 {
		t.Errorf("the message has a raw line break: %q", got)
	}

	if got := escapeAnnotation("50%\r\n"); got != "50%25%0D%0A" {
		t.Errorf("escaped %q", got)
	}
}

// TestRunFails checks the status of what stops the command.
func TestRunFails(t *testing.T) {
	root := tree(t, map[string]string{"bad.go": "package p\n\nfunc {\n"})

	for _, tt := range []struct {
		name   string
		args   []string
		status int
		want   string
	}{
		{"a file that does not parse", []string{root}, 2, "bad.go"},
		{"a path that is not there", []string{filepath.Join(root, "none")}, 2, "none"},
		{"a flag it lacks", []string{"-x"}, 2, "-x"},
		{"help", []string{"-h"}, 0, "Usage of antfmt"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer

			if status := run(tt.args, &bytes.Buffer{}, &stderr); status != tt.status {
				t.Errorf("status %d, want %d", status, tt.status)
			}

			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr %q lacks %q", &stderr, tt.want)
			}
		})
	}
}
