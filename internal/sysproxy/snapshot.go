package sysproxy

import (
	"net/netip"
	"slices"
	"sync"
)

// Snapshot is what the system says of its processes, read once for all
// who look in it: the programs that run, and the TCP ports they listen on.
// Each is read the first time it is asked for, and kept as it was then.
//
// The kernels are looked for every few seconds, each kernel's package in
// its own way, and the system proxy's program with them: taken for one
// look, a Snapshot saves asking the system the same thing for each. It may
// be read from several goroutines. A nil Snapshot reads the system each
// time it is asked.
type Snapshot struct {
	procsOnce sync.Once
	procs     map[uint32]string // the name of each process's program, by the process's ID
	tcpOnce   [2]sync.Once
	tcp       [2][]listener // listened on at the addresses of IPv4, and of IPv6
}

// listener is a TCP port a process listens on.
type listener struct {
	pid  uint32
	addr netip.AddrPort
}

// TakeSnapshot is a snapshot of the system from now on. Nothing of it is
// read yet.
func TakeSnapshot() *Snapshot { return &Snapshot{} }

func (s *Snapshot) processes() map[uint32]string {
	if s == nil {
		return readProcesses()
	}
	s.procsOnce.Do(func() { s.procs = readProcesses() })
	return s.procs
}

// listeners is the TCP ports listened on at the addresses of IPv4, or of
// IPv6, each with its process.
func (s *Snapshot) listeners(v6 bool) []listener {
	if s == nil {
		return readListeners(v6)
	}
	i := 0
	if v6 {
		i = 1
	}
	s.tcpOnce[i].Do(func() { s.tcp[i] = readListeners(v6) })
	return s.tcp[i]
}

// ProcessName is the name of the program a process runs, as mihomo.exe,
// and "" for a process that is not running.
func (s *Snapshot) ProcessName(pid uint32) string { return s.processes()[pid] }

// PIDs is the processes whose programs' names match.
func (s *Snapshot) PIDs(match func(name string) bool) map[uint32]bool {
	pids := map[uint32]bool{}
	for pid, name := range s.processes() {
		if match(name) {
			pids[pid] = true
		}
	}
	return pids
}

// ProcessListeners is the TCP ports a process listens on that this
// computer reaches at a loopback address, each as 127.0.0.1:port, in
// order: those bound to a loopback address, and those bound to every
// address. Only Windows is asked so far.
func ProcessListeners(pid uint32) []string { return TakeSnapshot().ProcessListeners(pid) }

// ProcessListeners is the package's ProcessListeners, of the snapshot.
func (s *Snapshot) ProcessListeners(pid uint32) []string {
	if pid == 0 {
		return nil
	}
	var out []string
	for _, l := range s.listeners(false) {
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

// portOwner is the process that listens on a port at a loopback address,
// or at every address: 0 when none does. One that listens at the loopback
// address alone is the one a connection to it reaches. The listeners of
// IPv6 are read only when those of IPv4 do not tell.
func (s *Snapshot) portOwner(port uint16) uint32 {
	var every uint32
	for _, v6 := range []bool{false, true} {
		for _, l := range s.listeners(v6) {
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
