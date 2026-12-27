package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
)

// errCanceled ends antnew after Ctrl+C or Ctrl+D at a question.
var errCanceled = errors.New("canceled")

// key is a key that does something in a question. keyRune is any other: it types.
type key int

const (
	keyRune key = iota
	keyUp
	keyDown
	keyLeft
	keyRight
	keyHome
	keyEnd
	keyEnter
	keyBackspace
	keyDelete
	keyClear
	keyCancel
)

// controls are the keys that arrive as one byte.
var controls = map[rune]key{
	'\r':   keyEnter,
	'\n':   keyEnter,
	0x01:   keyHome,      // Ctrl+A
	0x02:   keyLeft,      // Ctrl+B
	0x03:   keyCancel,    // Ctrl+C
	0x04:   keyCancel,    // Ctrl+D
	0x05:   keyEnd,       // Ctrl+E
	0x06:   keyRight,     // Ctrl+F
	'\b':   keyBackspace, // Ctrl+H
	0x0e:   keyDown,      // Ctrl+N
	0x10:   keyUp,        // Ctrl+P
	0x15:   keyClear,     // Ctrl+U
	'\x7f': keyBackspace,
}

// sequences are the keys that arrive as ESC [ or ESC O, and then this.
var sequences = map[string]key{
	"A":  keyUp,
	"B":  keyDown,
	"C":  keyRight,
	"D":  keyLeft,
	"H":  keyHome,
	"F":  keyEnd,
	"1~": keyHome,
	"3~": keyDelete,
	"4~": keyEnd,
	"7~": keyHome,
	"8~": keyEnd,
}

// readKey reads the next key that means something. A terminal in raw mode sends an
// arrow as an escape sequence, which may arrive in more than one read, so what
// follows ESC decides and not how fast it came. Escape itself does nothing.
func readKey(in *bufio.Reader) (key, rune, error) {
	for {
		r, _, err := in.ReadRune()
		if err != nil {
			return 0, 0, err
		}

		if k, ok := controls[r]; ok {
			return k, 0, nil
		}

		if r != '\x1b' {
			if unicode.IsPrint(r) {
				return keyRune, r, nil
			}

			continue
		}

		opens, _, err := in.ReadRune()
		if err != nil {
			return 0, 0, err
		}

		if opens != '[' && opens != 'O' {
			if err := in.UnreadRune(); err != nil {
				return 0, 0, err
			}

			continue
		}

		var sequence strings.Builder

		for {
			b, err := in.ReadByte()
			if err != nil {
				return 0, 0, err
			}

			sequence.WriteByte(b)

			// The byte that ends a sequence, after its numbers.
			if b >= 0x40 && b <= 0x7e {
				break
			}
		}

		if k, ok := sequences[sequence.String()]; ok {
			return k, 0, nil
		}
	}
}

// marks are the shapes a question is drawn with.
type marks struct {
	active, done, failed, bar, end, on, off, checked, unchecked, arrows string
}

var (
	unicodeMarks = marks{
		active:    "◆",
		done:      "◇",
		failed:    "▲",
		bar:       "│",
		end:       "└",
		on:        "●",
		off:       "○",
		checked:   "◼",
		unchecked: "◻",
		arrows:    "↑/↓",
	}

	asciiMarks = marks{
		active:    "*",
		done:      "o",
		failed:    "x",
		bar:       "|",
		end:       "-",
		on:        ">",
		off:       " ",
		checked:   "[x]",
		unchecked: "[ ]",
		arrows:    "up/down",
	}
)

const (
	hideCursor = "\x1b[?25l"
	showCursor = "\x1b[?25h"
)

// screen draws a question over its last drawing.
type screen struct {
	out   io.Writer
	width int
	lines int
}

func (s *screen) draw(lines ...string) {
	if s.lines > 1 {
		fmt.Fprintf(s.out, "\x1b[%dA", s.lines-1)
	}

	// Raw mode sends \n as it is, which moves down and not to the left.
	fmt.Fprint(s.out, "\r\x1b[J", strings.Join(lines, "\r\n"))

	s.lines = len(lines)
}

