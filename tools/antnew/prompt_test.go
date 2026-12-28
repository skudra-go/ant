package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"bufio"
	"fmt"
)

const (
	up    = "\x1b[A"
	down  = "\x1b[B"
	right = "\x1b[C"
	left  = "\x1b[D"
	enter = "\r"
	ctrlC = "\x03"
)

// pressed is a terminal that sends keys, one byte in each read, as a slow line would.
func pressed(keys string) (terminal, *strings.Builder, *int) {
	var (
		out      strings.Builder
		restored int
	)

	return terminal{
		in:    bufio.NewReader(iotest.OneByteReader(strings.NewReader(keys))),
		out:   &out,
		asks:  true,
		marks: unicodeMarks,
		raw:   func() (func(), error) { return func() { restored++ }, nil },
		width: func() int { return 80 },
	}, &out, &restored
}

func TestPickOne(t *testing.T) {
	for keys, want := range map[string]string{
		enter:                          "http",
		down + enter:                   "chi",
		down + down + up + enter:       "chi",
		up + enter:                     "fiber", // round the end
		strings.Repeat(down, 5) + "\n": "http",
		"\x1bOB" + enter:               "chi",  // an arrow in application mode
		"\x1b[1;5B" + enter:            "http", // Ctrl+down is another key
		"3" + enter:                    "gin",
		"9" + enter:                    "http",
		"jjk" + enter:                  "chi",
		"\x1b[F" + enter:               "fiber",
		"\x1b" + down + enter:          "chi", // Escape first
	} {
		term, out, restored := pressed(keys)

		got, err := term.choose("Router", routers)
		if err != nil || got != want {
			t.Errorf("%q picked %q, %v, not %q", keys, got, err, want)
		}

		if *restored != 1 || !strings.HasSuffix(out.String(), showCursor) {
			t.Errorf("%q left the terminal as it was during the question", keys)
		}
	}
}

func TestPickAny(t *testing.T) {
	for keys, want := range map[string]string{
		enter:                               "[docker]", // the default is on
		" " + enter:                         "[]",
		down + " " + enter:                  "[docker otel]",
		"a" + enter:                         "[docker otel ci agents]",
		"aa" + enter:                        "[]",
		" " + up + " " + down + " " + enter: "[docker agents]",
	} {
		term, _, _ := pressed(keys)

		got, err := term.chooseMany("Extras", extras, []string{"docker"})
		if err != nil || fmt.Sprint(got) != want {
			t.Errorf("%q picked %v, %v, not %s", keys, got, err, want)
		}
	}
}

func TestWrite(t *testing.T) {
	refuse := func(text string) error {
		if text == "bad" {
			return errors.New("not that one")
		}

		return nil
	}

	for keys, want := range map[string]string{
		enter:          "shop",
		"café" + enter: "café",
		"shpo" + left + "\x7f" + right + "p" + enter: "shop",
		"abc\x01\x1b[3~" + enter:                     "bc",
		"abc\x15xy" + enter:                          "xy",
		"\x7f" + left + right + enter:                "shop",
		"bad" + enter + "\x7f\x7ftter" + enter:       "btter",
		"a\tb" + enter:                               "ab",
	} {
		term, _, _ := pressed(keys)

		got, err := term.ask("Name", "shop", refuse)
		if err != nil || got != want {
			t.Errorf("%q wrote %q, %v, not %q", keys, got, err, want)
		}
	}

	term, out, _ := pressed("bad" + enter + "\x15" + enter)
	if _, err := term.ask("Name", "shop", refuse); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out.String(), "not that one") {
		t.Errorf("it doesn't say what is wrong:\n%q", out)
	}
}

// Ctrl+C, or a terminal that is gone, ends the question and gives the terminal back.
func TestCanceled(t *testing.T) {
	for _, keys := range []string{ctrlC, down + ctrlC, "", "\x1b", "\x1b["} {
		term, out, restored := pressed(keys)

		if _, err := term.choose("Router", routers); !errors.Is(err, errCanceled) {
			t.Errorf("%q: got %v", keys, err)
		}

		if *restored != 1 || !strings.HasSuffix(out.String(), showCursor) {
			t.Errorf("%q left the terminal as it was during the question", keys)
		}
	}

	term, _, _ := pressed(enter + ctrlC)
	if err := run(t.Context(), nil, term); !errors.Is(err, errCanceled) {
		t.Errorf("run: got %v", err)
	}
}

// A line that wrapped would put the next drawing in the wrong place.
func TestNoLineIsWiderThanTheTerminal(t *testing.T) {
	for _, width := range []int{20, 40, 80} {
		term, out, _ := pressed(strings.Repeat("x", 100) + strings.Repeat(left, 50) + enter)
		term.width = func() int { return width }

		if _, err := term.ask(
			"A question that is longer than some terminals are wide",
			"shop",
			checkModule,
		); err != nil {
			t.Fatal(err)
		}

		term.in = bufio.NewReader(strings.NewReader(strings.Repeat(down, 4) + "a" + enter))

		if _, err := term.chooseMany("Extras", extras, nil); err != nil {
			t.Fatal(err)
		}

		for line := range strings.SplitSeq(plain(out.String()), "\n") {
			for _, part := range strings.Split(line, "\r") {
				if n := len([]rune(part)); n > width {
					t.Errorf("%d letters in a terminal of %d: %q", n, width, part)
				}
			}
		}
	}
}

// plain is text without its escape codes.
func plain(text string) string {
	var out strings.Builder

	for {
		before, after, found := strings.Cut(text, "\x1b[")
		out.WriteString(before)

		if !found {
			return out.String()
		}

		end := strings.IndexFunc(after, func(r rune) bool { return r >= 0x40 && r <= 0x7e })
		text = after[end+1:]
	}
}

// The command printed at the end makes the same project.
func TestCommandRepeatsTheAnswers(t *testing.T) {
	for p := range projects {
		if p.CI && !p.DB.File && !p.Docker {
			continue
		}

		p.Models = slices.Concat([]string{"models", "db/models"})[len(p.Router)%2]

		_, args, _ := strings.Cut(p.command("shop"), "@latest ")
		term, out := quiet()

		if err := run(
			t.Context(),
			append([]string{"-dry-run"}, strings.Fields(args)...),
			term,
		); err != nil {
			t.Fatalf("%s: %v", args, err)
		}

		// .gitkeep isn't listed.
		if got, want := strings.Count(out.String(), "+ "), len(whole(p))-1; got != want {
			t.Fatalf("%s: %d files, not %d", args, got, want)
		}
	}
}
