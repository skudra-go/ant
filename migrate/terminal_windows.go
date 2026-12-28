//go:build windows

package migrate

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

var procGetConsoleMode = syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleMode")

// terminalFile reports whether f is a Windows console. The null device is a
// character device, and os.SameFile reports a console as the same file as that
// device, so the console mode is what tells the two apart (#750).
func terminalFile(f *os.File) bool {
	var mode uint32

	ok, _, _ := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&mode)))
	runtime.KeepAlive(f)

	return ok != 0
}
