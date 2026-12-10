//go:build windows

package v2ray

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"flowtrace/internal/sysproxy"
)

// Discover lists the local APIs of the v2ray and Xray kernels that run,
// each as NewLocal takes it: "tcp:" and the loopback address of a port
// such a process listens on, once that port answered as the StatsService.
// The kernels have no pipe to find them by.
func Discover() []string { return DiscoverFrom(sysproxy.TakeSnapshot()) }

// DiscoverFrom is Discover, with the processes and their ports read from a
// snapshot of the system.
func DiscoverFrom(snap *sysproxy.Snapshot) []string {
	return descs(named.controllers(snap, processes(snap)))
}

// DiscoverPIDs is Discover for the processes given, whatever their names:
// the program the system proxy points to may be a kernel under another
// name. Those Discover finds by their names are left to it.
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
	return descs(given.controllers(snap, rest))
}

func descs(addrs []string) []string {
	var found []string
	for _, addr := range addrs {
		found = append(found, "tcp:"+addr)
	}
	return found
}

// NewLocal reads an API Discover returned.
func NewLocal(desc string) *Client {
	return NewTCP(strings.TrimPrefix(desc, "tcp:"))
}

// processes is the IDs of the processes named as the kernels are that
// listen on a port this computer reaches at a loopback address: only such
// a port is asked whether it is the API.
func processes(snap *sysproxy.Snapshot) map[uint32]bool {
	return snap.ListeningPIDs(looksLikeV2RayCore)
}

// listener is a port a process listens on, by the loopback address that
// reaches it.
type listener struct {
	pid  uint32
	addr string
}

// listening is the TCP ports the processes listen on that this computer
// reaches at a loopback address.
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
	// probeTimeout is how long a port has to answer as the API: one that is
	// an inbound of the kernel's says nothing gRPC understands.
	probeTimeout = 300 * time.Millisecond
	// probeAgain is when a port that did not is asked again.
	probeAgain = time.Minute
)

// probes is what the ports of some processes turned out to be, and when
// they were asked. A port is asked once while its process listens on it,
// and now and then while it does not answer as the API: Discover runs
// every few seconds, and a request every time would fill the log of a
// proxy port with errors.
type probes struct {
	sync.Mutex
	api map[listener]bool
	at  map[listener]time.Time
}

// named remembers the ports of the processes found by their names, and
// given those of the processes DiscoverPIDs was told of: each forgets the
// ports it is not asked about again, so they do not share one memory.
var named, given probes

// controllers is the loopback addresses at which the processes serve the
// StatsService. Without such a process it opens nothing.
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

// isController reports whether the StatsService of either kernel answers
// at addr.
func isController(addr string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	c := NewTCP(addr)
	defer c.Close()
	_, err := c.Version(ctx)
	return err == nil
}
