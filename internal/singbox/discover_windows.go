//go:build windows

package singbox

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const pipeRoot = `\\.\pipe\`

// Discover lists the local controllers that look like sing-box's, each as
// NewLocal takes it: "pipe:" and the name of a pipe named after the kernel,
// which is not opened (Version tells whether it answers), and "tcp:" and
// the loopback address of a port a sing-box process listens on, once that
// port answered as the kernel's API without a secret. A controller that
// asks for one is the user's to add, with it.
func Discover() []string {
	var found []string
	if entries, err := os.ReadDir(pipeRoot); err == nil {
		for _, e := range entries {
			if looksLikeSingBox(e.Name()) {
				found = append(found, "pipe:"+e.Name())
			}
		}
	}
	for _, addr := range controllers(processes()) {
		found = append(found, "tcp:"+addr)
	}
	return found
}

// DiscoverPIDs lists the controllers the processes given serve on a
// loopback port without a secret, whatever their names, each as "tcp:" and
// its address: the program the system proxy points to may be a sing-box
// under another name. Those Discover finds by their names are left to it.
func DiscoverPIDs(pids map[uint32]bool) []string {
	if len(pids) == 0 {
		return nil
	}
	known := processes()
	rest := map[uint32]bool{}
	for pid := range pids {
		if !known[pid] {
			rest[pid] = true
		}
	}
	var found []string
	for _, addr := range given.controllers(rest) {
		found = append(found, "tcp:"+addr)
	}
	return found
}

func looksLikeSingBox(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "sing-box") || strings.Contains(n, "singbox")
}

// NewLocal reads a controller Discover returned. A name alone is a pipe's.
func NewLocal(desc string) *Client {
	if addr, ok := strings.CutPrefix(desc, "tcp:"); ok {
		return NewTCP(addr, "")
	}
	pipe := strings.TrimPrefix(desc, "pipe:")
	path := pipeRoot + pipe
	return newDialed("pipe:"+pipe, localName(pipe), func(ctx context.Context) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return winio.DialPipeContext(ctx, path)
	})
}

// processes is the IDs of the running processes named after sing-box
// (sing-box.exe, sing-box-windows-amd64.exe).
func processes() map[uint32]bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	pids := map[uint32]bool{}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if looksLikeSingBox(windows.UTF16ToString(e.ExeFile[:])) {
			pids[e.ProcessID] = true
		}
	}
	return pids
}

// listener is a port a process listens on, by the loopback address that
// reaches it.
type listener struct {
	pid  uint32
	addr string
}

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// listening is the TCP ports the processes listen on that this computer
// reaches at a loopback address: those bound to one, and those bound to
// every address.
func listening(pids map[uint32]bool) []listener {
	const (
		afInet                   = 2
		tcpTableOwnerPIDListener = 3
		rowSize                  = 24 // MIB_TCPROW_OWNER_PID: six DWORDs
	)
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
			0, afInet, tcpTableOwnerPIDListener, 0)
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
	var out []listener
	rows := buf[4:]
	for n := binary.LittleEndian.Uint32(buf); n > 0 && len(rows) >= rowSize; n, rows = n-1, rows[rowSize:] {
		// state, local address, local port, remote address, remote port,
		// owner: the address and the port as they go on the wire.
		pid := binary.LittleEndian.Uint32(rows[20:])
		if !pids[pid] {
			continue
		}
		ip := netip.AddrFrom4([4]byte(rows[4:8]))
		switch {
		case ip.IsUnspecified():
			ip = netip.AddrFrom4([4]byte{127, 0, 0, 1})
		case !ip.IsLoopback():
			continue
		}
		out = append(out, listener{pid, netip.AddrPortFrom(ip, binary.BigEndian.Uint16(rows[8:])).String()})
	}
	return out
}

const (
	// probeTimeout is how long a port has to answer as the kernel's API: one
	// that is another listener of the kernel's, as a DNS server, says
	// nothing.
	probeTimeout = 300 * time.Millisecond
	// probeAgain is when a port that did not is asked again.
	probeAgain = time.Minute
)

// probes is what the ports of some processes turned out to be, and when
// they were asked. A port is asked once while its process listens on it,
// and now and then while it does not answer as the API: Discover runs
// every few seconds, and a request for /version every time would fill the
// log of a proxy port with errors.
type probes struct {
	sync.Mutex
	api map[listener]bool
	at  map[listener]time.Time
}

// named remembers the ports of the processes found by their names, and
// given those of the processes DiscoverPIDs was told of: each forgets the
// ports it is not asked about again, so they do not share one memory.
var named, given probes

// controllers is the loopback addresses at which the processes named after
// sing-box serve its API without a secret.
func controllers(pids map[uint32]bool) []string { return named.controllers(pids) }

// controllers is the loopback addresses at which the processes serve
// sing-box's API without a secret. Without such a process it opens nothing.
func (p *probes) controllers(pids map[uint32]bool) []string {
	p.Lock()
	defer p.Unlock()
	api, at := map[listener]bool{}, map[listener]time.Time{}
	defer func() { p.api, p.at = api, at }()
	if len(pids) == 0 {
		return nil
	}
	now := time.Now()
	var ask []listener
	for _, l := range listening(pids) {
		if when, ok := p.at[l]; ok && (p.api[l] || now.Sub(when) < probeAgain) {
			api[l], at[l] = p.api[l], when
			continue
		}
		if _, asked := at[l]; !asked {
			at[l] = now
			ask = append(ask, l)
		}
	}
	answers := make([]bool, len(ask))
	var wg sync.WaitGroup
	for i, l := range ask {
		wg.Go(func() { answers[i] = isController(l.addr) })
	}
	wg.Wait()
	for i, l := range ask {
		api[l] = answers[i]
	}
	var addrs []string
	seen := map[string]bool{}
	for l, ok := range api {
		if ok && !seen[l.addr] {
			seen[l.addr] = true
			addrs = append(addrs, l.addr)
		}
	}
	sort.Strings(addrs)
	return addrs
}

// isController reports whether sing-box's API answers at addr without a
// secret.
func isController(addr string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	c := NewTCP(addr, "")
	defer c.Close()
	_, err := c.Version(ctx)
	return err == nil
}
