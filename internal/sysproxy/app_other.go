//go:build !windows

package sysproxy

// AppName is the name of the application that runs a kernel. Only Windows
// is asked so far.
func AppName(uint32) string { return "" }

// PipeServer is the process that serves a named pipe. Only Windows is
// asked so far.
func PipeServer(string) uint32 { return 0 }
