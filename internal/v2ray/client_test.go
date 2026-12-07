package v2ray

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flowtrace/internal/kernel"
)

// encodeStats is a QueryStatsResponse on the wire, as the kernels write
// it: a value of zero is left out.
func encodeStats(stats ...stat) []byte {
	var out []byte
	for _, s := range stats {
		var m []byte
		if s.Name != "" {
			m = append(m, 1<<3|wireBytes)
			m = binary.AppendUvarint(m, uint64(len(s.Name)))
			m = append(m, s.Name...)
		}
		if s.Value != 0 {
			m = append(m, 2<<3|wireVarint)
			m = binary.AppendUvarint(m, uint64(s.Value))
		}
		out = append(out, 1<<3|wireBytes)
		out = binary.AppendUvarint(out, uint64(len(m)))
		out = append(out, m...)
	}
	return out
}

// mock is a gRPC server over HTTP/2 without TLS that serves the
// StatsService of one of the two kernels, as that kernel does.
type mock struct {
	t      *testing.T
	flavor string // the kernel it is: flavorXray or flavorV2Ray; neither serves no StatsService

	mu    sync.Mutex
	stats []stat
	raw   []byte // when set, the body of the answer, as it is

	calls atomic.Int32
	addr  string
}

func (m *mock) set(stats ...stat) {
	m.mu.Lock()
	m.stats = stats
	m.mu.Unlock()
}

func (m *mock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.calls.Add(1)
	if r.ProtoMajor != 2 || r.Method != http.MethodPost ||
		r.Header.Get("Content-Type") != "application/grpc" || r.Header.Get("TE") != "trailers" {
		m.t.Errorf("%s %s over %s with headers %v: not a gRPC call", r.Method, r.URL.Path, r.Proto, r.Header)
	}
	w.Header().Set("Content-Type", "application/grpc")
	m.mu.Lock()
	flavor := m.flavor
	m.mu.Unlock()
	if r.URL.Path != pathOf(flavor) || flavor == "" {
		// As grpc-go refuses a service it does not have: with no body, the
		// status among the headers.
		w.Header().Set("Grpc-Status", "12")
		w.Header().Set("Grpc-Message", "unknown service "+strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[0])
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		m.t.Errorf("reading the call: %v", err)
	}
	if msg, err := unframeGRPC(body); err != nil || len(msg) != 0 {
		m.t.Errorf("the call holds % x (%v), want the frame of an empty request", body, err)
	}
	m.mu.Lock()
	answer := frameGRPC(encodeStats(m.stats...))
	if m.raw != nil {
		answer = m.raw
	}
	m.mu.Unlock()
	// The status follows the body, in the trailers.
	w.Header().Set("Trailer", "Grpc-Status, Grpc-Message")
	w.Write(answer)
	w.Header().Set("Grpc-Status", "0")
	w.Header().Set("Grpc-Message", "")
}

