package main

import (
	"bufio"
	"fmt"
	"io"
	"maps"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// terminal is where antnew asks and answers.
type terminal struct {
	in  *bufio.Reader
	out io.Writer
	// asks is false when nobody is there to answer: every question then takes its
	// default.
	asks   bool
	colors bool
}

// hasColors reports whether f shows colors. NO_COLOR turns them off. An old
// Windows console prints the codes as text, so there it has to be a terminal that
// says what it is.
func hasColors(f *os.File) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" || !isTerminal(f) {
		return false
	}

	return runtime.GOOS != "windows" || os.Getenv("WT_SESSION") != "" ||
		os.Getenv("TERM") != "" || os.Getenv("TERM_PROGRAM") != ""
}

func (t terminal) paint(code, text string) string {
	if !t.colors {
		return text
	}

	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (t terminal) bold(text string) string  { return t.paint("1", text) }
func (t terminal) dim(text string) string   { return t.paint("2", text) }
func (t terminal) green(text string) string { return t.paint("32", text) }
func (t terminal) cyan(text string) string  { return t.paint("36", text) }

// line reads an answer, and false once there is no more input.
func (t terminal) line() (string, bool) {
	text, err := t.in.ReadString('\n')

	return strings.TrimSpace(text), err == nil || text != ""
}

// ask asks for a text.
func (t terminal) ask(question, fallback string) string {
	if !t.asks {
		return fallback
	}

	fmt.Fprint(t.out, t.bold(question))

	if fallback != "" {
		fmt.Fprint(t.out, t.dim(" ("+fallback+")"))
	}

	fmt.Fprint(t.out, ": ")

	if text, _ := t.line(); text != "" {
		return text
	}

	return fallback
}

// choose asks for one of list, whose first is the default. It takes a number or a
// name.
func (t terminal) choose(question string, list []choice) string {
	if !t.asks || len(list) == 1 {
		return list[0].name
	}

	t.list(question, list)

	for {
		fmt.Fprint(t.out, "Pick one ", t.dim("(1)"), ": ")

		text, more := t.line()
		if text == "" {
			return list[0].name
		}

		if i := match(text, list); i >= 0 {
			return list[i].name
		}

		fmt.Fprintf(t.out, "%q isn't on the list.\n", text)

		if !more {
			return list[0].name
		}
	}
}

// chooseMany asks for any of list. With no answer it takes fallback.
func (t terminal) chooseMany(question string, list []choice, fallback []string) []string {
	if !t.asks {
		return fallback
	}

	named := "none"

	if len(fallback) > 0 {
		named = strings.Join(fallback, ",")
	}

	t.list(question, list)

	for {
		fmt.Fprint(t.out, "Pick any, such as 1,3, or all, or none ", t.dim("("+named+")"), ": ")

		text, more := t.line()
		if text == "" {
			return fallback
		}

		picked, wrong := matchAll(text, list)
		if wrong == "" {
			return picked
		}

		fmt.Fprintf(t.out, "%q isn't on the list.\n", wrong)

		if !more {
			return fallback
		}
	}
}

func (t terminal) list(question string, list []choice) {
	fmt.Fprintf(t.out, "\n%s\n", t.bold(question))

	for i, c := range list {
		fmt.Fprintf(t.out, "  %s %-10s %s\n", t.cyan(strconv.Itoa(i+1)), c.name, t.dim(c.title))
	}
}

// match returns the place in list of a number or a name, or -1.
func match(text string, list []choice) int {
	if n, err := strconv.Atoi(text); err == nil && n >= 1 && n <= len(list) {
		return n - 1
	}

	return slices.IndexFunc(list, func(c choice) bool { return strings.EqualFold(c.name, text) })
}

// matchAll is match for several, by commas or spaces. wrong is the first that isn't
// in list.
func matchAll(text string, list []choice) (picked []string, wrong string) {
	switch strings.ToLower(text) {
	case "none":
		return nil, ""
	case "all":
		for _, c := range list {
			picked = append(picked, c.name)
		}

		return picked, ""
	}

	for part := range strings.FieldsFuncSeq(text, func(r rune) bool {
		return r == ',' || r == ' '
	}) {
		i := match(part, list)
		if i < 0 {
			return nil, part
		}

		picked = append(picked, list[i].name)
	}

	return picked, ""
}

// tree lists the files.
func (t terminal) tree(dir string, files map[string][]byte) {
	fmt.Fprintf(t.out, "\n%s\n", t.bold(dir+"/"))

	for _, name := range slices.Sorted(maps.Keys(files)) {
		if !strings.HasSuffix(name, ".gitkeep") {
			fmt.Fprintf(t.out, "  %s %s\n", t.green("+"), name)
		}
	}

	fmt.Fprintln(t.out)
}

// next says how to run the project.
func (t terminal) next(dir string, p Project, filesOnly bool) {
	var steps []string

	if dir != "." {
		steps = append(steps, "cd "+dir)
	}

	if filesOnly {
		steps = append(
			steps,
			"go mod init "+p.Module,
			"go mod tidy",
			"go run ./cmd/migrate diff init",
		)
	}

	if p.Docker && (p.OTel || !p.DB.File) {
		steps = append(steps, "docker compose up -d --wait")
	}

	steps = append(steps, "go run ./cmd/migrate up", "go test ./...", "go run ./cmd/server")

	fmt.Fprintf(t.out, "\n%s\n\n", t.bold("Next"))

	if !p.Docker && !p.DB.File {
		fmt.Fprintf(
			t.out,
			"It needs a %s with the databases app and app_test, at the address in LocalDSN\nin %s/store.go.\n\n",
			p.DB.Title,
			p.Store,
		)
	}

	for _, step := range steps {
		fmt.Fprintf(t.out, "  %s\n", t.cyan(step))
	}

	fmt.Fprintf(t.out, "\nREADME.md says where things are. The docs are at https://skudra.net\n")
}
