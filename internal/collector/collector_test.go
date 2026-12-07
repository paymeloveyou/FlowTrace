package collector

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"flowtrace/internal/kernel"
	"flowtrace/internal/store"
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
	h := &harness{st: st, local: map[string]*fake{}, done: make(chan struct{})}
	for _, f := range local {
		h.local[f.key] = f
	}
	h.c, err = New(Options{
		Store:    st,
		Interval: 2 * time.Millisecond,
		Flush:    time.Hour,
		Logf:     t.Logf,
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
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() { h.c.Run(ctx); close(h.done) }()
	t.Cleanup(h.stop)
	return h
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
