// Package v2ray reads a v2ray-core or an Xray-core kernel through the gRPC
// StatsService its API serves, over cleartext HTTP/2.
//
// These kernels list no connections: they count what each outbound has
// carried since the kernel started, when the configuration asks for it
// ("stats": {} and policy.system.statsOutboundUplink/Downlink). A snapshot
// of one is therefore its outbounds, each as a counter that never closes
// (kernel.Snapshot.Aggregate), and says nothing of hosts, rules or
// processes.
package v2ray

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"flowtrace/internal/kernel"
)

// The two kernels serve the same service under the names of their own
// packages. Which one answers tells which kernel it is.
const (
	flavorXray  = "xray"
	flavorV2Ray = "v2ray"

	xrayQueryStats  = "/xray.app.stats.command.StatsService/QueryStats"
	v2rayQueryStats = "/v2ray.core.app.stats.command.StatsService/QueryStats"
)

func pathOf(flavor string) string {
	if flavor == flavorXray {
		return xrayQueryStats
	}
	return v2rayQueryStats
}

// The statuses of gRPC told apart here.
const (
	grpcOK            = 0
	grpcUnimplemented = 12
	// noGRPC is the status of an answer that is not gRPC's, or of none.
	noGRPC = -1
)

// maxResponse bounds what is read of an answer: the counters of thousands
// of users are well below it.
const maxResponse = 32 << 20

// Client is a kernel.Source and a kernel.NamedKernel. It is no
// kernel.ProcessFinder: the kernels count by outbound, and know of no
// process.
type Client struct {
	key, name string
	base      string // http://host:port
	http      *http.Client

	mu     sync.Mutex
	flavor string // flavorXray or flavorV2Ray, once one of them answered
}

var (
	_ kernel.Source      = (*Client)(nil)
	_ kernel.NamedKernel = (*Client)(nil)
)

// NewTCP reads the API at host:port, as the "api" inbound (or api.listen)
// of the configuration sets it. addr may carry a scheme (http://, grpc://).
// The API takes no secret.
func NewTCP(addr string) *Client {
	host := strings.TrimSpace(addr)
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	host = strings.TrimRight(host, "/")
	// HTTP/2 without TLS, and without asking the server first whether it
	// speaks it (prior knowledge): what a gRPC server without TLS takes.
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	return &Client{
		// One key for both kernels: which of them is at the address is known
		// once it answers, and what it carried stays one source's when the
		// other is put in its place.
		key:  "v2ray:" + host,
		name: host,
		base: "http://" + host,
		http: &http.Client{Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
			Protocols:           protocols,
			DisableCompression:  true,
			MaxIdleConns:        1,
			MaxIdleConnsPerHost: 1,
			IdleConnTimeout:     30 * time.Second,
		}},
	}
}

func (c *Client) Key() string  { return c.key }
func (c *Client) Name() string { return c.name }
func (c *Client) Close()       { c.http.CloseIdleConnections() }

// Kernel is the kernel that answered: xray or v2ray. Before either has, it
// is v2ray, whose protocol both speak.
func (c *Client) Kernel() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flavor == "" {
		return flavorV2Ray
	}
	return c.flavor
}

func (c *Client) setFlavor(flavor string) {
	c.mu.Lock()
	c.flavor = flavor
	c.mu.Unlock()
}

func (c *Client) knownFlavor() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.flavor
}

// statusError is a call the server answered with a status other than OK.
type statusError struct {
	code int
	msg  string
}

func (e *statusError) Error() string {
	if e.msg == "" {
		return fmt.Sprintf("gRPC status %d", e.code)
	}
	return fmt.Sprintf("gRPC status %d: %s", e.code, e.msg)
}

// queryStats asks the service at servicePath for every counter. Beside
// them it returns the status of the call: grpcOK with the counters, the
// server's own with an error when it refused, and noGRPC when what
// answered, if anything did, is no gRPC server.
func (c *Client) queryStats(ctx context.Context, servicePath string) ([]stat, int, error) {
	body := frameGRPC(encodeQueryStatsRequest("", false))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+servicePath, bytes.NewReader(body))
	if err != nil {
		return nil, noGRPC, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, noGRPC, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, noGRPC, fmt.Errorf("not a gRPC server: %s", resp.Status)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(ct), "application/grpc") {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, noGRPC, fmt.Errorf("not a gRPC server: content type %q", ct)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, noGRPC, err
	}
	if len(raw) > maxResponse {
		return nil, noGRPC, fmt.Errorf("answer larger than %d MB", maxResponse>>20)
	}
	// The status follows the body, in the trailers, which are there once the
	// body is read. A call refused outright has no body, and its status is
	// among the headers.
	from := resp.Trailer
	if from.Get("Grpc-Status") == "" {
		from = resp.Header
	}
	code, err := strconv.Atoi(strings.TrimSpace(from.Get("Grpc-Status")))
	if err != nil {
		return nil, noGRPC, errors.New("not a gRPC server: no grpc-status")
	}
	if code != grpcOK {
		msg := from.Get("Grpc-Message")
		if plain, err := url.PathUnescape(msg); err == nil {
			msg = plain
		}
		return nil, code, &statusError{code, msg}
	}
	msg, err := unframeGRPC(raw)
	if err != nil {
		return nil, noGRPC, err
	}
	stats, err := decodeQueryStatsResponse(msg)
	if err != nil {
		return nil, noGRPC, err
	}
	return stats, grpcOK, nil
}

