package main

import (
	"runtime/debug"

	"golang.org/x/sys/windows"
)

// releaseMemory gives back what the window used once it is closed: the Go
// heap's free pages, and the pages of the working set not needed to sit in
// the notification area, which Windows brings back as they are touched.
func releaseMemory() {
	debug.FreeOSMemory()
	_ = windows.SetProcessWorkingSetSizeEx(windows.CurrentProcess(), ^uintptr(0), ^uintptr(0), 0)
}
