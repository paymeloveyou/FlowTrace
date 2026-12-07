//go:build !windows

package sysproxy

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
func readListeners(bool) []listener    { return nil }
