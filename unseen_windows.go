package main

import (
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Whether anything of a window shows is worked out as browsers do on
// Windows (Chromium's native window occlusion tracker): what of the window
// lies on a screen, less each window above it that hides what is under it.
// Windows says no more of a window than whether it is minimized.

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	gdi32   = windows.NewLazySystemDLL("gdi32.dll")
	dwmapi  = windows.NewLazySystemDLL("dwmapi.dll")
	powrprf = windows.NewLazySystemDLL("powrprof.dll")

	getWindow      = user32.NewProc("GetWindow")
	isVisible      = user32.NewProc("IsWindowVisible")
	isIconic       = user32.NewProc("IsIconic")
	windowLong     = user32.NewProc("GetWindowLongPtrW")
	layeredAttrs   = user32.NewProc("GetLayeredWindowAttributes")
	windowRect     = user32.NewProc("GetWindowRect")
	windowRgnBox   = user32.NewProc("GetWindowRgnBox")
	className      = user32.NewProc("GetClassNameW")
	findWindow     = user32.NewProc("FindWindowW")
	enumMonitors   = user32.NewProc("EnumDisplayMonitors")
	openInputDesk  = user32.NewProc("OpenInputDesktop")
	closeDesktop   = user32.NewProc("CloseDesktop")
	createRectRgn  = gdi32.NewProc("CreateRectRgn")
	combineRgn     = gdi32.NewProc("CombineRgn")
	deleteObject   = gdi32.NewProc("DeleteObject")
	dwmAttribute   = dwmapi.NewProc("DwmGetWindowAttribute")
	powerSettingOn = powrprf.NewProc("PowerSettingRegisterNotification")
)

const (
	gwOwner, gwHwndPrev   = 4, 3
	gwlStyle, gwlExStyle  = ^uintptr(15), ^uintptr(19) // -16, -20
	wsPopup               = 0x80000000
	wsExTransparent       = 0x20
	wsExToolWindow        = 0x80
	wsExLayered           = 0x80000
	lwaColorKey, lwaAlpha = 0x1, 0x2
	dwmFrameBounds        = 9
	dwmCloaked            = 14
	rgnAnd, rgnOr         = 1, 2
	rgnDiff               = 4
	nullRegion            = 1
	complexRegion         = 3
	desktopSwitch         = 0x100
	// windowsAboveMost bounds the walk up the windows, whose order may
	// change while it runs.
	windowsAboveMost = 2000
)

// windowUnseen reports whether nothing of an open window shows: it is
// minimized or kept from showing, as on another virtual desktop, the
// screen is locked or off, it lies off the screens, or the windows above
// it hide all of it. While the task view or the taskbar's thumbnails show
// windows small, it shows there.
func windowUnseen(hwnd uintptr) bool {
	if hwnd == 0 || dwmAttribute.Find() != nil {
		return false
	}
	if m, _, _ := isIconic.Call(hwnd); m != 0 || cloaked(hwnd) || screenDark() {
		return true
	}
	if showingThumbnails() {
		return false
	}
	r, ok := bounds(hwnd)
	if !ok {
		return false
	}
	shows := region(r)
	defer deleteObject.Call(shows)
	on := region(windows.Rect{})
	enumMonitors.Call(0, 0, addScreen, on)
	kind, _, _ := combineRgn.Call(shows, shows, on, rgnAnd)
	deleteObject.Call(on)
	if kind == nullRegion {
		return true
	}
	h := hwnd
	for range windowsAboveMost {
		if h, _, _ = getWindow.Call(h, gwHwndPrev); h == 0 {
			return false
		}
		b, ok := hides(h)
		if !ok {
			continue
		}
		over := region(b)
		kind, _, _ := combineRgn.Call(shows, shows, over, rgnDiff)
		deleteObject.Call(over)
		if kind == nullRegion {
			return true
		}
	}
	return false
}

// hides reports whether a window hides what is under it, and where: one
// shown, not minimized nor kept from showing, that passes no clicks on and
// lets nothing through, of a plain rectangle; not a menu, a tooltip or
// another window that floats over its owner a moment, but the taskbar.
func hides(h uintptr) (windows.Rect, bool) {
	if v, _, _ := isVisible.Call(h); v == 0 {
		return windows.Rect{}, false
	}
	if m, _, _ := isIconic.Call(h); m != 0 || cloaked(h) {
		return windows.Rect{}, false
	}
	style, _, _ := windowLong.Call(h, gwlStyle)
	ex, _, _ := windowLong.Call(h, gwlExStyle)
	if ex&wsExTransparent != 0 {
		return windows.Rect{}, false
	}
	if ex&wsExToolWindow != 0 || style&wsPopup != 0 {
		owner, _, _ := getWindow.Call(h, gwOwner)
		if (ex&wsExToolWindow != 0 || owner != 0) && !taskbar(h) {
			return windows.Rect{}, false
		}
	}
	if ex&wsExLayered != 0 {
		var key uint32
		var alpha byte
		var flags uint32
		ok, _, _ := layeredAttrs.Call(h, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&alpha)), uintptr(unsafe.Pointer(&flags)))
		// Drawn a pixel at a time, or to be seen through: it may let what
		// is under it show.
		if ok == 0 || flags&lwaColorKey != 0 || flags&lwaAlpha != 0 && alpha < 255 {
			return windows.Rect{}, false
		}
	}
	var box windows.Rect
	if kind, _, _ := windowRgnBox.Call(h, uintptr(unsafe.Pointer(&box))); kind == complexRegion {
		return windows.Rect{}, false
	}
	return bounds(h)
}

