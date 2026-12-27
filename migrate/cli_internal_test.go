package migrate

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var statusEntries = []Entry{
	{
		ID:        "20251201000000_baseline",
		State:     Superseded,
		AppliedAt: time.Date(2025, 12, 1, 9, 0, 0, 0, time.UTC),
	},
	{
		ID:        "20260104101500_init",
		State:     Done,
		AppliedAt: time.Date(2026, 1, 4, 10, 15, 9, 0, time.UTC),
	},
	{
		ID:        "20260211083000_add_invoices",
		State:     Failed,
		AppliedAt: time.Date(2026, 2, 11, 8, 30, 44, 0, time.UTC),
	},
	{ID: "20260209120000_add_vat", State: Late},
	{ID: "20260214090000_drop_legacy", State: Pending},
}

// codes matches the color codes a palette writes.
var codes = regexp.MustCompile("\x1b\\[[0-9]+m")

// Status to a writer that is not a terminal is the table it always was, byte
// for byte, since people grep it (#750).
func TestStatusTableIsPlainOffATerminal(t *testing.T) {
	var out bytes.Buffer

	waiting, err := writeStatus(&out, statusEntries, colors(&out))
	require.NoError(t, err)
	require.Equal(t, 2, waiting)

	row := func(id, state, when string) string {
		return fmt.Sprintf("%-29s%-10s%s\n", id, state, when)
	}

	require.Equal(
		t,
		row("MIGRATION", "STATE", "APPLIED")+
			row("20251201000000_baseline", "squashed", "2025-12-01 09:00:00 UTC")+
			row("20260104101500_init", "applied", "2026-01-04 10:15:09 UTC")+
			row("20260211083000_add_invoices", "failed", "2026-02-11 08:30:44 UTC")+
			row("20260209120000_add_vat", "late", "")+
			row("20260214090000_drop_legacy", "pending", ""),
		out.String(),
	)
}

// With colors on, each state is painted, and the table without the codes is the
// plain one, so the columns stay in line (#750).
func TestStatusColorsKeepTheColumnsInLine(t *testing.T) {
	var plain, painted bytes.Buffer

	_, err := writeStatus(&plain, statusEntries, false)
	require.NoError(t, err)

	_, err = writeStatus(&painted, statusEntries, true)
	require.NoError(t, err)

	for _, state := range []string{
		"\x1b[90msquashed\x1b[0m",
		"\x1b[32mapplied\x1b[0m",
		"\x1b[31mfailed\x1b[0m",
		"\x1b[33mlate\x1b[0m",
		"\x1b[33mpending\x1b[0m",
	} {
		require.Contains(t, painted.String(), state)
	}

	require.Equal(t, plain.String(), codes.ReplaceAllString(painted.String(), ""))
}

func TestStateColors(t *testing.T) {
	for state, want := range map[State]string{
		Done:       green,
		Pending:    yellow,
		Late:       yellow,
		Outdated:   yellow,
		Absorbed:   yellow,
		Failed:     red,
		Changed:    red,
		Missing:    red,
		Removed:    gray,
		Skipped:    gray,
		Superseded: gray,
	} {
		require.Equal(t, want, stateColor(state), state)
	}
}

// Colors are off for a writer that is not a file, a file that is not a
// terminal, the null device, and with NO_COLOR set (#750).
func TestColorsOnlyInATerminal(t *testing.T) {
	require.False(t, bool(colors(new(bytes.Buffer))))

	file, err := os.Create(filepath.Join(t.TempDir(), "status.txt"))
	require.NoError(t, err)

	defer file.Close()

	require.False(t, bool(colors(file)))

	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	require.NoError(t, err)

	defer null.Close()

	require.False(t, bool(colors(null)))
	require.False(t, interactive(null))

	t.Setenv("NO_COLOR", "1")
	require.False(t, bool(colors(os.Stdout)))
	require.Equal(t, "Error:", colors(os.Stdout).paint(red, "Error:"))
}
