package sysproxy

import (
	"path/filepath"
	"strings"
)

// appDepth is how many processes up from a kernel its application is looked
// for: the client that started it, or one that started that.
const appDepth = 3

// appProc is a process as AppName walks it: its program's full path, the
// process that started it, and what the program's file names its product.
type appProc interface {
	path(pid uint32) string
	parent(pid uint32) uint32
	product(path string) string
}

// appName is AppName over what procs says of the processes.
//
// A client ships the kernel it runs within its own folder (Clash Party's
// resources\sidecar\mihomo.exe, v2rayN's bin\xray\xray.exe) and starts it:
// so the application is the first process up from the kernel whose program
// sits in a folder the kernel's program is in, or above it, and whose file
// names a product. A service that starts the kernel for its client is
// passed over, as is one whose file names nothing; a shell or an editor the
// kernel was started from by hand sits elsewhere, and ends the walk.
func appName(procs appProc, pid uint32) string {
	kernel := procs.path(pid)
	if kernel == "" {
		return ""
	}
	seen := map[uint32]bool{pid: true}
	for range appDepth {
		pid = procs.parent(pid)
		if pid == 0 || seen[pid] {
			return ""
		}
		seen[pid] = true
		path := procs.path(pid)
		if path == "" || !within(kernel, filepath.Dir(path)) {
			return ""
		}
		name := strings.TrimSpace(procs.product(path))
		if name != "" && !strings.Contains(strings.ToLower(name), "service") {
			return displayName(name, path)
		}
	}
	return ""
}

// displayName is what an application is called, by the product its file
// names and the program's file. Some name the product as their project is
// named, in lower case and as part of the program's name (FlClash.exe's
// "clash", Hiddify.exe's "hiddify"): the program's name says it better.
func displayName(product, path string) string {
	exe := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if product == strings.ToLower(product) && strings.Contains(strings.ToLower(exe), product) {
		return exe
	}
	return product
}

// within reports whether a path is in a folder or one under it, as Windows
// compares paths: whatever their case and slashes.
func within(path, dir string) bool {
	path, dir = strings.ToLower(filepath.Clean(path)), strings.ToLower(filepath.Clean(dir))
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// PortOwner is the process that a connection to a port at a loopback
// address reaches: 0 when none listens there.
func (s *Snapshot) PortOwner(port uint16) uint32 { return s.portOwner(port) }
