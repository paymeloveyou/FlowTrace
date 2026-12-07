//go:build integration

package singbox

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"flowtrace/internal/kernel"
)

// TestRealKernel reads a sing-box that runs, as the lab's does:
//
//	go test -tags=integration -run RealKernel -v ./internal/singbox
//
// SINGBOX_API and SINGBOX_SECRET say where its API is (127.0.0.1:29091 and
// flowtally-test when unset). With SINGBOX_PROXY, the address of its mixed
// or HTTP inbound, and SINGBOX_TARGET, an http:// URL to fetch through it,
// the test also carries traffic and looks for it in the snapshots.
func TestRealKernel(t *testing.T) {
	env := func(name, unset string) string {
		if v, ok := os.LookupEnv(name); ok {
			return v
		}
		return unset
	}
	c := NewTCP(env("SINGBOX_API", "127.0.0.1:29091"), env("SINGBOX_SECRET", "flowtally-test"))
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	version, err := c.Version(ctx)
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if !strings.HasPrefix(version, "v") || strings.Contains(strings.ToLower(version), "sing-box") {
		t.Errorf("version %q, want it as v1.14.8", version)
	}
	t.Logf("%s: sing-box %s", c.Key(), version)

	direct, reject, err := c.Outbounds(ctx)
	if err != nil {
		t.Fatalf("Outbounds: %v", err)
	}
	t.Logf("direct %q, reject %q", direct, reject)
	if !slices.Contains(direct, "direct") {
		t.Errorf("no outbound named direct among the direct ones: %q", direct)
	}

	before, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	t.Logf("%d connections open, %d up %d down so far", len(before.Conns), before.UploadTotal, before.DownloadTotal)
	for _, k := range before.Conns {
		t.Logf("  %+v", k)
	}

	proxy, target := os.Getenv("SINGBOX_PROXY"), os.Getenv("SINGBOX_TARGET")
	if proxy == "" || target == "" {
		t.Log("SINGBOX_PROXY and SINGBOX_TARGET are not both set: no traffic carried")
		return
	}
	to, err := url.Parse(target)
	if err != nil || to.Scheme != "http" {
		t.Fatalf("SINGBOX_TARGET %q is no http:// URL (%v)", target, err)
	}

	// The download goes through a tunnel that stays open once it is read: a
	// request the proxy makes itself is gone from the kernel's connections
	// as soon as the kernel has the answer, before a snapshot shows it.
	tunnel, body := download(t, ctx, proxy, to)
	defer tunnel.Close()

	// The kernel counts what it has copied a moment after it has.
	var seen *kernel.Conn
	var after *kernel.Snapshot
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if after, err = c.Snapshot(ctx); err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		seen = nil
		for i, k := range after.Conns {
			if (k.Host == to.Hostname() || k.DestIP == to.Hostname()) &&
				!slices.ContainsFunc(before.Conns, func(b kernel.Conn) bool { return b.ID == k.ID }) {
				seen = &after.Conns[i]
			}
		}
		if seen != nil && seen.Download >= body || time.Now().After(deadline) {
			break
		}
	}
	if seen == nil {
		t.Fatalf("no connection to %s in the snapshots: %+v", to.Hostname(), after.Conns)
	}
	t.Logf("the connection: %+v", *seen)
	if seen.Download < body || seen.Upload <= 0 {
		t.Errorf("the connection carried %d up %d down, for a body of %d bytes", seen.Upload, seen.Download, body)
	}
	if seen.Node == "" || seen.Group == "" {
		t.Errorf("no node or no group: %+v", *seen)
	}
	if seen.Rule == "" || strings.Contains(seen.Rule, "=>") {
		t.Errorf("the rule %q: none, or it still says what it did", seen.Rule)
	}
	up, down := after.UploadTotal-before.UploadTotal, after.DownloadTotal-before.DownloadTotal
	t.Logf("read %d bytes; the kernel's totals grew by %d up %d down", body, up, down)
	if up <= 0 || down < body {
		t.Errorf("the totals grew by %d up %d down, for a body of %d bytes", up, down, body)
	}
}

// TestDiscoverRealKernel checks that Discover finds a running local sing-box
// controller without a secret when SINGBOX_DISCOVER_ADDR is set (e.g. "127.0.0.1:28099").
func TestDiscoverRealKernel(t *testing.T) {
	wantAddr := os.Getenv("SINGBOX_DISCOVER_ADDR")
	if wantAddr == "" {
		t.Skip("SINGBOX_DISCOVER_ADDR is not set")
	}
	found := Discover()
	t.Logf("Discover() = %q", found)
	wantDesc := "tcp:" + wantAddr
	if !slices.Contains(found, wantDesc) {
		t.Fatalf("Discover() = %q, want %q", found, wantDesc)
	}
	c := NewLocal(wantDesc)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ver, err := c.Version(ctx)
	if err != nil {
		t.Fatalf("NewLocal(%q).Version: %v", wantDesc, err)
	}
	t.Logf("discovered %s -> sing-box %s", c.Key(), ver)
}

// download fetches to through a tunnel the proxy opens (CONNECT), and
// returns the tunnel, still open, with the size of what it read.
func download(t *testing.T, ctx context.Context, proxy string, to *url.URL) (net.Conn, int64) {
	t.Helper()
	host := to.Host
	if to.Port() == "" {
		host = net.JoinHostPort(to.Hostname(), "80")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", proxy)
	if err != nil {
		t.Fatalf("the proxy: %v", err)
	}
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	r := bufio.NewReader(conn)
	ask := func(req *http.Request, write func(io.Writer) error) *http.Response {
		if err := write(conn); err != nil {
			t.Fatalf("%s %s through %s: %v", req.Method, req.URL, proxy, err)
		}
		resp, err := http.ReadResponse(r, req)
		if err != nil {
			t.Fatalf("%s %s through %s: %v", req.Method, req.URL, proxy, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s through %s: %s", req.Method, req.URL, proxy, resp.Status)
		}
		return resp
	}
	open := &http.Request{Method: http.MethodConnect, URL: &url.URL{Host: host}, Host: host, Header: http.Header{}}
	ask(open, func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", host, host)
		return err
	})
	get, err := http.NewRequestWithContext(ctx, http.MethodGet, to.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := ask(get, get.Write)
	n, err := io.Copy(io.Discard, resp.Body)
	if err != nil {
		t.Fatalf("reading %s: %v", to, err)
	}
	return conn, n
}
