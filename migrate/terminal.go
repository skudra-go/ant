//go:build !windows

package migrate

import "os"

// terminalFile reports whether f is a terminal. The null device is a character
// device, and it is not one.
func terminalFile(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}

	null, err := os.Stat(os.DevNull)

	return err != nil || !os.SameFile(info, null)
}
