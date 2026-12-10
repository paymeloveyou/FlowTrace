//go:build windows

package singbox

import (
	"context"
	"net"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
)

const pipeRoot = `\\.\pipe\`

// NewLocal reads a controller found on this computer: "pipe:" and the name
// of a pipe, or "tcp:" and a loopback address that takes no secret. A name
// alone is a pipe's. Package collector finds them, by what they answer.
func NewLocal(desc string) *Client {
	if addr, ok := strings.CutPrefix(desc, "tcp:"); ok {
		return NewTCP(addr, "")
	}
	pipe := strings.TrimPrefix(desc, "pipe:")
	path := pipeRoot + pipe
	return newDialed("pipe:"+pipe, localName(pipe), func(ctx context.Context) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return winio.DialPipeContext(ctx, path)
	})
}