// fit cuts text to what is left of a line after used columns. A line that wraps
// would take two, and the next drawing would land one line too low.
func (s *screen) fit(text string, used int) string {
	room := max(s.width-used-1, 1)
	if letters := []rune(text); len(letters) > room {
		return string(letters[:room-1]) + "…"
	}

	return text
}

// question runs one question in raw mode: draw shows it, and press takes a key and
// says whether that answered it. The answer then stays on the screen in one line.
func (t terminal) question(
	title string,
	draw func(*screen) []string,
	press func(key, rune) bool,
	answer func() string,
) error {
	restore, err := t.raw()
	if err != nil {
		return err
	}

	s := &screen{out: t.out, width: t.width()}
	head := func(mark string) string { return mark + "  " + t.bold(s.fit(title, 3)) }

	fmt.Fprint(t.out, hideCursor)

	defer func() {
		fmt.Fprint(t.out, "\r\n", showCursor)
		restore()
	}()

	for {
		s.draw(append([]string{head(t.cyan(t.marks.active))}, draw(s)...)...)

		k, r, err := readKey(t.in)
		if err != nil || k == keyCancel {
			s.draw(head(t.red(t.marks.failed)), t.dim(t.marks.bar+"  canceled"))

			return errors.Join(errCanceled, ignoreEOF(err))
		}

		if press(k, r) {
			s.draw(
				head(t.green(t.marks.done)),
				t.dim(t.marks.bar+"  "+s.fit(answer(), 3)),
				t.dim(t.marks.bar),
			)

			return nil
		}
	}
}

func ignoreEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}

	return err
}

// hint is the last line of a question: the keys it takes.
func (t terminal) hint(s *screen, text string) string {
	return t.cyan(t.marks.end) + "  " + t.dim(s.fit(text, 3))
}

// write asks for a text. The fallback shows until something is typed, and enter
// takes it. check refuses an answer, and says why under it.
func (t terminal) write(title, fallback string, check func(string) error) (string, error) {
	var (
		typed   []rune
		at      int
		problem error
	)

	value := func() string {
		if text := strings.TrimSpace(string(typed)); text != "" {
			return text
		}

		return fallback
	}

	draw := func(s *screen) []string {
		// The cursor is drawn, as the real one is hidden.
		line := t.inverse(" ") + t.dim(s.fit(fallback, 4))

		if len(typed) > 0 {
			letters := append(slices.Clone(typed), ' ')
			first := max(0, at-max(s.width-6, 1))
			last := min(len(letters), first+max(s.width-4, 1))

			line = string(letters[first:at]) +
				t.inverse(string(letters[at])) +
				string(letters[min(at+1, last):last])
		}

		below := t.hint(s, "enter to accept")

		if problem != nil {
			below = t.yellow(t.marks.end + "  " + s.fit(problem.Error(), 3))
		}

		return []string{t.cyan(t.marks.bar) + "  " + line, below}
	}

	press := func(k key, r rune) bool {
		if k == keyEnter {
			problem = check(value())

			return problem == nil
		}

		problem = nil

		switch k {
		case keyRune:
			typed = slices.Insert(typed, at, r)
			at++
		case keyBackspace:
			if at > 0 {
				at--
				typed = slices.Delete(typed, at, at+1)
			}
		case keyDelete:
			if at < len(typed) {
				typed = slices.Delete(typed, at, at+1)
			}
		case keyClear:
			typed, at = nil, 0
		case keyLeft:
			at = max(at-1, 0)
		case keyRight:
			at = min(at+1, len(typed))
		case keyHome:
			at = 0
		case keyEnd:
			at = len(typed)
		}

		return false
	}

	err := t.question(title, draw, press, value)

	return value(), err
}

// move returns the place in a list of n that k, or a j or a k, leads to from at.
func move(k key, r rune, at, n int) int {
	switch {
	case k == keyUp, r == 'k':
		return (at + n - 1) % n
	case k == keyDown, r == 'j':
		return (at + 1) % n
	case k == keyHome:
		return 0
	case k == keyEnd:
		return n - 1
	case r >= '1' && int(r-'1') < n:
		return int(r - '1')
	}

	return at
}

