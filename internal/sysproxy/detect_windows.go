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
func Detect() State { return DetectFrom(TakeSnapshot()) }

// DetectFrom is Detect, with the program the system proxy points to found
// in a snapshot of the system.
func DetectFrom(snap *Snapshot) State {
	s := readSettings()
	if s.ProxyEnabled && s.Loopback && s.Port != 0 {
		if s.OwnerPID = snap.portOwner(s.Port); s.OwnerPID != 0 {
			s.OwnerProcess = snap.ProcessName(s.OwnerPID)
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

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// The two tables of listeners, and what a row of each is.
const (
	afInet  = 2
	afInet6 = 23

	tcpTableOwnerPIDListener = 3
)

// readListeners is the TCP ports listened on at the addresses of IPv4, or
// of IPv6, each with its process.
func readListeners(v6 bool) []listener {
	if getExtendedTCPTable.Find() != nil {
		return nil
	}
	family := uintptr(afInet)
	if v6 {
		family = afInet6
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

// readProcesses is the name of the program each process that runs runs,
// as mihomo.exe, by the process's ID.
func readProcesses() map[uint32]string {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	procs := make(map[uint32]string, 256)
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		procs[e.ProcessID] = windows.UTF16ToString(e.ExeFile[:])
	}
	return procs
}
