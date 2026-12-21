//go:build !windows

package collector

import "net/http"

// Only Windows pipes are searched so far: macOS and Linux clients listen on
// Unix sockets under their own folders.
func listPipes() []string                    { return nil }
func pipeTransport(string) http.RoundTripper { return nil }
func pipeServer(string) uint32               { return 0 }
