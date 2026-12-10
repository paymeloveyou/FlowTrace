//go:build windows

package collector

import (
	"context"
	"net"
	"net/http"
	"os"

	"github.com/Microsoft/go-winio"

	"flowtrace/internal/sysproxy"
)

const pipeRoot = `\\.\pipe\`

// listPipes is the names of the named pipes open on this computer.
func listPipes() []string {
	entries, err := os.ReadDir(pipeRoot)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// pipeTransport sends a request through a named pipe, each over a pipe
// connection of its own.
func pipeTransport(pipe string) http.RoundTripper {
	path := pipeRoot + pipe
	return &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return winio.DialPipeContext(ctx, path)
		},
	}
}

// pipeServer is the process that serves a named pipe: 0 when it cannot be
// told.
func pipeServer(pipe string) uint32 { return sysproxy.PipeServer(pipeRoot + pipe) }
