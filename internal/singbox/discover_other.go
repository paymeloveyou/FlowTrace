//go:build !windows

package singbox

import "flowtrace/internal/sysproxy"

// Discover finds local controllers. Only Windows is searched so far.
func Discover() []string { return nil }

// DiscoverFrom is Discover, in a snapshot of the system.
func DiscoverFrom(*sysproxy.Snapshot) []string { return nil }

// DiscoverPIDs finds the controllers of the processes given.
func DiscoverPIDs(map[uint32]bool) []string { return nil }

// DiscoverPIDsFrom is DiscoverPIDs, in a snapshot of the system.
func DiscoverPIDsFrom(*sysproxy.Snapshot, map[uint32]bool) []string { return nil }

// NewLocal reads a local controller Discover returned.
func NewLocal(string) *Client { return nil }
