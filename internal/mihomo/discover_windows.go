package mihomo

import (
	"context"
	"net"
	"os"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
)

const pipeRoot = `\\.\pipe\`

// Discover lists the named pipes that look like a mihomo controller. Every
// client that ships mihomo names its pipe after the kernel or after Clash
// (Sparkle\mihomo, MihomoParty\mihomo, verge-mihomo), so no client's name
// is written here. It opens none of them: Version tells whether one
// answers.
func Discover() []string {
	entries, err := os.ReadDir(pipeRoot)
	if err != nil {
		return nil
	}
	var found []string
	for _, e := range entries {
		if looksLikeController(e.Name()) {
			found = append(found, e.Name())
		}
	}
	return found
}

func looksLikeController(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "mihomo") || strings.Contains(n, "clash")
}

// NewLocal reads the controller on a pipe Discover returned.
func NewLocal(pipe string) *Client {
	path := pipeRoot + pipe
	return newDialed("pipe:"+pipe, localName(pipe), func(ctx context.Context) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return winio.DialPipeContext(ctx, path)
	})
}
