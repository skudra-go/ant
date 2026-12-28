package main

import (
	"bufio"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/term"
)

// terminal is where antnew asks and answers.
type terminal struct {
	in  *bufio.Reader
	out io.Writer
	// asks is false when nobody is there to answer: every question then takes its
	// default.
	asks   bool
	colors bool
	marks  marks

	// raw makes the terminal send each key as it is pressed, until restore. It is nil
	// where the arrow keys can't work: answers are then typed, a line for each.
	raw   func() (restore func(), err error)
	width func() int
}

// newTerminal looks at what the program was started in. TERM=dumb and NO_COLOR are
// kept to.
func newTerminal(in, out *os.File) terminal {
	t := terminal{
		in:    bufio.NewReader(in),
		out:   out,
		asks:  term.IsTerminal(int(in.Fd())) && term.IsTerminal(int(out.Fd())),
		marks: asciiMarks,
	}

	escapes := term.IsTerminal(int(out.Fd())) && os.Getenv("TERM") != "dumb" && drawsEscapes(out)

	t.colors = escapes && os.Getenv("NO_COLOR") == ""

	if !escapes || !t.asks {
		return t
	}

	if drawsUnicode() {
		t.marks = unicodeMarks
	}

	t.raw = func() (func(), error) {
		before, err := term.MakeRaw(int(in.Fd()))
		if err != nil {
			return nil, err
		}

		return func() { _ = term.Restore(int(in.Fd()), before) }, nil
	}

	t.width = func() int {
		width, _, err := term.GetSize(int(out.Fd()))
		if err != nil || width <= 0 {
			return 80
		}

		return width
	}

	return t
}

func (t terminal) paint(code, text string) string {
	if !t.colors {
		return text
	}

	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (t terminal) bold(text string) string   { return t.paint("1", text) }
func (t terminal) dim(text string) string    { return t.paint("2", text) }
func (t terminal) green(text string) string  { return t.paint("32", text) }
func (t terminal) cyan(text string) string   { return t.paint("36", text) }
func (t terminal) red(text string) string    { return t.paint("31", text) }
func (t terminal) yellow(text string) string { return t.paint("33", text) }

// inverse is no color, so it stays under NO_COLOR: it is where the cursor is.
func (t terminal) inverse(text string) string { return "\x1b[7m" + text + "\x1b[0m" }

// line reads an answer, and false once there is no more input.
func (t terminal) line() (string, bool) {
	text, err := t.in.ReadString('\n')

	return strings.TrimSpace(text), err == nil || text != ""
}

// ask asks for a text that check takes.
func (t terminal) ask(question, fallback string, check func(string) error) (string, error) {
	if !t.asks {
		return fallback, nil
	}

	if t.raw != nil {
		return t.write(question, fallback, check)
	}

	for {
		fmt.Fprint(t.out, t.bold(question), t.dim(" ("+fallback+")"), ": ")

		text, more := t.line()
		if text == "" {
			text = fallback
		}

		err := check(text)
		if err == nil || !more {
			return text, err
		}

		fmt.Fprintln(t.out, err)
	}
}

// choose asks for one of list, whose first is the default. Without the arrow keys it
// takes a number or a name.
func (t terminal) choose(question string, list []choice) (string, error) {
	if !t.asks || len(list) == 1 {
		return list[0].name, nil
	}

	if t.raw != nil {
		return t.pickOne(question, list)
	}

	t.list(question, list)

	for {
		fmt.Fprint(t.out, "Pick one ", t.dim("(1)"), ": ")

		text, more := t.line()
		if text == "" {
			return list[0].name, nil
		}

		if i := match(text, list); i >= 0 {
			return list[i].name, nil
		}

		fmt.Fprintf(t.out, "%q isn't on the list.\n", text)

		if !more {
			return list[0].name, nil
		}
	}
}

// chooseMany asks for any of list. With no answer it takes fallback.
func (t terminal) chooseMany(question string, list []choice, fallback []string) ([]string, error) {
	if !t.asks {
		return fallback, nil
	}

	if t.raw != nil {
		return t.pickAny(question, list, fallback)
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
			return fallback, nil
		}

		picked, wrong := matchAll(text, list)
		if wrong == "" {
			return picked, nil
		}

		fmt.Fprintf(t.out, "%q isn't on the list.\n", wrong)

		if !more {
			return fallback, nil
		}
	}
}

func (t terminal) list(question string, list []choice) {
	fmt.Fprintf(t.out, "\n%s\n", t.bold(question))

	for i, c := range list {
		about := c.title

		if c.note != "" {
			about += ", " + c.note
		}

		fmt.Fprintf(t.out, "  %s %-10s %s\n", t.cyan(strconv.Itoa(i+1)), c.name, t.dim(about))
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
			"It needs a %s with the databases app and app_test, at the address in LocalDSN\nin %s/db.go.\n\n",
			p.DB.Title,
			p.Models,
		)
	}

	for _, step := range steps {
		fmt.Fprintf(t.out, "  %s\n", t.cyan(step))
	}

	if t.asks {
		fmt.Fprintf(t.out, "\nThe same again, with no questions:\n\n  %s\n", t.dim(p.command(dir)))
	}

	fmt.Fprintf(t.out, "\nREADME.md says where things are. The docs are at https://antorm.dev\n")
}
