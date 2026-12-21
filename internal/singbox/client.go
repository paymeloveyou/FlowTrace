// Package singbox reads a sing-box kernel through the Clash API it serves
// (experimental.clash_api), over TCP or over a local named pipe.
package singbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"flowtrace/internal/clashjson"
	"flowtrace/internal/kernel"
)

// Client is a kernel.Source and a kernel.NamedKernel. It is no
// kernel.ProcessFinder: sing-box looks processes up when its own
// configuration says so (route.find_process), and its API cannot change
// that while it runs (PATCH /configs answers 400).
type Client struct {
	key, name string
	base      string // URL prefix of the controller
	secret    string
	http      *http.Client

	// parser reads /connections, keeping what one reading needs of the
	// last: it is read twice a second.
	parseMu sync.Mutex
	parser  clashjson.Parser
}

var (
	_ kernel.Source      = (*Client)(nil)
	_ kernel.NamedKernel = (*Client)(nil)
)

// NewTCP reads a controller at host:port, as external_controller sets it.
// addr may carry a scheme (http:// or https://).
func NewTCP(addr, secret string) *Client {
	addr = strings.TrimSpace(addr)
	base := addr
	if !strings.Contains(addr, "://") {
		base = "http://" + addr
	}
	base = strings.TrimRight(base, "/")
	host := strings.TrimPrefix(strings.TrimPrefix(base, "http://"), "https://")
	return &Client{
		// Not tcp:, which is a mihomo at the address: what one kernel carried
		// there is not the other's.
		key:    "singbox:" + host,
		name:   host,
		base:   base,
		secret: secret,
		http: &http.Client{Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
			MaxIdleConns:        1,
			MaxIdleConnsPerHost: 1,
			IdleConnTimeout:     30 * time.Second,
		}},
	}
}

// newDialed reads a controller reached by dial, as a pipe or a Unix socket.
func newDialed(key, name string, dial func(ctx context.Context) (net.Conn, error)) *Client {
	return &Client{
		key:  key,
		name: name,
		base: "http://sing-box",
		http: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dial(ctx)
			},
			MaxIdleConns:        1,
			MaxIdleConnsPerHost: 1,
			IdleConnTimeout:     30 * time.Second,
		}},
	}
}

func (c *Client) Key() string    { return c.key }
func (c *Client) Name() string   { return c.name }
func (c *Client) Kernel() string { return "sing-box" }
func (c *Client) Close()         { c.http.CloseIdleConnections() }

// send asks the controller for path. The body of the response is the
// caller's to read and close, once the controller answered with success.
func (c *Client) send(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	if c.secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.secret)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return nil, kernel.ErrUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: %s: %s", path, resp.Status, strings.TrimSpace(string(msg)))
	}
	return resp, nil
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	resp, err := c.send(ctx, path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

// brand is what sing-box's version starts with: "sing-box 1.14.8".
const brand = "sing-box"

// Version is the kernel's version as mihomo writes its own, v1.14.8. A
// controller that is not sing-box's is refused: mihomo's is read by package
// mihomo.
func (c *Client) Version(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	if err := c.get(ctx, "/version", &v); err != nil {
		return "", err
	}
	raw := strings.TrimSpace(v.Version)
	if !strings.HasPrefix(strings.ToLower(raw), brand) {
		return "", fmt.Errorf("not a sing-box controller (version %q)", v.Version)
	}
	switch ver := strings.TrimSpace(raw[len(brand):]); {
	case ver == "":
		return "unknown", nil
	case ver[0] >= '0' && ver[0] <= '9':
		return "v" + ver, nil
	default:
		// v1.14.8 already, or a build without a number ("unknown").
		return ver, nil
	}
}

// Snapshot reads /connections. sing-box writes, as mihomo does, chains
// from the outbound that carries a connection up to the group the rule
// named, and host with the sniffed domain in it, as it writes no
// sniffHost. The process is named by its path (processName), and the rule
// is kept without what it did (normalizeRule).
func (c *Client) Snapshot(ctx context.Context) (*kernel.Snapshot, error) {
	resp, err := c.send(ctx, "/connections")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	c.parseMu.Lock()
	defer c.parseMu.Unlock()
	c.parser.Dialect = clashjson.SingBox
	return c.parser.Read(resp.Body)
}

// Outbounds reads /proxies for the outbounds of type Direct and of the
// types that drop traffic, each in the order of their names.
func (c *Client) Outbounds(ctx context.Context) (direct, reject []string, err error) {
	var p struct {
		Proxies map[string]struct {
			Type string `json:"type"`
		} `json:"proxies"`
	}
	if err := c.get(ctx, "/proxies", &p); err != nil {
		return nil, nil, err
	}
	for name, px := range p.Proxies {
		switch strings.ToLower(px.Type) {
		case "direct":
			direct = append(direct, name)
		case "block", "reject", "rejectdrop", "reject-drop":
			reject = append(reject, name)
		}
	}
	sort.Strings(direct)
	sort.Strings(reject)
	return direct, reject, nil
}
