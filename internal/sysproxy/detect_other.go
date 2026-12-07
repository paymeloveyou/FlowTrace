//go:build !windows

package sysproxy

// Detect reads how this computer sends its traffic to a proxy now. Only
// Windows's system proxy is read so far: elsewhere it is the virtual
// adapters alone.
func Detect() State {
	tuns := detectTUNs()
	return State{Mode: ClassifyMode(false, "", tuns), TUNs: tuns}
}

// ProcessListeners is the TCP ports a process listens on. Only Windows is
// asked so far.
func ProcessListeners(uint32) []string { return nil }