// detect finds which of the two kernels answers, and returns its counters.
// The kernel that answered last is asked first, Xray before v2ray when
// neither has.
func (c *Client) detect(ctx context.Context) ([]stat, string, error) {
	order := [2]string{flavorXray, flavorV2Ray}
	if c.knownFlavor() == flavorV2Ray {
		order = [2]string{flavorV2Ray, flavorXray}
	}
	var refused error
	for _, flavor := range order {
		stats, status, err := c.queryStats(ctx, pathOf(flavor))
		if err == nil {
			c.setFlavor(flavor)
			return stats, flavor, nil
		}
		if status == noGRPC {
			// No kernel there, or another program: the other kernel's name
			// for the service would fare no better.
			return nil, "", err
		}
		// A gRPC server that does not serve it under this name, which is
		// what each kernel says of the other's (Unimplemented).
		refused = err
	}
	c.setFlavor("")
	return nil, "", fmt.Errorf("no StatsService of Xray or v2ray at %s (is \"StatsService\" among the services of its api?): %w", c.name, refused)
}

// Version tells whether a kernel answers, and learns which. The service
// tells no version: what is known of the kernel is that it speaks gRPC.
func (c *Client) Version(ctx context.Context) (string, error) {
	if _, _, err := c.detect(ctx); err != nil {
		return "", err
	}
	return "gRPC", nil
}

// stats reads every counter of the kernel, finding out first which kernel
// it is when that is not known.
func (c *Client) stats(ctx context.Context) ([]stat, error) {
	flavor := c.knownFlavor()
	if flavor == "" {
		stats, _, err := c.detect(ctx)
		return stats, err
	}
	stats, status, err := c.queryStats(ctx, pathOf(flavor))
	if status == grpcUnimplemented {
		// The other kernel took its place at the address: Version finds out.
		c.setFlavor("")
	}
	return stats, err
}

// traffic is what the counters say each outbound carried, up and down,
// and what the inbounds took in together, the API's own aside.
type traffic struct {
	outbounds    map[string][2]int64
	inUp, inDown int64
}

// The names of the counters: outbound>>>proxy>>>traffic>>>uplink.
const nameSep = ">>>"

func trafficOf(stats []stat) traffic {
	t := traffic{outbounds: map[string][2]int64{}}
	for _, s := range stats {
		part := strings.Split(s.Name, nameSep)
		if len(part) != 4 || part[1] == "" || part[2] != "traffic" {
			continue
		}
		way := 0
		switch part[3] {
		case "uplink":
		case "downlink":
			way = 1
		default:
			continue
		}
		switch part[0] {
		case "outbound":
			v := t.outbounds[part[1]]
			v[way] += s.Value
			t.outbounds[part[1]] = v
		case "inbound":
			// The inbound of the API carries FlowTrace's own questions.
			if strings.EqualFold(part[1], "api") {
				continue
			}
			if way == 0 {
				t.inUp += s.Value
			} else {
				t.inDown += s.Value
			}
		}
		// The counters of users (user>>>email) count the same traffic again.
	}
	return t
}

func (t traffic) tags() []string {
	tags := make([]string, 0, len(t.outbounds))
	for tag := range t.outbounds {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	return tags
}

// Snapshot is the outbounds as counters, in the order of their tags, and
// their sum. A kernel that counts its inbounds alone has no outbound to
// name: what those took in is its totals, with no counter.
func (c *Client) Snapshot(ctx context.Context) (*kernel.Snapshot, error) {
	stats, err := c.stats(ctx)
	if err != nil {
		return nil, err
	}
	t := trafficOf(stats)
	s := &kernel.Snapshot{Aggregate: true}
	if len(t.outbounds) == 0 {
		s.UploadTotal, s.DownloadTotal = t.inUp, t.inDown
		return s, nil
	}
	for _, tag := range t.tags() {
		v := t.outbounds[tag]
		s.Conns = append(s.Conns, kernel.Conn{ID: "outbound:" + tag, Node: tag, Upload: v[0], Download: v[1]})
		s.UploadTotal += v[0]
		s.DownloadTotal += v[1]
	}
	return s, nil
}

// Outbounds tells the outbounds that leave without a proxy and those that
// drop traffic by their tags, which is all the service says of them: the
// names the protocols have (freedom, blackhole) and those the
// configurations people share give them (direct, block, blocked).
func (c *Client) Outbounds(ctx context.Context) (direct, reject []string, err error) {
	stats, err := c.stats(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, tag := range trafficOf(stats).tags() {
		switch n := strings.ToLower(tag); {
		case n == "freedom" || strings.Contains(n, "direct"):
			direct = append(direct, tag)
		case n == "block" || n == "blocked" || n == "blackhole" || n == "reject" || n == "reject-drop":
			reject = append(reject, tag)
		}
	}
	return direct, reject, nil
}
