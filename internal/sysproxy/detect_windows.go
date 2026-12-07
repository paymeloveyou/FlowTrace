//go:build windows

package sysproxy

import (
	"encoding/binary"
	"net/netip"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// internetSettings is where Windows keeps the proxy of the user signed in.
const internetSettings = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// Detect reads how this computer sends its traffic to a proxy now: the
// system proxy from the registry, the program that listens where it points
// when that is on this computer, and the virtual adapters that are up.
func Detect() State {
	s := readSettings()
	if s.ProxyEnabled && s.Loopback && s.Port != 0 {
		if s.OwnerPID = portOwner(s.Port); s.OwnerPID != 0 {
			s.OwnerProcess = processName(s.OwnerPID)
		}
	}
	s.TUNs = detectTUNs()
	s.Mode = ClassifyMode(s.ProxyEnabled, s.PACURL, s.TUNs)
	return s
}

// readSettings reads the proxy settings. The key is opened to read its
// values, and nothing else.
func readSettings() State {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.QUERY_VALUE)
	if err != nil {
		return State{}
	}
	defer k.Close()
	text := func(name string) string {
		v, _, err := k.GetStringValue(name)
		if err != nil {
			return ""
		}
		return v
	}
	enabled := false
	if v, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
		enabled = v != 0
	} else if b, _, err := k.GetBinaryValue("ProxyEnable"); err == nil {
		// Some programs write the number as bytes.
		enabled = slices.ContainsFunc(b, func(x byte) bool { return x != 0 })
	}
	return stateOf(enabled, text("ProxyServer"), text("ProxyOverride"), text("AutoConfigURL"))
}

// listener is a TCP port a process listens on.
type listener struct {
	pid  uint32
	addr netip.AddrPort
}

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// The two tables of listeners, and what a row of each is.
const (
	afInet  = 2
	afInet6 = 23

	tcpTableOwnerPIDListener = 3
)

// listeners is the TCP ports listened on at the addresses of a family,
// each with its process.
func listeners(family uintptr) []listener {
	if getExtendedTCPTable.Find() != nil {
		return nil
	}
	// The table is asked for its size, then read; it may grow in between.
	var buf []byte
	var size uint32
	for range 4 {
		var p *byte
		if len(buf) > 0 {
			p = &buf[0]
		}
		ret, _, _ := getExtendedTCPTable.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&size)),
			0, family, tcpTableOwnerPIDListener, 0)
		if ret == 0 {
			break
		}
		if windows.Errno(ret) != windows.ERROR_INSUFFICIENT_BUFFER {
			return nil
		}
		buf = make([]byte, size)
	}
	if len(buf) < 4 {
		return nil
	}
	// A row is DWORDs, and for IPv6 addresses of 16 bytes among them: the
	// address and the port as they go on the wire.
	//
	//	MIB_TCPROW_OWNER_PID:  state, local address, local port, remote
	//	                       address, remote port, owner
	//	MIB_TCP6ROW_OWNER_PID: local address, its scope, local port, remote
	//	                       address, its scope, remote port, state, owner
	rowSize, addrAt, addrLen, portAt, pidAt := 24, 4, 4, 8, 20
	if family == afInet6 {
		rowSize, addrAt, addrLen, portAt, pidAt = 56, 0, 16, 20, 52
	}
	var out []listener
	rows := buf[4:]
	for n := binary.LittleEndian.Uint32(buf); n > 0 && len(rows) >= rowSize; n, rows = n-1, rows[rowSize:] {
		ip, ok := netip.AddrFromSlice(rows[addrAt : addrAt+addrLen])
		if !ok {
			continue
		}
		out = append(out, listener{
			pid:  binary.LittleEndian.Uint32(rows[pidAt:]),
			addr: netip.AddrPortFrom(ip, binary.BigEndian.Uint16(rows[portAt:])),
		})
	}
	return out
}

// portOwner is the process that listens on a port at a loopback address,
// or at every address: 0 when none does. One that listens at the loopback
// address alone is the one a connection to it reaches.
func portOwner(port uint16) uint32 {
	var every uint32
	for _, family := range []uintptr{afInet, afInet6} {
		for _, l := range listeners(family) {
			switch ip := l.addr.Addr().Unmap(); {
			case l.addr.Port() != port || l.pid == 0:
			case ip.IsLoopback():
				return l.pid
			case ip.IsUnspecified() && every == 0:
				every = l.pid
			}
		}
	}
	return every
}

// ProcessListeners is the TCP ports a process listens on that this
// computer reaches at a loopback address, each as 127.0.0.1:port, in
// order: those bound to a loopback address, and those bound to every
// address.
func ProcessListeners(pid uint32) []string {
	if pid == 0 {
		return nil
	}
	var out []string
	for _, l := range listeners(afInet) {
		if l.pid != pid {
			continue
		}
		ip := l.addr.Addr()
		switch {
		case ip.IsUnspecified():
			ip = netip.AddrFrom4([4]byte{127, 0, 0, 1})
		case !ip.IsLoopback():
			continue
		}
		out = append(out, netip.AddrPortFrom(ip, l.addr.Port()).String())
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// processName is the name of the program a process runs, as mihomo.exe.
func processName(pid uint32) string {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == pid {
			return windows.UTF16ToString(e.ExeFile[:])
		}
	}
	return ""
}
