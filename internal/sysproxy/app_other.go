//go:build !windows

package sysproxy

// AppName is the name of the application that runs a kernel. Only Windows
// is asked so far.
func AppName(uint32) string { return "" }

// PipeServer is the process that serves a named pipe. Only Windows is
// asked so far.
func PipeServer(string) uint32 { return 0 }

// ProcessPath is the full path of a process's program. Only Windows is
// asked so far.
func ProcessPath(uint32) string { return "" }
