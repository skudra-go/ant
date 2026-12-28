//go:build !windows

package main

import "os"

// drawsEscapes reports whether f shows escape codes, as every terminal does here but
// one that says it is dumb.
func drawsEscapes(*os.File) bool { return true }

// drawsUnicode reports whether the terminal's font has the shapes in unicodeMarks.
// The console of the Linux kernel has few.
func drawsUnicode() bool { return os.Getenv("TERM") != "linux" }
