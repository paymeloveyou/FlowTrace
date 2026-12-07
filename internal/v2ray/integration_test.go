//go:build integration

package v2ray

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
	"testing"
	"time"
)

// TestRealKernel reads a v2ray or an Xray that runs, as the lab's do:
//
//	go test -tags=integration -run RealKernel -v ./internal/v2ray
//
// V2RAY_API says where its API is (127.0.0.1:29092 when unset), and
// V2RAY_EXPECT_KERNEL which of the two it must turn out to be (v2ray or
// xray; either when unset). With V2RAY_PROXY, the address of its HTTP or
// mixed inbound, and V2RAY_TARGET, an http:// URL to fetch through it, the
// test also carries traffic and looks for it in the counters.
func TestRealKernel(t *testing.T) {
	env := func(name, unset string) string {
		if v, ok := os.LookupEnv(name); ok {
			return v
		}
		return unset
	}
	c := NewTCP(env("V2RAY_API", "127.0.0.1:29092"))
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	version, err := c.Version(ctx)
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if version != "gRPC" {
		t.Errorf("version %q, want gRPC", version)
	}
	t.Logf("%s: %s %s", c.Key(), c.Kernel(), version)
	if want := os.Getenv("V2RAY_EXPECT_KERNEL"); want != "" && c.Kernel() != want {
		t.Errorf("the kernel is taken for a %s, want %s", c.Kernel(), want)
	}
	if k := c.Kernel(); k != "v2ray" && k != "xray" {
		t.Errorf("kernel %q", k)
	}

	direct, reject, err := c.Outbounds(ctx)
	if err != nil {
		t.Fatalf("Outbounds: %v", err)
	}
	t.Logf("direct %q, reject %q", direct, reject)

	before, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !before.Aggregate {
		t.Error("the snapshot does not say it is of counters")
	}
	t.Logf("%d outbounds counted, %d up %d down so far", len(before.Conns), before.UploadTotal, before.DownloadTotal)
	var up, down int64
	for _, k := range before.Conns {
		t.Logf("  %+v", k)
		if k.ID != "outbound:"+k.Node || k.Node == "" || k.Host != "" || k.Group != "" {
			t.Errorf("the counter %+v is not an outbound's alone", k)
		}
		up, down = up+k.Upload, down+k.Download
	}
	if len(before.Conns) > 0 && (up != before.UploadTotal || down != before.DownloadTotal) {
		t.Errorf("the outbounds sum to %d up %d down, the totals are %d up %d down", up, down, before.UploadTotal, before.DownloadTotal)
	}

	proxy, target := os.Getenv("V2RAY_PROXY"), os.Getenv("V2RAY_TARGET")
	if proxy == "" || target == "" {
		t.Log("V2RAY_PROXY and V2RAY_TARGET are not both set: no traffic carried")
		return
	}
	to, err := url.Parse(target)
	if err != nil || to.Scheme != "http" {
		t.Fatalf("V2RAY_TARGET %q is no http:// URL (%v)", target, err)
	}
	body := download(t, ctx, proxy, to)

	// The kernel counts what it has copied a moment after it has, and some
	// of it once the connection has closed.
	after := before
	grew := func() (int64, int64) {
		return after.UploadTotal - before.UploadTotal, after.DownloadTotal - before.DownloadTotal
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if after, err = c.Snapshot(ctx); err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		if _, down := grew(); down >= body || time.Now().After(deadline) {
			break
		}
	}
	up, down = grew()
	t.Logf("read %d bytes; the kernel's totals grew by %d up %d down", body, up, down)
	if !after.Aggregate || up <= 0 || down < body {
		t.Errorf("the totals grew by %d up %d down, for a body of %d bytes", up, down, body)
	}
	// One outbound carried it.
	var carried []string
	for _, k := range after.Conns {
		was := int64(0)
		for _, b := range before.Conns {
			if b.ID == k.ID {
				was = b.Download
			}
		}
		if k.Download-was >= body {
			carried = append(carried, k.Node)
		}
		t.Logf("  %+v", k)
	}
	if len(carried) == 0 {
		t.Errorf("no outbound's counter grew by the %d bytes read: %+v", body, after.Conns)
	} else {
		t.Logf("carried by %q", carried)
	}
}

// TestDiscoverRealKernel checks that Discover finds the API of a v2ray or
// an Xray that runs on this computer, when V2RAY_DISCOVER_ADDR says where
// it is (e.g. "127.0.0.1:28092").
func TestDiscoverRealKernel(t *testing.T) {
	wantAddr := os.Getenv("V2RAY_DISCOVER_ADDR")
	if wantAddr == "" {
		t.Skip("V2RAY_DISCOVER_ADDR is not set")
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
	t.Logf("discovered %s -> %s %s", c.Key(), c.Kernel(), ver)
	if want := os.Getenv("V2RAY_EXPECT_KERNEL"); want != "" && c.Kernel() != want {
		t.Errorf("the kernel is taken for a %s, want %s", c.Kernel(), want)
	}
}

// download fetches to through a tunnel the proxy opens (CONNECT), closes
// the tunnel, and returns the size of what it read.
func download(t *testing.T, ctx context.Context, proxy string, to *url.URL) int64 {
	t.Helper()
	host := to.Host
	if to.Port() == "" {
		host = net.JoinHostPort(to.Hostname(), "80")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", proxy)
	if err != nil {
		t.Fatalf("the proxy: %v", err)
	}
	defer conn.Close()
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
	return n
}
