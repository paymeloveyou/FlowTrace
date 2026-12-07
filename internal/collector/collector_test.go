package collector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"flowtrace/internal/kernel"
	"flowtrace/internal/store"
	"flowtrace/internal/sysproxy"
)

// fake is a kernel a test drives.
type fake struct {
	mu       sync.Mutex
	key      string
	down     bool // no kernel there
	up, dn   int64
	conns    []kernel.Conn
	mode     string
	modeSets []string
	reads    int
}

func (f *fake) Key() string  { return f.key }
func (f *fake) Name() string { return f.key }
func (f *fake) Close()       {}

func (f *fake) Version(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return "", syscall.ECONNREFUSED
	}
	return "v-test", nil
}

func (f *fake) Snapshot(context.Context) (*kernel.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errors.New("gone")
	}
	f.reads++
	return &kernel.Snapshot{UploadTotal: f.up, DownloadTotal: f.dn, Conns: append([]kernel.Conn(nil), f.conns...)}, nil
}

func (f *fake) Outbounds(context.Context) ([]string, []string, error) { return nil, nil, nil }

func (f *fake) ProcessMode(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mode, nil
}

func (f *fake) SetProcessMode(_ context.Context, mode string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mode = mode
	f.modeSets = append(f.modeSets, mode)
	return nil
}

// set changes what the kernel reports and waits until the collector has
// read it.
func (f *fake) set(t *testing.T, change func()) {
	t.Helper()
	f.mu.Lock()
	change()
	at := f.reads
	f.mu.Unlock()
	f.await(t, func() bool { return f.reads > at })
}

func (f *fake) await(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.mu.Lock()
		done := ok()
		f.mu.Unlock()
		if done {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the collector did not get there in time")
		}
		time.Sleep(time.Millisecond)
	}
}

type harness struct {
	c      *Collector
	st     *store.Store
	cancel context.CancelFunc
	done   chan struct{}

	mu    sync.Mutex
	local map[string]*fake
}

func start(t *testing.T, local ...*fake) *harness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &harness{st: st, local: map[string]*fake{}}
	for _, f := range local {
		h.local[f.key] = f
	}
	h.run(t, Options{
		Local: func() []string {
			h.mu.Lock()
			defer h.mu.Unlock()
			var names []string
			for name := range h.local {
				names = append(names, name)
			}
			return names
		},
		Open: func(name string) kernel.Source {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.local[name]
		},
	})
	return h
}

