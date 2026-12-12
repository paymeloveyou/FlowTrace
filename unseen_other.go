//go:build !windows

package main

// windowUnseen reports whether nothing of a window shows on any screen;
// elsewhere than Windows the window says so itself, as hidden.
func windowUnseen(uintptr) bool { return false }
