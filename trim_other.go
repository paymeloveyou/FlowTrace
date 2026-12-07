//go:build !windows

package main

import "runtime/debug"

// releaseMemory gives back what the window used once it is closed.
func releaseMemory() { debug.FreeOSMemory() }