// taskbar reports whether a window is the taskbar of a screen.
func taskbar(h uintptr) bool {
	switch class(h) {
	case "Shell_TrayWnd", "Shell_SecondaryTrayWnd":
		return true
	}
	return false
}

func class(h uintptr) string {
	var buf [64]uint16
	n, _, _ := className.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:n])
}

// showingThumbnails reports whether the task view or the taskbar's
// thumbnails show the windows small.
func showingThumbnails() bool {
	for _, name := range [...]string{"MultitaskingViewFrame", "TaskListThumbnailWnd"} {
		p, _ := windows.UTF16PtrFromString(name)
		if h, _, _ := findWindow.Call(uintptr(unsafe.Pointer(p)), 0); h != 0 {
			if v, _, _ := isVisible.Call(h); v != 0 {
				return true
			}
		}
	}
	return false
}

// cloaked reports whether the window manager keeps a window from showing,
// as on another virtual desktop.
func cloaked(h uintptr) bool {
	var v uint32
	hr, _, _ := dwmAttribute.Call(h, dwmCloaked, uintptr(unsafe.Pointer(&v)), 4)
	return hr == 0 && v != 0
}

// bounds is where a window shows, without the borders it is grabbed by
// that do not show.
func bounds(h uintptr) (windows.Rect, bool) {
	var r windows.Rect
	if hr, _, _ := dwmAttribute.Call(h, dwmFrameBounds, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r)); hr != 0 {
		if ok, _, _ := windowRect.Call(h, uintptr(unsafe.Pointer(&r))); ok == 0 {
			return r, false
		}
	}
	return r, r.Right > r.Left && r.Bottom > r.Top
}

func region(r windows.Rect) uintptr {
	h, _, _ := createRectRgn.Call(uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom))
	return h
}

// addScreen adds a screen's rectangle to the region it is given.
var addScreen = windows.NewCallback(func(_, _ uintptr, r *windows.Rect, rgn uintptr) uintptr {
	s := region(*r)
	combineRgn.Call(rgn, rgn, s, rgnOr)
	deleteObject.Call(s)
	return 1
})

// screenDark reports whether nothing shows on the screens: the session is
// locked, with the desktop of the sign-in screen taking input, or the
// display is off.
func screenDark() bool {
	watchDisplay.Do(startWatchingDisplay)
	if displayOff.Load() {
		return true
	}
	d, _, _ := openInputDesk.Call(0, 0, desktopSwitch)
	if d == 0 {
		return true
	}
	closeDesktop.Call(d)
	return false
}

var (
	watchDisplay sync.Once
	displayOff   atomic.Bool
)

// startWatchingDisplay has Windows say when the display goes off and on.
func startWatchingDisplay() {
	if powerSettingOn.Find() != nil {
		return
	}
	// GUID_CONSOLE_DISPLAY_STATE: 0 off, 1 on, 2 dimmed.
	guid := windows.GUID{Data1: 0x6fe69556, Data2: 0x704a, Data3: 0x47a0, Data4: [8]byte{0x8f, 0x24, 0xc2, 0x8d, 0x93, 0x6f, 0xda, 0x47}}
	// POWERBROADCAST_SETTING: the setting, the length of its data, the data.
	type setting struct {
		guid   windows.GUID
		length uint32
		state  uint32
	}
	params := &struct{ callback, context uintptr }{callback: windows.NewCallback(func(_ uintptr, kind uintptr, s *setting) uintptr {
		const powerSettingChange = 0x8013
		if kind == powerSettingChange && s != nil {
			displayOff.Store(s.state == 0)
		}
		return 0
	})}
	var handle uintptr
	const deviceNotifyCallback = 2
	powerSettingOn.Call(uintptr(unsafe.Pointer(&guid)), deviceNotifyCallback, uintptr(unsafe.Pointer(params)), uintptr(unsafe.Pointer(&handle)))
	keepDisplayWatch = params
}

// keepDisplayWatch keeps what Windows calls back with while it may.
var keepDisplayWatch any
