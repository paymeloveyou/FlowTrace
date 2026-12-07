// Package mihomo reads a mihomo (Clash.Meta) kernel through its external
// controller, over a local named pipe or over TCP.
package mihomo

import (
	"bytes"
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

// Client is a kernel.Source, a kernel.NamedKernel, a kernel.ProcessFinder
// and a kernel.SubscriptionReader.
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
	_ kernel.Source             = (*Client)(nil)
	_ kernel.NamedKernel        = (*Client)(nil)
	_ kernel.ProcessFinder      = (*Client)(nil)
	_ kernel.SubscriptionReader = (*Client)(nil)
)

// NewTCP reads a controller at host:port, as external-controller sets it.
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
		key:    "tcp:" + host,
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
		base: "http://mihomo",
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
func (c *Client) Kernel() string { return "mihomo" }
func (c *Client) Close()         { c.http.CloseIdleConnections() }

// send makes a request of the controller. The body of the response is
// the caller's to read and close, once the controller answered with
// success.
func (c *Client) send(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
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
		return nil, fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, bytes.TrimSpace(msg))
	}
	return resp, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	resp, err := c.send(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) Version(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	if err := c.do(ctx, http.MethodGet, "/version", nil, &v); err != nil {
		return "", err
	}
	if v.Version == "" {
		return "", fmt.Errorf("not a mihomo controller")
	}
	// sing-box speaks the same API, with other connections and no
	// find-process-mode: it is read by package singbox.
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(v.Version)), "sing-box") {
		return "", fmt.Errorf("controller is sing-box (%s), not mihomo", v.Version)
	}
	return v.Version, nil
}

// Snapshot reads /connections. chains runs, in what mihomo writes, from
// the outbound that carries a connection up to the group the rule named;
// a rule's payload, apart, follows it in brackets: RuleSet(proxy).
func (c *Client) Snapshot(ctx context.Context) (*kernel.Snapshot, error) {
	resp, err := c.send(ctx, http.MethodGet, "/connections", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	c.parseMu.Lock()
	defer c.parseMu.Unlock()
	c.parser.Dialect = clashjson.Mihomo
	return c.parser.Read(resp.Body)
}

// Outbounds reads /proxies for the outbounds of type Direct and of the
// types that drop traffic.
func (c *Client) Outbounds(ctx context.Context) (direct, reject []string, err error) {
	var p struct {
		Proxies map[string]struct {
			Type string `json:"type"`
		} `json:"proxies"`
	}
	if err := c.do(ctx, http.MethodGet, "/proxies", nil, &p); err != nil {
		return nil, nil, err
	}
	for name, px := range p.Proxies {
		switch strings.ToLower(px.Type) {
		case "direct":
			direct = append(direct, name)
		case "reject", "rejectdrop", "reject-drop":
			reject = append(reject, name)
		}
	}
	return direct, reject, nil
}

// Subscriptions reads /providers/proxies for what the subscriptions of the
// proxy providers say of their quota: those that name a total, in the order
// of their names. A provider without one, as a file of nodes or the
// kernel's own "default", is left out. Nothing of the nodes is kept.
func (c *Client) Subscriptions(ctx context.Context) ([]kernel.SubscriptionInfo, error) {
	var p struct {
		Providers map[string]struct {
			Name             string `json:"name"`
			SubscriptionInfo *struct {
				Upload   int64 `json:"Upload"`
				Download int64 `json:"Download"`
				Total    int64 `json:"Total"`
				Expire   int64 `json:"Expire"`
			} `json:"subscriptionInfo"`
		} `json:"providers"`
	}
	if err := c.do(ctx, http.MethodGet, "/providers/proxies", nil, &p); err != nil {
		return nil, err
	}
	var out []kernel.SubscriptionInfo
	for name, prov := range p.Providers {
		info := prov.SubscriptionInfo
		if info == nil || info.Total <= 0 {
			continue
		}
		if prov.Name != "" {
			name = prov.Name
		}
		out = append(out, kernel.SubscriptionInfo{
			Provider: name,
			Upload:   max(info.Upload, 0),
			Download: max(info.Download, 0),
			Total:    info.Total,
			Expire:   max(info.Expire, 0),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Provider < out[j].Provider })
	return out, nil
}

func (c *Client) ProcessMode(ctx context.Context) (string, error) {
	var cfg struct {
		Mode string `json:"find-process-mode"`
	}
	if err := c.do(ctx, http.MethodGet, "/configs", nil, &cfg); err != nil {
		return "", err
	}
	return cfg.Mode, nil
}

func (c *Client) SetProcessMode(ctx context.Context, mode string) error {
	return c.do(ctx, http.MethodPatch, "/configs", map[string]string{"find-process-mode": mode}, nil)
}