// run starts a collector over the harness's store, quick to read and slow
// to write, with the sources opt says.
func (h *harness) run(t *testing.T, opt Options) {
	t.Helper()
	opt.Store, opt.Interval, opt.Flush, opt.Logf = h.st, 2*time.Millisecond, time.Hour, t.Logf
	c, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h.c, h.cancel, h.done = c, cancel, done
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func (h *harness) stop() {
	h.cancel()
	<-h.done
}

func (h *harness) total(t *testing.T) store.Amount {
	t.Helper()
	if err := h.c.Flush(); err != nil {
		t.Fatal(err)
	}
	tot, err := h.st.Totals(store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	return tot.All()
}

func conn(id string, up, down int64) kernel.Conn {
	return kernel.Conn{ID: id, Upload: up, Download: down, Host: "a.example.com", Node: "n", Group: "g", Rule: "Match"}
}

func TestCollectsAndSurvivesARestartOfTheKernel(t *testing.T) {
	f := &fake{key: "k", up: 1000, dn: 5000, conns: []kernel.Conn{conn("a", 900, 4000)}}
	h := start(t, f)
	f.await(t, func() bool { return f.reads > 0 })

	// What it carried before FlowTrace looked is not counted.
	if got := h.total(t); got.Bytes() != 0 {
		t.Fatalf("booked %+v before anything moved", got)
	}
	f.set(t, func() { f.up, f.dn, f.conns = 1100, 5300, []kernel.Conn{conn("a", 1000, 4300)} })
	if got := h.total(t); got.Upload != 100 || got.Download != 300 {
		t.Fatalf("booked %+v, want 100 up 300 down", got)
	}

	// The kernel goes away, and comes back having carried a little.
	f.mu.Lock()
	f.down = true
	f.mu.Unlock()
	waitStatus(t, h.c, func(s Status) bool { return !s.Connected })
	f.mu.Lock()
	f.down, f.up, f.dn, f.conns = false, 40, 60, []kernel.Conn{conn("b", 40, 60)}
	f.mu.Unlock()
	waitStatus(t, h.c, func(s Status) bool { return s.Connected && s.Open == 1 })
	if got := h.total(t); got.Upload != 140 || got.Download != 360 {
		t.Fatalf("booked %+v after the restart, want 140 up 360 down", got)
	}
}

// A kernel that starts while FlowTrace waits for it is counted from its
// first byte.
func TestKernelThatStartsLaterIsCountedInFull(t *testing.T) {
	h := start(t)
	time.Sleep(10 * time.Millisecond) // the first look finds nothing
	f := &fake{key: "late", up: 70, dn: 80, conns: []kernel.Conn{conn("a", 70, 80)}}
	h.mu.Lock()
	h.local["late"] = f
	h.mu.Unlock()
	h.c.rescan <- struct{}{}
	f.await(t, func() bool { return f.reads > 0 })
	if got := h.total(t); got.Upload != 70 || got.Download != 80 {
		t.Fatalf("booked %+v, want 70 up 80 down", got)
	}
}

func TestProcessTrackingSetsTheModeAndPutsItBack(t *testing.T) {
	f := &fake{key: "k", mode: "strict"}
	h := start(t, f)
	f.await(t, func() bool { return f.reads > 0 })
	if f.mode != "strict" || len(f.modeSets) != 0 {
		t.Fatalf("mode touched without being asked: %q %q", f.mode, f.modeSets)
	}

	h.c.SetProcessTracking(true)
	f.await(t, func() bool { return f.mode == "always" })

	// The kernel reloads its profile, which sets the mode back.
	f.mu.Lock()
	f.mode = "strict"
	f.mu.Unlock()
	f.await(t, func() bool { return f.mode == "always" })

	h.c.SetProcessTracking(false)
	f.await(t, func() bool { return f.mode == "strict" })
	if h.c.ProcessTracking() {
		t.Error("still on")
	}
}

func TestQuittingPutsTheModeBack(t *testing.T) {
	f := &fake{key: "k", mode: "off"}
	h := start(t, f)
	h.c.SetProcessTracking(true)
	f.await(t, func() bool { return f.mode == "always" })
	h.stop()
	if f.mode != "off" {
		t.Errorf("mode left at %q, want off", f.mode)
	}
}

// plain is a kernel that says which it is and cannot be told to look
// processes up, as sing-box: of the fake's methods, it has a source's
// alone.
type plain struct {
	f      *fake
	kernel string
}

func (p plain) Key() string                                           { return p.f.key }
func (p plain) Name() string                                          { return p.f.key }
func (p plain) Kernel() string                                        { return p.kernel }
func (p plain) Close()                                                {}
func (p plain) Version(ctx context.Context) (string, error)           { return p.f.Version(ctx) }
func (p plain) Outbounds(context.Context) ([]string, []string, error) { return nil, nil, nil }
func (p plain) Snapshot(ctx context.Context) (*kernel.Snapshot, error) {
	return p.f.Snapshot(ctx)
}

// openStore is a harness with a store and no collector yet.
func openStore(t *testing.T) *harness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &harness{st: st}
}

// A kernel that cannot be told to look processes up is read as any other,
// and counting by process leaves it alone.
func TestSourceThatCannotFindProcesses(t *testing.T) {
	f := &fake{key: "singbox:127.0.0.1:9090", mode: "strict", up: 10, dn: 20, conns: []kernel.Conn{conn("a", 10, 20)}}
	var src kernel.Source = plain{f, KernelSingBox}
	if _, ok := src.(kernel.ProcessFinder); ok {
		t.Fatal("the source of this test can look processes up")
	}
	h := openStore(t)
	h.run(t, Options{
		Local: func() []string { return []string{"it"} },
		Open:  func(string) kernel.Source { return src },
	})
	f.await(t, func() bool { return f.reads > 0 })

	h.c.SetProcessTracking(true)
	f.set(t, func() { f.up, f.dn, f.conns = 110, 320, []kernel.Conn{conn("a", 110, 320)} })
	f.set(t, func() {}) // and once more, after the collector looked at the mode
	if got := h.total(t); got.Upload != 100 || got.Download != 300 {
		t.Errorf("booked %+v, want 100 up 300 down", got)
	}
	if !h.c.ProcessTracking() {
		t.Error("counting by process did not stay on")
	}
	st := h.c.Status()
	if len(st) != 1 || st[0].Kernel != KernelSingBox || st[0].ProcessMode != "" || !st[0].Connected || !st[0].Local || st[0].Version != "v-test" {
		t.Errorf("status %+v", st)
	}
	h.c.SetProcessTracking(false)
	h.stop()
	if f.mode != "strict" || len(f.modeSets) != 0 {
		t.Errorf("mode touched: %q %q", f.mode, f.modeSets)
	}
	h.c.mu.Lock()
	restore := h.c.set.Restore
	h.c.mu.Unlock()
	if len(restore) != 0 {
		t.Errorf("a mode to put back: %v", restore)
	}
}

// controller is a kernel's API over HTTP, answering as the kernel does.
func controller(t *testing.T, version, secret string) (addr string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if secret != "" && r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/version":
			fmt.Fprintf(w, `{"meta":true,"version":%q}`, version)
		case "/connections":
			io.WriteString(w, `{"downloadTotal":0,"uploadTotal":0,"connections":[]}`)
		case "/proxies":
			io.WriteString(w, `{"proxies":{"direct":{"type":"Direct"}}}`)
		case "/configs":
			if r.Method != http.MethodGet {
				http.Error(w, `{"message":"Body invalid"}`, http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"mode":"rule","find-process-mode":"strict"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

// Controllers added by hand are read as the kernels they are said to be,
// and say so.
func TestManualSourcesOfBothKernels(t *testing.T) {
	mihomoAt := controller(t, "v1.19.34", "")
	singboxAt := controller(t, "sing-box 1.14.8", "s3cret")
	h := openStore(t)
	// Dial and Open are the collector's own.
	h.run(t, Options{Local: func() []string { return nil }})
	h.c.SetManual([]Manual{
		{Addr: mihomoAt},
		{Kernel: KernelSingBox, Addr: singboxAt, Secret: "s3cret"},
		// A sing-box read as a mihomo, and a mihomo read as a sing-box.
		{Kernel: KernelMihomo, Addr: singboxAt, Secret: "s3cret"},
		{Kernel: KernelSingBox, Addr: mihomoAt},
	})
	want := map[string]Status{
		"tcp:" + mihomoAt:      {Kernel: KernelMihomo, Version: "v1.19.34", Connected: true, ProcessMode: "strict"},
		"singbox:" + singboxAt: {Kernel: KernelSingBox, Version: "v1.14.8", Connected: true},
		"tcp:" + singboxAt:     {Kernel: KernelMihomo, Err: "controller is sing-box (sing-box 1.14.8), not mihomo"},
		"singbox:" + mihomoAt:  {Kernel: KernelSingBox, Err: `not a sing-box controller (version "v1.19.34")`},
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := map[string]Status{}
		for _, s := range h.c.Status() {
			if s.Local || s.Name != s.Key[strings.Index(s.Key, ":")+1:] {
				t.Fatalf("status %+v", s)
			}
			got[s.Key] = Status{Kernel: s.Kernel, Version: s.Version, Connected: s.Connected, Err: s.Err, ProcessMode: s.ProcessMode}
		}
		if reflect.DeepEqual(got, want) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("statuses\n %+v\nwant\n %+v", got, want)
		}
		time.Sleep(time.Millisecond)
	}
	// The two kernels at one address have one name: they are listed in
	// one order every time, by their keys.
	for range 50 {
		st := h.c.Status()
		for i := 1; i < len(st); i++ {
			if a, b := st[i-1], st[i]; a.Name > b.Name || (a.Name == b.Name && a.Key >= b.Key) {
				t.Fatalf("%s listed before %s", a.Key, b.Key)
			}
		}
	}
}

func TestDialManualAndManualKey(t *testing.T) {
	for _, tc := range []struct {
		m           Manual
		key, kernel string
		finder      bool
	}{
		{Manual{Addr: "192.168.1.1:9090", Secret: "s"}, "tcp:192.168.1.1:9090", KernelMihomo, true},
		{Manual{Kernel: KernelMihomo, Addr: " http://192.168.1.1:9090/ "}, "tcp:192.168.1.1:9090", KernelMihomo, true},
		{Manual{Kernel: "clash", Addr: "router.lan:9090"}, "tcp:router.lan:9090", KernelMihomo, true},
		{Manual{Kernel: KernelSingBox, Addr: "192.168.1.1:9090", Secret: "s"}, "singbox:192.168.1.1:9090", KernelSingBox, false},
		{Manual{Kernel: KernelSingBox, Addr: "https://router.lan:9090/"}, "singbox:router.lan:9090", KernelSingBox, false},
		// A v2ray or an Xray, added as either, is one source: which of the
		// two it is shows once it answers, and it is a v2ray until then. Its
		// API takes no secret.
		{Manual{Kernel: KernelV2Ray, Addr: "127.0.0.1:10085"}, "v2ray:127.0.0.1:10085", KernelV2Ray, false},
		{Manual{Kernel: KernelXray, Addr: " grpc://127.0.0.1:10085/ ", Secret: "unused"}, "v2ray:127.0.0.1:10085", KernelV2Ray, false},
		{Manual{Kernel: KernelV2Ray, Addr: "http://router.lan:10085"}, "v2ray:router.lan:10085", KernelV2Ray, false},
	} {
		src := DialManual(tc.m)
		_, finder := src.(kernel.ProcessFinder)
		if src.Key() != tc.key || kernelOf(src) != tc.kernel || finder != tc.finder {
			t.Errorf("DialManual(%+v): key %q, kernel %q, finds processes %v", tc.m, src.Key(), kernelOf(src), finder)
		}
		src.Close()
		if got := ManualKey(tc.m); got != tc.key {
			t.Errorf("ManualKey(%+v) = %q, want %q", tc.m, got, tc.key)
		}
	}
	// The two kernels at one address are two sources.
	at := Manual{Addr: "127.0.0.1:9090"}
	if ManualKey(at) == ManualKey(Manual{Kernel: KernelSingBox, Addr: at.Addr}) {
		t.Error("a mihomo and a sing-box at one address have one key")
	}
	v2 := ManualKey(Manual{Kernel: KernelV2Ray, Addr: at.Addr})
	if v2 == ManualKey(at) || v2 == ManualKey(Manual{Kernel: KernelSingBox, Addr: at.Addr}) {
		t.Error("a v2ray and another kernel at one address have one key")
	}
	if v2 != ManualKey(Manual{Kernel: KernelXray, Addr: at.Addr}) {
		t.Error("a v2ray and an Xray at one address are two sources")
	}
}

func TestOpenLocal(t *testing.T) {
	if runtime.GOOS != "windows" {
		if src := OpenLocal(`sing-box:pipe:sing-box`); src != nil {
			t.Errorf("a local controller where none is searched for: %v", src)
		}
		return
	}
	for id, want := range map[string][3]string{
		`mihomo:Sparkle\mihomo`:          {`pipe:Sparkle\mihomo`, "Sparkle", KernelMihomo},
		`Sparkle\mihomo`:                 {`pipe:Sparkle\mihomo`, "Sparkle", KernelMihomo},
		`verge-mihomo`:                   {`pipe:verge-mihomo`, "verge-mihomo", KernelMihomo},
		`sing-box:pipe:Hiddify\sing-box`: {`pipe:Hiddify\sing-box`, "Hiddify", KernelSingBox},
		`sing-box:tcp:127.0.0.1:9090`:    {"singbox:127.0.0.1:9090", "127.0.0.1:9090", KernelSingBox},
		`v2ray:tcp:127.0.0.1:10085`:      {"v2ray:127.0.0.1:10085", "127.0.0.1:10085", KernelV2Ray},
	} {
		src := OpenLocal(id)
		if got := [3]string{src.Key(), src.Name(), kernelOf(src)}; got != want {
			t.Errorf("OpenLocal(%q): %q, want %q", id, got, want)
		}
		src.Close()
	}
}

// What the kernels' packages find is listed for OpenLocal, a pipe both
// take for theirs once, as sing-box's.
func TestListLocal(t *testing.T) {
	got := listLocal(
		[]string{`Sparkle\mihomo`, "clash-sing-box", "verge-mihomo"},
		[]string{`pipe:Hiddify\sing-box`, "pipe:clash-sing-box", "tcp:127.0.0.1:9090"},
		[]string{"tcp:127.0.0.1:10085", "tcp:127.0.0.1:9090"})
	want := []string{`mihomo:Sparkle\mihomo`, "mihomo:verge-mihomo",
		`sing-box:pipe:Hiddify\sing-box`, "sing-box:pipe:clash-sing-box", "sing-box:tcp:127.0.0.1:9090",
		"v2ray:tcp:127.0.0.1:10085", "v2ray:tcp:127.0.0.1:9090"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("listed %q, want %q", got, want)
	}
	if got := listLocal(nil, nil, nil); len(got) != 0 {
		t.Errorf("listed %q of nothing", got)
	}
}

// The program the system proxy points to is asked what it is when it is
// named after no kernel, and as the kernel it is named after otherwise.
func TestProcessKernel(t *testing.T) {
	for exe, want := range map[string]string{
		"mihomo.exe": KernelMihomo, "verge-mihomo.exe": KernelMihomo, "clash-meta.exe": KernelMihomo, "Clash.exe": KernelMihomo,
		"sing-box.exe": KernelSingBox, "SingBox-windows-amd64.exe": KernelSingBox, "clash-sing-box.exe": KernelSingBox,
		"v2ray.exe": KernelV2Ray, "xray.exe": KernelV2Ray, "wxray.exe": KernelV2Ray, "Xray-windows-64.exe": KernelV2Ray,
		"my-proxy.exe": "", "naive.exe": "", "": "",
	} {
		if got := processKernel(exe); got != want {
			t.Errorf("processKernel(%q) = %q, want %q", exe, got, want)
		}
	}
}

// counting is a kernel that counts by outbound, as a v2ray or an Xray: of
// the fake's methods it has a source's alone, its snapshots are of
// counters, and it knows which of the two kernels it is once it answered.
type counting struct {
	f *fake

	mu     sync.Mutex
	kernel string
}

func (p *counting) Key() string                                           { return p.f.key }
func (p *counting) Name() string                                          { return p.f.key }
func (p *counting) Close()                                                {}
func (p *counting) Outbounds(context.Context) ([]string, []string, error) { return nil, nil, nil }

func (p *counting) Kernel() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.kernel
}

func (p *counting) Version(ctx context.Context) (string, error) {
	if _, err := p.f.Version(ctx); err != nil {
		return "", err
	}
	p.mu.Lock()
	p.kernel = KernelXray
	p.mu.Unlock()
	return "gRPC", nil
}

func (p *counting) Snapshot(ctx context.Context) (*kernel.Snapshot, error) {
	s, err := p.f.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	s.Aggregate = true
	return s, nil
}

// A kernel that counts by outbound is booked by what its counters grow
// by, to its outbounds; it has no connections, open or idle; and it is the
// kernel it turns out to be.
func TestKernelThatCountsByOutbound(t *testing.T) {
	counter := func(tag string, up, down int64) kernel.Conn {
		return kernel.Conn{ID: "outbound:" + tag, Node: tag, Upload: up, Download: down}
	}
	f := &fake{key: "v2ray:127.0.0.1:10085", down: true, up: 1013, dn: 5024,
		conns: []kernel.Conn{counter("proxy", 1000, 5000), counter("freedom", 10, 20), counter("idle", 3, 4)}}
	src := &counting{f: f, kernel: KernelV2Ray}
	h := openStore(t)
	h.run(t, Options{
		Local: func() []string { return nil },
		Dial:  func(Manual) kernel.Source { return src },
	})
	h.c.SetManual([]Manual{{Kernel: KernelV2Ray, Addr: "127.0.0.1:10085"}})

	// Before it has answered, it is the kernel it was added as.
	waitStatus(t, h.c, func(s Status) bool { return s.Kernel == KernelV2Ray && !s.Connected && s.Err != "" })
	f.mu.Lock()
	f.down = false
	f.mu.Unlock()
	f.await(t, func() bool { return f.reads > 0 })
	waitStatus(t, h.c, func(s Status) bool {
		return s.Connected && s.Kernel == KernelXray && s.Version == "gRPC" && s.Aggregate && s.Open == 0
	})

	f.set(t, func() {
		f.up, f.dn = 1113, 5364
		f.conns = []kernel.Conn{counter("proxy", 1100, 5300), counter("freedom", 10, 60), counter("idle", 3, 4)}
	})
	f.set(t, func() {}) // and once more: the read before this one is booked
	// The kernel started while FlowTrace waited for it: all it has counted
	// is booked.
	if got := h.total(t); got.Upload != 1113 || got.Download != 5364 || got.Conns != 0 {
		t.Errorf("booked %+v, want 1113 up 5364 down and no connections", got)
	}
	for node, want := range map[string]store.Totals{
		"proxy":   {Proxy: store.Amount{Upload: 1100, Download: 5300}},
		"freedom": {Direct: store.Amount{Upload: 10, Download: 60}},
		"idle":    {Proxy: store.Amount{Upload: 3, Download: 4}},
	} {
		got, err := h.st.Totals(store.Filter{Where: map[store.Dim]string{store.DimNode: node}})
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("the outbound %s booked %+v, want %+v", node, got, want)
		}
	}

	st := h.c.Status()
	if len(st) != 1 || !st[0].Aggregate || st[0].Open != 0 || st[0].Kernel != KernelXray || st[0].ProcessMode != "" {
		t.Errorf("status %+v", st)
	}
	// What moves now is its outbounds that carry something: none of them
	// is a connection open, and the counter that stands still is no
	// connection that idles.
	flows := h.c.Flows(time.Now())
	nodes := map[string]bool{}
	for _, fl := range flows {
		nodes[fl.Node] = true
		if fl.Open != 0 || fl.Up+fl.Down <= 0 || fl.Host != "" {
			t.Errorf("flow %+v", fl)
		}
	}
	if !nodes["proxy"] || !nodes["freedom"] || len(flows) != 3 {
		// The three that were booked when the kernel started; "idle" among
		// them, for what it had counted then.
		t.Errorf("flows %+v", flows)
	}

	// The same counters of a kernel that lists connections would idle.
	h.c.mu.Lock()
	for _, w := range h.c.workers {
		w.status.Aggregate = false
	}
	h.c.mu.Unlock()
	open := 0
	for _, fl := range h.c.Flows(time.Now()) {
		open += fl.Open
	}
	if open != 3 {
		t.Errorf("%d connections open among the flows of a kernel that lists them, want 3", open)
	}
}

// What the collector knows of the system proxy is what it was told when it
// last looked for sources.
func TestProxy(t *testing.T) {
	var mu sync.Mutex
	state := sysproxy.State{Mode: sysproxy.ModeSystemProxy, ProxyEnabled: true, ProxyServer: "127.0.0.1:7890",
		Loopback: true, Port: 7890, OwnerPID: 4242, OwnerProcess: "mihomo.exe"}
	h := openStore(t)
	h.run(t, Options{
		Local: func() []string { return nil },
		Proxy: func() sysproxy.State {
			mu.Lock()
			defer mu.Unlock()
			return state
		},
	})
	await := func(want sysproxy.State) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !reflect.DeepEqual(h.c.Proxy(), want) {
			if time.Now().After(deadline) {
				t.Fatalf("proxy %+v, want %+v", h.c.Proxy(), want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	await(state)

	tun := sysproxy.State{Mode: sysproxy.ModeTUN, TUNs: []string{"mihomo"}}
	mu.Lock()
	state = tun
	mu.Unlock()
	h.c.rescan <- struct{}{}
	await(tun)
	// What it hands out is the caller's to change.
	h.c.Proxy().TUNs[0] = "changed"
	if got := h.c.Proxy(); !reflect.DeepEqual(got, tun) {
		t.Errorf("proxy %+v after a caller changed what it got", got)
	}

	// A collector that is told nothing reads the system itself.
	c, err := New(Options{Store: h.st, Local: func() []string { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if c.opt.Proxy == nil {
		t.Fatal("no way to read the system proxy")
	}
	if got := c.Proxy(); !reflect.DeepEqual(got, sysproxy.State{}) {
		t.Errorf("proxy %+v before the collector looked", got)
	}
}

// The kernel of a controller added by hand is kept with it, and one kept
// before there was a choice is a mihomo.
func TestManualKernelIsKept(t *testing.T) {
	h := openStore(t)
	none := Options{Store: h.st, Local: func() []string { return nil }}
	if err := h.st.SetSetting(settingsKey, `{"manual":[{"addr":"192.168.1.1:9090","secret":"old"}],"process":true}`); err != nil {
		t.Fatal(err)
	}
	c, err := New(none)
	if err != nil {
		t.Fatal(err)
	}
	old := c.Manual()
	if len(old) != 1 || old[0] != (Manual{Addr: "192.168.1.1:9090", Secret: "old"}) || ManualKey(old[0]) != "tcp:192.168.1.1:9090" || !c.ProcessTracking() {
		t.Fatalf("what was kept before: %+v", old)
	}

	added := Manual{Kernel: KernelSingBox, Addr: "192.168.1.2:9090", Secret: "new"}
	c.SetManual(append(old, added))
	raw, err := h.st.Setting(settingsKey)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"manual":[{"addr":"192.168.1.1:9090","secret":"old"},{"kernel":"sing-box","addr":"192.168.1.2:9090","secret":"new"}],"process":true}`; raw != want {
		t.Errorf("kept as\n %s\nwant\n %s", raw, want)
	}
	again, err := New(none)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Manual(); !reflect.DeepEqual(got, []Manual{old[0], added}) || ManualKey(got[1]) != "singbox:192.168.1.2:9090" {
		t.Errorf("read back as %+v", got)
	}

	// A v2ray's API is kept as one, without a secret.
	grpc := Manual{Kernel: KernelV2Ray, Addr: "127.0.0.1:10085"}
	again.SetManual([]Manual{grpc})
	if raw, err = h.st.Setting(settingsKey); err != nil {
		t.Fatal(err)
	}
	if want := `{"manual":[{"kernel":"v2ray","addr":"127.0.0.1:10085"}],"process":true}`; raw != want {
		t.Errorf("kept as\n %s\nwant\n %s", raw, want)
	}
	third, err := New(none)
	if err != nil {
		t.Fatal(err)
	}
	if got := third.Manual(); !reflect.DeepEqual(got, []Manual{grpc}) || ManualKey(got[0]) != "v2ray:127.0.0.1:10085" {
		t.Errorf("read back as %+v", got)
	}
}

// A controller found here that is also added by hand, or listed twice, is
// one source: found here while it is, and added by hand when it no longer
// is.
func TestSameKeyIsOneSource(t *testing.T) {
	f := &fake{key: "singbox:127.0.0.1:9090"}
	var mu sync.Mutex
	found := []string{"a", "b"}
	h := openStore(t)
	h.run(t, Options{
		Local: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return found
		},
		Open: func(string) kernel.Source { return plain{f, KernelSingBox} },
		Dial: func(Manual) kernel.Source { return plain{f, KernelSingBox} },
	})
	h.c.SetManual([]Manual{{Kernel: KernelSingBox, Addr: "127.0.0.1:9090"}, {Kernel: KernelSingBox, Addr: "http://127.0.0.1:9090"}})
	f.await(t, func() bool { return f.reads > 0 })
	one := func(local bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			st := h.c.Status()
			h.c.mu.Lock()
			workers := len(h.c.workers)
			h.c.mu.Unlock()
			if workers == 1 && len(st) == 1 && st[0].Local == local && st[0].Connected {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d workers, status %+v; want one source, found here: %v", workers, st, local)
			}
			time.Sleep(time.Millisecond)
		}
	}
	one(true)

	mu.Lock()
	found = nil
	mu.Unlock()
	h.c.rescan <- struct{}{}
	one(false)

	// Taken off the list, it is gone.
	h.c.SetManual(nil)
	deadline := time.Now().Add(5 * time.Second)
	for len(h.c.Status()) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("still there: %+v", h.c.Status())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestLocalToManualReplacesSource(t *testing.T) {
	// A controller discovered without a secret later gains one: local
	// discovery stops listing it, and adding a manual entry with the
	// secret must switch the worker to the new client.
	const key = "singbox:127.0.0.1:9090"
	localSrc := &fake{key: key}
	manualSrc := &fake{key: key}
	var mu sync.Mutex
	found := []string{"sing-box:tcp:127.0.0.1:9090"}

	h := openStore(t)
	h.run(t, Options{
		Local: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return found
		},
		Open: func(string) kernel.Source { return plain{localSrc, KernelSingBox} },
		Dial: func(Manual) kernel.Source { return plain{manualSrc, KernelSingBox} },
	})
	localSrc.await(t, func() bool { return localSrc.reads > 0 })

	// Simulate controller gaining a secret: local discovery drops it and
	// the old secret-less client fails.
	localSrc.mu.Lock()
	localSrc.down = true
	localSrc.mu.Unlock()
	mu.Lock()
	found = nil
	mu.Unlock()
	h.c.SetManual([]Manual{{Kernel: KernelSingBox, Addr: "127.0.0.1:9090", Secret: "new-secret"}})

	manualSrc.await(t, func() bool { return manualSrc.reads > 0 })
	waitStatus(t, h.c, func(s Status) bool { return s.Key == key && !s.Local && s.Connected })
}

func waitStatus(t *testing.T, c *Collector, ok func(Status) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range c.Status() {
			if ok(s) {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("status never got there: %+v", c.Status())
}
