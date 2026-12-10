//go:build windows

package sysproxy

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetNamedPipeServerProcessId = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetNamedPipeServerProcessId")

// AppName is the name of the application that runs a kernel, as the
// application's own file names its product ("Clash Party", "Sparkle"): ""
// when the kernel was started by none that ships it. It reads what runs
// now, and changes nothing.
func AppName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	return appName(winProcs{}, pid)
}

// PipeServer is the process that serves a named pipe, \\.\pipe\name: 0 when
// it cannot be told. It opens the pipe, and closes it again at once.
func PipeServer(path string) uint32 {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var pid uint32
	if ok, _, _ := procGetNamedPipeServerProcessId.Call(uintptr(h), uintptr(unsafe.Pointer(&pid))); ok == 0 {
		return 0
	}
	return pid
}

// ProcessPath is the full path of a process's program: "" for one that
// does not run, or that this user may not ask about.
func ProcessPath(pid uint32) string {
	if pid == 0 {
		return ""
	}
	return winProcs{}.path(pid)
}

// winProcs is appProc of the processes that run now, each asked about
// alone.
type winProcs struct{}

// path is the full path of a process's program. Only the least of access is
// asked for, which a client that runs as administrator grants too.
func (winProcs) path(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// parent is the process that started one: 0 when it no longer runs, or
// when the number it had is another's now, started after the one it
// started.
func (winProcs) parent(pid uint32) uint32 {
	up := parentID(pid)
	if up == 0 {
		return 0
	}
	child, ok1 := started(pid)
	parent, ok2 := started(up)
	if !ok1 || !ok2 || parent > child {
		return 0
	}
	return up
}

// parentID is the number of the process that started one, as the process
// keeps it: 0 when it cannot be told.
func parentID(pid uint32) uint32 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var info windows.PROCESS_BASIC_INFORMATION
	if windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil) != nil {
		return 0
	}
	return uint32(info.InheritedFromUniqueProcessId)
}

// started is when a process started, as a FILETIME counts.
func started(pid uint32) (int64, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	return created.Nanoseconds(), true
}

// product is what a program's file names its product, or else the file
// itself, in the first language it is written in.
func (winProcs) product(path string) string {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 {
		return ""
	}
	block := make([]byte, size)
	if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&block[0])) != nil {
		return ""
	}
	var langs unsafe.Pointer
	var n uint32
	if windows.VerQueryValue(unsafe.Pointer(&block[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&langs), &n) != nil || n < 4 {
		return ""
	}
	lang := *(*[2]uint16)(langs)
	for _, key := range []string{"ProductName", "FileDescription"} {
		var text unsafe.Pointer
		var chars uint32
		sub := fmt.Sprintf(`\StringFileInfo\%04x%04x\%s`, lang[0], lang[1], key)
		if windows.VerQueryValue(unsafe.Pointer(&block[0]), sub, unsafe.Pointer(&text), &chars) != nil || chars == 0 {
			continue
		}
		if s := windows.UTF16PtrToString((*uint16)(text)); s != "" {
			return s
		}
	}
	return ""
}
