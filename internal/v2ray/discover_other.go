//go:build !windows

package v2ray

// Discover finds local APIs. Only Windows is searched so far.
func Discover() []string { return nil }

// DiscoverPIDs finds the APIs of the processes given.
func DiscoverPIDs(map[uint32]bool) []string { return nil }

// NewLocal reads a local API Discover returned.
func NewLocal(string) *Client { return nil }
