// Command antfmt spreads out what gofmt and golines leave condensed: a literal
// with many keyed fields, and a wrapped list with several items on one line. They
// only look at line length, so a short line of fields gets past them.
//
//	antfmt [-l] [-d] path...
//
// It also opens up a one-line function on a line that is too long, and puts a blank
// line around statements that span lines, and above an if, for, or switch that does
// not check what the line above it made.
//
// It rewrites the .go files under each path. With -l it only lists the files it
// would change and exits with status 1, for use in a lint step; with -d it prints
// what it would change as a unified diff, and changes nothing either. In GitHub
// Actions each change is also reported as an error annotation on its line.
// testdata, vendor, and hidden folders are skipped.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// mode is what antfmt does with a file it would change.
type mode struct {
	list     bool
	diff     bool
	annotate bool
}

func (m mode) check() bool {
	return m.list || m.diff
}

func main() {
	list := flag.Bool("l", false, "list files that need formatting, and change nothing")
	diff := flag.Bool("d", false, "print the changes as a unified diff, and change nothing")

	flag.Parse()

	m := mode{
		list:     *list,
		diff:     *diff,
		annotate: os.Getenv("GITHUB_ACTIONS") == "true",
	}

	changed := 0

	for _, root := range flag.Args() {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case entry.IsDir() && skipped(path, root):
				return filepath.SkipDir
			case entry.IsDir() || !strings.HasSuffix(path, ".go"):
				return nil
			}

			differs, err := process(path, m)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}

			if differs {
				changed++
			}

			return nil
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}

	if m.check() && changed > 0 {
		fmt.Fprintf(
			os.Stderr,
			"antfmt: %d file(s) need formatting. Run `make fmt`, then commit the result.\n",
			changed,
		)

		os.Exit(1)
	}
}

func skipped(path, root string) bool {
	name := filepath.Base(path)

	return path != root && (name == "testdata" || name == "vendor" || strings.HasPrefix(name, "."))
}

func process(path string, m mode) (bool, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}

	out, err := Format(src)
	if err != nil {
		return false, err
	}

	if bytes.Equal(src, out) {
		return false, nil
	}

	if !m.check() {
		return true, os.WriteFile(path, out, 0o644)
	}

	if m.list {
		fmt.Println(path)
	}

	text, hunks := unified(path, src, out)

	if m.diff {
		fmt.Print(text)
	}

	if m.annotate {
		annotate(path, hunks)
	}

	return true, nil
}

// annotate reports each hunk as a GitHub Actions error on its first changed line,
// so the pull request shows it beside the code.
func annotate(path string, hunks []hunk) {
	name := path

	if root := os.Getenv("GITHUB_WORKSPACE"); root != "" {
		if rel, err := filepath.Rel(root, path); err == nil {
			name = filepath.ToSlash(rel)
		}
	}

	for _, h := range hunks {
		line := 0

		var added []string

		for _, o := range h.ops {
			if o.kind == ' ' {
				continue
			}

			if line == 0 {
				line = min(o.a+1, max(h.aStart+h.aLen-1, 1))
			}

			if o.kind == '+' {
				added = append(added, o.line)
			}
		}

		msg := "Not formatted the way `make fmt` formats it. Run `make fmt`.\nExpected:\n" +
			strings.Join(added, "\n")
		fmt.Printf(
			"::error file=%s,line=%d,title=Needs formatting::%s\n",
			name,
			line,
			escapeAnnotation(msg),
		)
	}
}

// escapeAnnotation escapes a workflow command's message.
func escapeAnnotation(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}