// serve starts a kernel's API on a loopback port.
func serve(t *testing.T, flavor string, stats ...stat) *mock {
	t.Helper()
	m := &mock{t: t, flavor: flavor, stats: stats}
	srv := httptest.NewUnstartedServer(m)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	m.addr = srv.Listener.Addr().String()
	return m
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestRequestOnTheWire(t *testing.T) {
	if b := encodeQueryStatsRequest("", false); len(b) != 0 {
		t.Errorf("the request for everything is % x, want no bytes", b)
	}
	if got, want := frameGRPC(encodeQueryStatsRequest("", false)), []byte{0, 0, 0, 0, 0}; !bytes.Equal(got, want) {
		t.Errorf("its frame is % x, want % x", got, want)
	}
	got := encodeQueryStatsRequest("outbound>>>", true)
	want := append([]byte{0x0a, 11}, "outbound>>>"...)
	want = append(want, 0x10, 1)
	if !bytes.Equal(got, want) {
		t.Errorf("a pattern, and reset: % x, want % x", got, want)
	}
	// It reads as the fields it was written from.
	field, wire, val, rest, err := readField(got)
	if err != nil || field != 1 || wire != wireBytes || string(val) != "outbound>>>" {
		t.Errorf("the pattern reads as field %d, wire %d, %q (%v)", field, wire, val, err)
	}
	if field, wire, val, rest, err = readField(rest); err != nil || field != 2 || wire != wireVarint || !bytes.Equal(val, []byte{1}) || len(rest) != 0 {
		t.Errorf("reset reads as field %d, wire %d, % x, then % x (%v)", field, wire, val, rest, err)
	}
}

func TestResponseOnTheWire(t *testing.T) {
	want := []stat{
		{"outbound>>>proxy>>>traffic>>>uplink", 1234},
		{"outbound>>>proxy>>>traffic>>>downlink", 1 << 40},
		{"outbound>>>direct>>>traffic>>>uplink", 0}, // not on the wire
		{"", 7},
		{"negative", -1}, // ten bytes of varint
	}
	raw := encodeStats(want...)
	got, err := decodeQueryStatsResponse(raw)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("read back as %+v (%v), want %+v", got, err, want)
	}
	// The bytes of a counter of 5, as the kernels write one.
	one := []byte{0x0a, 0x05, 0x0a, 0x01, 'a', 0x10, 0x05}
	if got, err := decodeQueryStatsResponse(one); err != nil || !reflect.DeepEqual(got, []stat{{"a", 5}}) {
		t.Errorf("% x read as %+v (%v)", one, got, err)
	}
	if got, err := decodeQueryStatsResponse(nil); err != nil || len(got) != 0 {
		t.Errorf("no counters read as %+v (%v)", got, err)
	}

	// Fields of a later version, of every wire type, in the answer and in a
	// counter, are passed over.
	later := []byte{
		0x18, 0x96, 0x01, // field 3, a varint
		0x21, 1, 2, 3, 4, 5, 6, 7, 8, // field 4, 64 bits
		0x2a, 0x02, 'h', 'i', // field 5, bytes
		0x35, 1, 2, 3, 4, // field 6, 32 bits
	}
	counter := append([]byte{0x0a, 0x01, 'a'}, later...)
	counter = append(counter, 0x10, 0x05)
	msg := append([]byte(nil), later...)
	msg = append(msg, 0x0a, byte(len(counter)))
	msg = append(msg, counter...)
	msg = append(msg, later...)
	if got, err := decodeQueryStatsResponse(msg); err != nil || !reflect.DeepEqual(got, []stat{{"a", 5}}) {
		t.Errorf("with fields unknown: %+v (%v)", got, err)
	}

	// What is cut short, or is no protobuf, is an error and no panic.
	for name, bad := range map[string][]byte{
		"a tag cut short":             {0x80},
		"a length cut short":          {0x0a},
		"a length beyond the end":     {0x0a, 0x05, 0x0a, 0x01},
		"a length too large":          {0x0a, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		"a counter cut short":         {0x0a, 0x02, 0x0a, 0x05},
		"a value cut short":           {0x0a, 0x03, 0x0a, 0x00, 0x10},
		"a varint that never ends":    {0x0a, 0x0c, 0x10, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"64 bits cut short":           {0x21, 1, 2, 3},
		"32 bits cut short":           {0x35, 1},
		"a group, which no one sends": {0x0b},
		"field number 0":              {0x02, 0x00},
	} {
		if got, err := decodeQueryStatsResponse(bad); err == nil {
			t.Errorf("%s (% x) read as %+v", name, bad, got)
		}
	}
	// Every answer cut short at every byte is read or refused.
	for i := range raw {
		decodeQueryStatsResponse(raw[:i])
	}
}

func TestFrames(t *testing.T) {
	msg := encodeStats(stat{"a", 5})
	framed := frameGRPC(msg)
	if len(framed) != 5+len(msg) || framed[0] != 0 || binary.BigEndian.Uint32(framed[1:]) != uint32(len(msg)) {
		t.Fatalf("frame % x", framed)
	}
	if got, err := unframeGRPC(framed); err != nil || !bytes.Equal(got, msg) {
		t.Errorf("unframed as % x (%v)", got, err)
	}
	if got, err := unframeGRPC(frameGRPC(nil)); err != nil || len(got) != 0 {
		t.Errorf("an empty message unframed as % x (%v)", got, err)
	}
	compressed := append([]byte(nil), framed...)
	compressed[0] = 1
	for name, bad := range map[string][]byte{
		"nothing":            nil,
		"half a header":      {0, 0, 0},
		"a compressed frame": compressed,
		"a frame cut short":  framed[:len(framed)-1],
		"a frame and more":   append(append([]byte(nil), framed...), 0),
	} {
		got, err := unframeGRPC(bad)
		if err == nil {
			t.Errorf("%s unframed as % x", name, got)
		}
		if name == "a compressed frame" && !strings.Contains(err.Error(), "compressed") {
			t.Errorf("a compressed frame is refused with %q", err)
		}
	}
}

func TestNewTCP(t *testing.T) {
	for addr, host := range map[string]string{
		"127.0.0.1:10085":          "127.0.0.1:10085",
		" 127.0.0.1:10085 ":        "127.0.0.1:10085",
		"http://127.0.0.1:10085/":  "127.0.0.1:10085",
		"grpc://router.lan:10085":  "router.lan:10085",
		"grpc://router.lan:10085/": "router.lan:10085",
		"[::1]:10085":              "[::1]:10085",
	} {
		c := NewTCP(addr)
		if c.Key() != "v2ray:"+host || c.Name() != host {
			t.Errorf("NewTCP(%q): key %q, name %q", addr, c.Key(), c.Name())
		}
		// Before either kernel has answered.
		if c.Kernel() != "v2ray" {
			t.Errorf("NewTCP(%q) is a %s before it has answered", addr, c.Kernel())
		}
		c.Close()
	}
	var src kernel.Source = NewTCP("127.0.0.1:10085")
	if _, ok := src.(kernel.ProcessFinder); ok {
		t.Error("the client says it can look processes up")
	}
	if _, ok := src.(kernel.NamedKernel); !ok {
		t.Error("the client does not say which kernel it is")
	}
}

func TestKernelIsToldByWhichServiceAnswers(t *testing.T) {
	for _, flavor := range []string{flavorXray, flavorV2Ray} {
		m := serve(t, flavor, stat{"outbound>>>proxy>>>traffic>>>uplink", 1})
		c := NewTCP(m.addr)
		defer c.Close()
		version, err := c.Version(ctx(t))
		if err != nil || version != "gRPC" {
			t.Errorf("%s: version %q (%v)", flavor, version, err)
		}
		if c.Kernel() != flavor {
			t.Errorf("a %s is taken for a %s", flavor, c.Kernel())
		}
		// Xray is asked first: a v2ray refuses its name, then answers to its
		// own.
		want := int32(1)
		if flavor == flavorV2Ray {
			want = 2
		}
		if got := m.calls.Load(); got != want {
			t.Errorf("%s: %d calls to find it, want %d", flavor, got, want)
		}
		// Once known, it is asked under its own name alone, also when it is
		// asked again which it is.
		m.calls.Store(0)
		if _, err := c.Snapshot(ctx(t)); err != nil {
			t.Errorf("%s: %v", flavor, err)
		}
		if _, err := c.Version(ctx(t)); err != nil {
			t.Errorf("%s: %v", flavor, err)
		}
		if got := m.calls.Load(); got != 2 {
			t.Errorf("%s: %d calls for a snapshot and its version, want 2", flavor, got)
		}
	}
}

// The other kernel put at the address is found out, and what was the
// source stays the source.
func TestTheOtherKernelTakesItsPlace(t *testing.T) {
	m := serve(t, flavorV2Ray, stat{"outbound>>>proxy>>>traffic>>>uplink", 9})
	c := NewTCP(m.addr)
	defer c.Close()
	if _, err := c.Version(ctx(t)); err != nil || c.Kernel() != "v2ray" {
		t.Fatalf("%s (%v)", c.Kernel(), err)
	}
	m.mu.Lock()
	m.flavor = flavorXray
	m.mu.Unlock()
	if _, err := c.Snapshot(ctx(t)); err == nil {
		t.Fatal("the service of the kernel that is gone still answers")
	}
	if _, err := c.Version(ctx(t)); err != nil || c.Kernel() != "xray" || c.Key() != "v2ray:"+m.addr {
		t.Fatalf("after the change: %s, key %s (%v)", c.Kernel(), c.Key(), err)
	}
	if s, err := c.Snapshot(ctx(t)); err != nil || s.UploadTotal != 9 {
		t.Errorf("snapshot %+v (%v)", s, err)
	}
}

func TestSnapshotIsTheOutbounds(t *testing.T) {
	m := serve(t, flavorXray,
		stat{"outbound>>>proxy>>>traffic>>>uplink", 1000},
		stat{"outbound>>>proxy>>>traffic>>>downlink", 90000},
		stat{"outbound>>>direct>>>traffic>>>downlink", 500},
		stat{"outbound>>>direct>>>traffic>>>uplink", 40},
		stat{"outbound>>>block>>>traffic>>>uplink", 0},
		// What the inbounds took in is the same traffic, as is what the
		// users sent; the API's inbound carries FlowTrace's own questions.
		stat{"inbound>>>socks>>>traffic>>>uplink", 1040},
		stat{"inbound>>>socks>>>traffic>>>downlink", 90500},
		stat{"inbound>>>api>>>traffic>>>uplink", 77},
		stat{"inbound>>>api>>>traffic>>>downlink", 88888},
		stat{"user>>>me@example.com>>>traffic>>>uplink", 1040},
		stat{"user>>>me@example.com>>>traffic>>>downlink", 90500},
		// Not counters of traffic.
		stat{"outbound>>>proxy>>>traffic>>>sideways", 5},
		stat{"outbound>>>proxy>>>latency>>>uplink", 5},
		stat{"outbound>>>>>>traffic>>>uplink", 5},
		stat{"outbound>>>proxy", 5},
		stat{"", 5},
	)
	c := NewTCP(m.addr)
	defer c.Close()
	// Without Version first: the snapshot finds the kernel out.
	got, err := c.Snapshot(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	want := &kernel.Snapshot{UploadTotal: 1040, DownloadTotal: 90500, Aggregate: true, Conns: []kernel.Conn{
		{ID: "outbound:block", Node: "block"},
		{ID: "outbound:direct", Node: "direct", Upload: 40, Download: 500},
		{ID: "outbound:proxy", Node: "proxy", Upload: 1000, Download: 90000},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("snapshot\n %+v\nwant\n %+v", got, want)
	}
	if c.Kernel() != "xray" {
		t.Errorf("kernel %s", c.Kernel())
	}

	// The counters grow, and one of an outbound not used before shows.
	m.set(
		stat{"outbound>>>proxy>>>traffic>>>uplink", 1500},
		stat{"outbound>>>proxy>>>traffic>>>downlink", 95000},
		stat{"outbound>>>hk>>>traffic>>>downlink", 7},
	)
	got, err = c.Snapshot(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	want = &kernel.Snapshot{UploadTotal: 1500, DownloadTotal: 95007, Aggregate: true, Conns: []kernel.Conn{
		{ID: "outbound:hk", Node: "hk", Download: 7},
		{ID: "outbound:proxy", Node: "proxy", Upload: 1500, Download: 95000},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("snapshot\n %+v\nwant\n %+v", got, want)
	}
}

// A kernel that counts its inbounds alone has totals, and no outbound to
// book them to.
func TestSnapshotOfInboundsAlone(t *testing.T) {
	m := serve(t, flavorV2Ray,
		stat{"inbound>>>socks>>>traffic>>>uplink", 300},
		stat{"inbound>>>socks>>>traffic>>>downlink", 4000},
		stat{"inbound>>>http>>>traffic>>>uplink", 20},
		stat{"inbound>>>http>>>traffic>>>downlink", 500},
		stat{"inbound>>>api>>>traffic>>>uplink", 77},
		stat{"inbound>>>API>>>traffic>>>downlink", 88888},
		stat{"user>>>me@example.com>>>traffic>>>uplink", 320},
	)
	c := NewTCP(m.addr)
	defer c.Close()
	got, err := c.Snapshot(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if want := (&kernel.Snapshot{UploadTotal: 320, DownloadTotal: 4500, Aggregate: true}); !reflect.DeepEqual(got, want) {
		t.Errorf("snapshot %+v, want %+v", got, want)
	}
	if direct, reject, err := c.Outbounds(ctx(t)); err != nil || direct != nil || reject != nil {
		t.Errorf("outbounds of a kernel that counts none: %q, %q (%v)", direct, reject, err)
	}

	// A kernel that counts nothing is there, and has carried nothing.
	m.set()
	if got, err := c.Snapshot(ctx(t)); err != nil || !reflect.DeepEqual(got, &kernel.Snapshot{Aggregate: true}) {
		t.Errorf("snapshot of no counters: %+v (%v)", got, err)
	}
}

func TestOutboundsByTheirTags(t *testing.T) {
	var stats []stat
	for _, tag := range []string{"proxy", "direct", "Direct", "freedom", "direct-cn", "block", "blocked", "blackhole",
		"REJECT", "reject-drop", "hk-01", "blocklist-proxy", "rejected"} {
		stats = append(stats, stat{"outbound>>>" + tag + ">>>traffic>>>uplink", 1})
	}
	// An inbound is no outbound, whatever its tag.
	stats = append(stats, stat{"inbound>>>direct-in>>>traffic>>>uplink", 1})
	m := serve(t, flavorXray, stats...)
	c := NewTCP(m.addr)
	defer c.Close()
	direct, reject, err := c.Outbounds(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Direct", "direct", "direct-cn", "freedom"}; !reflect.DeepEqual(direct, want) {
		t.Errorf("direct %q, want %q", direct, want)
	}
	if want := []string{"REJECT", "blackhole", "block", "blocked", "reject-drop"}; !reflect.DeepEqual(reject, want) {
		t.Errorf("reject %q, want %q", reject, want)
	}
}

// What is not the StatsService of either kernel is refused, and not taken
// for a kernel that carried nothing.
func TestWhatIsNoStatsServiceIsRefused(t *testing.T) {
	check := func(name, addr string, statusOf func(error) bool) {
		t.Helper()
		c := NewTCP(addr)
		defer c.Close()
		if v, err := c.Version(ctx(t)); err == nil || !statusOf(err) {
			t.Errorf("%s: version %q, error %v", name, v, err)
		}
		if s, err := c.Snapshot(ctx(t)); err == nil {
			t.Errorf("%s: snapshot %+v", name, s)
		}
		if d, r, err := c.Outbounds(ctx(t)); err == nil {
			t.Errorf("%s: outbounds %q %q", name, d, r)
		}
		if c.Kernel() != "v2ray" {
			t.Errorf("%s is taken for a %s", name, c.Kernel())
		}
	}
	refused := func(err error) bool {
		var se *statusError
		return errors.As(err, &se) && se.code == grpcUnimplemented && strings.Contains(err.Error(), "StatsService")
	}
	notGRPC := func(err error) bool {
		var se *statusError
		return !errors.As(err, &se)
	}

	// An HTTP/1.1 server, as a kernel's Clash API or a proxy port.
	h1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":"v1.19.34"}`)
	}))
	defer h1.Close()
	check("an HTTP/1.1 server", h1.Listener.Addr().String(), notGRPC)

	// An HTTP/2 server that is no gRPC server.
	h2 := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{}`)
	}))
	h2.Config.Protocols = new(http.Protocols)
	h2.Config.Protocols.SetUnencryptedHTTP2(true)
	h2.Start()
	defer h2.Close()
	check("an HTTP/2 server", h2.Listener.Addr().String(), notGRPC)

	// A gRPC server whose api names no StatsService.
	check("a kernel without StatsService", serve(t, "").addr, refused)

	// A port that takes the connection and says nothing.
	silent, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	c := NewTCP(silent.Addr().String())
	defer c.Close()
	short, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.Version(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a silent port: %v", err)
	}

	// No one there.
	gone, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := gone.Addr().String()
	gone.Close()
	nowhere := NewTCP(addr)
	defer nowhere.Close()
	if v, err := nowhere.Version(ctx(t)); err == nil || !notGRPC(err) {
		t.Errorf("a closed port: version %q, error %v", v, err)
	}

	// An answer that is no frame, or a frame of what is no protobuf.
	for name, raw := range map[string][]byte{
		"a compressed frame":  append([]byte{1, 0, 0, 0, 2}, 0x0a, 0x00),
		"half a frame":        {0, 0, 0},
		"a frame of rubbish":  frameGRPC([]byte{0x0a, 0x7f, 1, 2}),
		"an answer of no use": {},
	} {
		m := serve(t, flavorXray)
		m.raw = raw
		check(name, m.addr, notGRPC)
	}
}

func TestLooksLikeV2RayCore(t *testing.T) {
	for exe, want := range map[string]bool{
		"v2ray.exe": true, "xray.exe": true, "wv2ray.exe": true, "wxray.exe": true,
		"Xray.exe": true, "V2RAY.EXE": true,
		"xray-windows-64.exe": true, "v2ray-windows-64.exe": true, "v2ray-core.exe": true,
		// The clients that run a kernel, and other programs.
		"v2rayN.exe": false, "v2rayNG.exe": false, "v2rayA.exe": false, "xrayui.exe": false,
		"chrome.exe": false, "mihomo.exe": false, "sing-box.exe": false, "": false,
	} {
		if looksLikeV2RayCore(exe) != want {
			t.Errorf("looksLikeV2RayCore(%q) = %v", exe, !want)
		}
	}
}
