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
	"time"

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

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	if c.secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.secret)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		io.Copy(io.Discard, resp.Body)
		return kernel.ErrUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("GET %s: %s: %s", path, resp.Status, strings.TrimSpace(string(msg)))
	}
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

// wire is /connections as sing-box writes it.
type wire struct {
	DownloadTotal int64 `json:"downloadTotal"`
	UploadTotal   int64 `json:"uploadTotal"`
	Connections   []struct {
		ID       string `json:"id"`
		Upload   int64  `json:"upload"`
		Download int64  `json:"download"`
		Metadata struct {
			Host          string `json:"host"`
			SniffHost     string `json:"sniffHost"`
			DestinationIP string `json:"destinationIP"`
			Process       string `json:"process"`
			ProcessPath   string `json:"processPath"`
		} `json:"metadata"`
		Chains      []string `json:"chains"`
		Rule        string   `json:"rule"`
		RulePayload string   `json:"rulePayload"`
	} `json:"connections"`
}

func (c *Client) Snapshot(ctx context.Context) (*kernel.Snapshot, error) {
	var w wire
	if err := c.get(ctx, "/connections", &w); err != nil {
		return nil, err
	}
	s := &kernel.Snapshot{
		UploadTotal:   w.UploadTotal,
		DownloadTotal: w.DownloadTotal,
		Conns:         make([]kernel.Conn, len(w.Connections)),
	}
	for i := range w.Connections {
		wc := &w.Connections[i]
		k := &s.Conns[i]
		k.ID, k.Upload, k.Download = wc.ID, wc.Upload, wc.Download
		// host holds the sniffed domain too; sing-box writes no sniffHost.
		k.Host, k.Sniffed, k.DestIP = wc.Metadata.Host, wc.Metadata.SniffHost, wc.Metadata.DestinationIP
		k.Process = processName(wc.Metadata.Process, wc.Metadata.ProcessPath)
		// chains runs, as mihomo's, from the outbound that carries the
		// connection up to the group the rule named.
		if n := len(wc.Chains); n > 0 {
			k.Node, k.Group = wc.Chains[0], wc.Chains[n-1]
		}
		k.Rule = normalizeRule(wc.Rule, wc.RulePayload)
	}
	return s, nil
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