// option draws one line of a list.
func (t terminal) option(s *screen, c choice, mark string, current bool) string {
	title, note := s.fit(c.title, len([]rune(mark))+4), ""

	if current && c.note != "" {
		if used := len([]rune(mark+title)) + 5; s.width-used > 10 {
			note = " " + t.dim(s.fit(c.note, used))
		}
	}

	if current {
		mark = t.cyan(mark)
	} else {
		mark, title = t.dim(mark), t.dim(title)
	}

	return t.cyan(t.marks.bar) + "  " + mark + " " + title + note
}

// pickOne asks for one of list with the arrow keys, starting at the first.
func (t terminal) pickOne(title string, list []choice) (string, error) {
	at := 0

	draw := func(s *screen) []string {
		lines := make([]string, 0, len(list)+1)

		for i, c := range list {
			mark := t.marks.off

			if i == at {
				mark = t.marks.on
			}

			lines = append(lines, t.option(s, c, mark, i == at))
		}

		return append(lines, t.hint(s, t.marks.arrows+" to move, enter to pick"))
	}

	press := func(k key, r rune) bool {
		at = move(k, r, at, len(list))

		return k == keyEnter
	}

	err := t.question(title, draw, press, func() string { return list[at].title })

	return list[at].name, err
}

// pickAny asks for any of list, with those in picked on from the start.
func (t terminal) pickAny(title string, list []choice, picked []string) ([]string, error) {
	at, on := 0, make([]bool, len(list))

	for i, c := range list {
		on[i] = slices.Contains(picked, c.name)
	}

	chosen := func(of func(choice) string) []string {
		var found []string

		for i, c := range list {
			if on[i] {
				found = append(found, of(c))
			}
		}

		return found
	}

	draw := func(s *screen) []string {
		lines := make([]string, 0, len(list)+1)

		for i, c := range list {
			mark := t.marks.unchecked

			if on[i] {
				mark = t.marks.checked
			}

			lines = append(lines, t.option(s, c, mark, i == at))
		}

		return append(
			lines,
			t.hint(s, t.marks.arrows+" to move, space to switch, a for all, enter to go on"),
		)
	}

	press := func(k key, r rune) bool {
		switch r {
		case ' ':
			on[at] = !on[at]
		case 'a':
			all := !slices.Contains(on, false)

			for i := range on {
				on[i] = !all
			}
		default:
			at = move(k, r, at, len(list))
		}

		return k == keyEnter
	}

	answer := func() string {
		if titles := chosen(func(c choice) string { return c.title }); len(titles) > 0 {
			return strings.Join(titles, ", ")
		}

		return "none"
	}

	err := t.question(title, draw, press, answer)

	return chosen(func(c choice) string { return c.name }), err
}

// frames are the pictures of a step that runs.
var frames = []string{"◒", "◐", "◓", "◑"}

// step says what runs while work does. At a terminal the line moves, as fetching
// modules can take a minute and would look like it hangs.
func (t terminal) step(what string, work func() error) error {
	if t.raw == nil || t.marks != unicodeMarks {
		fmt.Fprintln(t.out, t.dim(what))

		return work()
	}

	line := (&screen{width: t.width()}).fit(what, 3)
	stop, stopped := make(chan struct{}), make(chan struct{})

	go func() {
		defer close(stopped)

		tick := time.NewTicker(120 * time.Millisecond)
		defer tick.Stop()

		for i := 0; ; i++ {
			fmt.Fprint(t.out, hideCursor, "\r", t.cyan(frames[i%len(frames)]), "  ", line)

			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()

	err := work()

	close(stop)
	<-stopped

	mark := t.green(t.marks.done)

	if err != nil {
		mark = t.red(t.marks.failed)
	}

	fmt.Fprint(t.out, "\r\x1b[K", mark, "  ", line, "\n", showCursor)

	return err
}
