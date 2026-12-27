package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// drawsEscapes turns on escape codes for f, which an older console prints as text
// until a program asks for them, and reports whether that worked.
func drawsEscapes(f *os.File) bool {
	var mode uint32

	console := windows.Handle(f.Fd())
	if windows.GetConsoleMode(console, &mode) != nil {
		return false
	}

	const escapes = windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING

	return windows.SetConsoleMode(console, mode|escapes) == nil
}

// drawsUnicode reports whether the terminal's font has the shapes in unicodeMarks.
// The old console's own font lacks some, and it is the one that names itself in none
// of these.
func drawsUnicode() bool {
	return os.Getenv("WT_SESSION") != "" || os.Getenv("TERM_PROGRAM") != "" ||
		os.Getenv("TERM") != "" || os.Getenv("ConEmuTask") != "" ||
		os.Getenv("TERMINAL_EMULATOR") != ""
}
