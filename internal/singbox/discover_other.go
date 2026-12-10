//go:build !windows

package singbox

// NewLocal reads a local controller. Only Windows pipes are read so far.
func NewLocal(string) *Client { return nil }
