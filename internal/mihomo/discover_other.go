//go:build !windows

package mihomo

// Discover finds local controllers. Only Windows pipes are searched so far:
// macOS and Linux clients listen on Unix sockets under their own
// directories, which a later version can list here.
func Discover() []string { return nil }

// NewLocal reads a local controller Discover returned.
func NewLocal(string) *Client { return nil }
