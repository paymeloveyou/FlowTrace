//go:build windows

package singbox

import (
	"context"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"

	"flowtrace/internal/sysproxy"
)

const pipeRoot = `\\.\pipe\`

// Discover lists the local controllers that look like sing-box's, each as
// NewLocal takes it: "pipe:" and the name of a pipe named after the kernel,
// which is not opened (Version tells whether it answers), and "tcp:" and
// the loopback address of a port a sing-box process listens on, once that
// port answered as the kernel's API without a secret. A controller that
// asks for one is the user's to add, with it.
func Discover() []string { return DiscoverFrom(sysproxy.TakeSnapshot()) }

// DiscoverFrom is Discover, with the processes and their ports read from a
// snapshot of the system.
func DiscoverFrom(snap *sysproxy.Snapshot) []string {
	var found []string
	if entries, err := os.ReadDir(pipeRoot); err == nil {
		for _, e := range entries {
			if looksLikeSingBox(e.Name()) {
				found = append(found, "pipe:"+e.Name())
			}
		}
	}
	for _, addr := range controllers(snap, processes(snap)) {
		found = append(found, "tcp:"+addr)
	}
	return found
}

// DiscoverPIDs lists the controllers the processes given serve on a
// loopback port without a secret, whatever their names, each as "tcp:" and
// its address: the program the system proxy points to may be a sing-box
// under another name. Those Discover finds by their names are left to it.
func DiscoverPIDs(pids map[uint32]bool) []string {
	return DiscoverPIDsFrom(sysproxy.TakeSnapshot(), pids)
}

// DiscoverPIDsFrom is DiscoverPIDs, with the processes and their ports read
// from a snapshot of the system.
func DiscoverPIDsFrom(snap *sysproxy.Snapshot, pids map[uint32]bool) []string {
	if len(pids) == 0 {
		return nil
	}
	known := processes(snap)
	rest := map[uint32]bool{}
	for pid := range pids {
		if !known[pid] {
			rest[pid] = true
		}
	}
	var found []string
	for _, addr := range given.controllers(snap, rest) {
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
func processes(snap *sysproxy.Snapshot) map[uint32]bool {
	return snap.PIDs(looksLikeSingBox)
}

// listener is a port a process listens on, by the loopback address that
// reaches it.
type listener struct {
	pid  uint32
	addr string
}

// listening is the TCP ports the processes listen on that this computer
// reaches at a loopback address: those bound to one, and those bound to
// every address.
func listening(snap *sysproxy.Snapshot, pids map[uint32]bool) []listener {
	var out []listener
	for pid := range pids {
		for _, addr := range snap.ProcessListeners(pid) {
			out = append(out, listener{pid, addr})
		}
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
func controllers(snap *sysproxy.Snapshot, pids map[uint32]bool) []string {
	return named.controllers(snap, pids)
}

// controllers is the loopback addresses at which the processes serve
// sing-box's API without a secret. Without such a process it opens nothing.
func (p *probes) controllers(snap *sysproxy.Snapshot, pids map[uint32]bool) []string {
	p.Lock()
	defer p.Unlock()
	api, at := map[listener]bool{}, map[listener]time.Time{}
	defer func() { p.api, p.at = api, at }()
	if len(pids) == 0 {
		return nil
	}
	now := time.Now()
	var ask []listener
	for _, l := range listening(snap, pids) {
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
