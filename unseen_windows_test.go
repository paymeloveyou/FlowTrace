package main

import (
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	createWindow    = user32.NewProc("CreateWindowExW")
	destroyWindow   = user32.NewProc("DestroyWindow")
	setWindowPos    = user32.NewProc("SetWindowPos")
	showWindow      = user32.NewProc("ShowWindow")
	setLayered      = user32.NewProc("SetLayeredWindowAttributes")
	threadDPI       = user32.NewProc("SetThreadDpiAwarenessContext")
	guiResources    = user32.NewProc("GetGuiResources")
	primaryMonitorX = user32.NewProc("GetSystemMetrics")
)

// Whether anything of a window shows is told by the windows above it, as
// they stand on the screens of this desktop.
func TestWindowUnseen(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// As the app is: its coordinates are the screens' pixels.
	threadDPI.Call(^uintptr(0) - 3)

	const (
		wsPopupVisible = 0x80000000 | 0x10000000
		wsExTopmost    = 0x8
		wsExNoActivate = 0x08000000
		swpNoActivate  = 0x10
		swpNoZOrder    = 0x4
	)
	// Small windows over everything, in a corner of the main screen away
	// from the taskbar, each new one above the ones before.
	open := func(ex uintptr, x, y, w, h int32) uintptr {
		t.Helper()
		class, _ := windows.UTF16PtrFromString("STATIC")
		hwnd, _, err := createWindow.Call(wsExTopmost|wsExNoActivate|ex, uintptr(unsafe.Pointer(class)), 0, wsPopupVisible,
			uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, 0, 0)
		if hwnd == 0 {
			t.Skipf("no window can be made here: %v", err)
		}
		t.Cleanup(func() { destroyWindow.Call(hwnd) })
		return hwnd
	}
	move := func(hwnd uintptr, x, y, w, h int32) {
		setWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoActivate|swpNoZOrder)
	}
	if windowUnseen(0) {
		t.Error("no window is unseen")
	}
	win := open(0, 300, 300, 320, 200)
	if screenDark() {
		t.Skip("the screen is locked or off")
	}
	if windowUnseen(win) {
		t.Fatal("a window over all others is unseen")
	}

	over := open(0, 300, 300, 320, 200)
	if !windowUnseen(win) {
		t.Error("a window under one as large shows")
	}
	move(over, 300, 300, 319, 200)
	if windowUnseen(win) {
		t.Error("a window of which a column shows is unseen")
	}
	move(over, 250, 250, 420, 300)
	if !windowUnseen(win) {
		t.Error("a window under a larger one shows")
	}
	showWindow.Call(over, 0) // hidden
	if windowUnseen(win) {
		t.Error("a window under a hidden one is unseen")
	}
	showWindow.Call(over, 4) // shown, not activated

	// Two windows each over half of it hide all of it between them.
	move(over, 300, 300, 160, 200)
	other := open(0, 460, 300, 160, 200)
	if !windowUnseen(win) {
		t.Error("a window under two halves shows")
	}
	destroyWindow.Call(other)
	if windowUnseen(win) {
		t.Error("a window half under another is unseen")
	}
	move(over, 250, 250, 420, 300)

	// What lets the window through hides nothing of it.
	const wsExLayered, wsExTransparent, lwaAlpha = 0x80000, 0x20, 0x2
	seeThrough := open(wsExLayered, 250, 250, 420, 300)
	destroyWindow.Call(over)
	setLayered.Call(seeThrough, 0, 128, lwaAlpha)
	if windowUnseen(win) {
		t.Error("a window under one half seen through is unseen")
	}
	setLayered.Call(seeThrough, 0, 255, lwaAlpha)
	if !windowUnseen(win) {
		t.Error("a window under an opaque layered one shows")
	}
	destroyWindow.Call(seeThrough)
	clickThrough := open(wsExLayered|wsExTransparent, 250, 250, 420, 300)
	setLayered.Call(clickThrough, 0, 255, lwaAlpha)
	if windowUnseen(win) {
		t.Error("a window under one the pointer passes through is unseen")
	}
	destroyWindow.Call(clickThrough)

	// Off the screens, or minimized, nothing of it shows.
	left, _, _ := primaryMonitorX.Call(76) // SM_XVIRTUALSCREEN
	move(win, int32(left)-5000, 300, 320, 200)
	if !windowUnseen(win) {
		t.Error("a window off the screens shows")
	}
	move(win, 300, 300, 320, 200)
	showWindow.Call(win, 7) // minimized, not activated
	if !windowUnseen(win) {
		t.Error("a minimized window shows")
	}
	showWindow.Call(win, 4)

	// It asks often: what it makes of the system's it gives back.
	gdi := func() uintptr {
		n, _, _ := guiResources.Call(uintptr(windows.CurrentProcess()), 0)
		return n
	}
	before := gdi()
	for range 2000 {
		windowUnseen(win)
	}
	if after := gdi(); after > before {
		t.Errorf("%d GDI objects after asking 2000 times, %d before", after, before)
	}
}

func BenchmarkWindowUnseen(b *testing.B) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	threadDPI.Call(^uintptr(0) - 3)
	class, _ := windows.UTF16PtrFromString("STATIC")
	hwnd, _, _ := createWindow.Call(0x08000000, uintptr(unsafe.Pointer(class)), 0, 0x80000000|0x10000000, 300, 300, 320, 200, 0, 0, 0, 0)
	if hwnd == 0 {
		b.Skip("no window can be made here")
	}
	defer destroyWindow.Call(hwnd)
	for b.Loop() {
		windowUnseen(hwnd)
	}
}
