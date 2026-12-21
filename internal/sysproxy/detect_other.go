//go:build !windows

package sysproxy

import "net"

// Detect reads how this computer sends its traffic to a proxy now. Only
// Windows's system proxy is read so far: elsewhere it is the virtual
// adapters alone.
func Detect() State {
	tuns := detectTUNs()
	return State{Mode: ClassifyMode(false, "", tuns), TUNs: tuns}
}

// DetectFrom is Detect: a snapshot of the system has nothing of a system
// proxy to find here.
func DetectFrom(*Snapshot) State { return Detect() }

// Only Windows is asked for its processes and their ports so far.
func readProcesses() map[uint32]string { return nil }
func processName(uint32) string        { return "" }
func readListeners(bool) []listener    { return nil }

// upAdapters is the names of the network adapters that are up, but the
// loopback.
func upAdapters() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var names []string
	for _, i := range ifaces {
		if i.Flags&net.FlagUp != 0 && i.Flags&net.FlagLoopback == 0 {
			names = append(names, i.Name)
		}
	}
	return names
}
