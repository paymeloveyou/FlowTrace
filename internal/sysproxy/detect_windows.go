//go:build windows

package sysproxy

import (
	"encoding/binary"
	"net/netip"
	"slices"
	"strings"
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
// as mihomo.exe, by the process's ID: of each process this user may ask the
// least about, which a client's that runs as administrator grants too.
// The processes are walked one by one, not listed whole by the system as
// it lists their threads too, which takes it a hundred times as long. The
// walk meets those that ended too, while another program holds them open:
// they are left out.
func readProcesses() map[uint32]string {
	if ntGetNextProcess.Find() != nil {
		return nil
	}
	procs := make(map[uint32]string, 256)
	var h windows.Handle
	for {
		var next windows.Handle
		ret, _, _ := ntGetNextProcess.Call(uintptr(h), windows.PROCESS_QUERY_LIMITED_INFORMATION, 0, 0, uintptr(unsafe.Pointer(&next)))
		if h != 0 {
			windows.CloseHandle(h)
		}
		if ret != 0 {
			return procs
		}
		h = next
		if !running(h) {
			continue
		}
		if pid, err := windows.GetProcessId(h); err == nil {
			if name := imageName(pid); name != "" {
				procs[pid] = name
			}
		}
	}
}

// running reports whether a process opened has not ended.
func running(h windows.Handle) bool {
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == stillActive
}

// stillActive is the exit code of a process that has not ended.
const stillActive = 259

var ntGetNextProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtGetNextProcess")

// systemProcessIDInformation is what the system is asked the program of
// one process by: its path as the kernel writes it, \Device\...\mihomo.exe.
const systemProcessIDInformation = 88

// processName is the name of the program a process runs, as mihomo.exe:
// "" for one that does not run. The system tells it of any process, whoever
// it runs as, and of one that ended while another program holds it open
// too: such a one is asked whether it ended, when this user may ask.
func processName(pid uint32) string {
	name := imageName(pid)
	if name == "" {
		return ""
	}
	if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil {
		defer windows.CloseHandle(h)
		if !running(h) {
			return ""
		}
	}
	return name
}

// imageName is the name of the program of a process, as mihomo.exe: "" for
// one that is no more. One that ended is not told from one that runs.
func imageName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	buf := make([]uint16, 512)
	for {
		info := struct {
			pid  uintptr
			name windows.NTUnicodeString
		}{pid: uintptr(pid)}
		info.name.MaximumLength = uint16(len(buf) * 2)
		info.name.Buffer = &buf[0]
		err := windows.NtQuerySystemInformation(systemProcessIDInformation, unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil)
		if err == windows.STATUS_INFO_LENGTH_MISMATCH && len(buf) < 1<<15-1 {
			buf = make([]uint16, 1<<15-1)
			continue
		}
		if err != nil {
			return ""
		}
		path := windows.UTF16ToString(buf[:info.name.Length/2])
		return path[strings.LastIndexByte(path, '\\')+1:]
	}
}

// upAdapters is the names of the network adapters that are up, but the
// loopback, as net.Interfaces names them. Their addresses are not read,
// which takes the system twice as long as the rest.
func upAdapters() []string {
	const skip = windows.GAA_FLAG_SKIP_UNICAST | windows.GAA_FLAG_SKIP_ANYCAST |
		windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER
	// The list is asked for into a buffer the size the system says it
	// takes; it may grow in between.
	size := uint32(15 << 10)
	for range 4 {
		buf := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, skip, 0, first, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return nil
		}
		var names []string
		for a := first; a != nil; a = a.Next {
			if a.OperStatus == windows.IfOperStatusUp && a.IfType != windows.IF_TYPE_SOFTWARE_LOOPBACK {
				names = append(names, windows.UTF16PtrToString(a.FriendlyName))
			}
		}
		return names
	}
	return nil
}
