//go:build !windows

package singbox

// Discover finds local controllers. Only Windows is searched so far.
func Discover() []string { return nil }

// DiscoverPIDs finds the controllers of the processes given.
func DiscoverPIDs(map[uint32]bool) []string { return nil }

// NewLocal reads a local controller Discover returned.
func NewLocal(string) *Client { return nil }
