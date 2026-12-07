// Flowtrace-collect runs the collector without the interface, for checking
// it against a running kernel:
//
//	go run ./cmd/flowtrace-collect -db test.db -for 3m
//
// It reads the kernels found on this computer, or with -addr the one at an
// address, of the kind -kernel says, with the secret -secret:
//
//	go run ./cmd/flowtrace-collect -kernel sing-box -addr 127.0.0.1:29091 -secret s -for 3m
//	go run ./cmd/flowtrace-collect -kernel xray -addr 127.0.0.1:10085 -for 3m
//
// A v2ray and an Xray are read through the gRPC API of either, which takes
// no secret. It says first how this computer sends its traffic to a proxy:
// through the system proxy, a virtual adapter, both or neither.
//
// It prints each source's state as it goes and, at the end, what the store
// holds beside what the kernel's own totals grew by between the first and
// the last snapshot the collector took: the two must be equal.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"flowtrace/internal/collector"
	"flowtrace/internal/kernel"
	"flowtrace/internal/store"
	"flowtrace/internal/sysproxy"
	"flowtrace/internal/tally"
)

// audited is a source that remembers the totals of the first and the last
// snapshot taken from it.
type audited struct {
	kernel.Source
	mu          sync.Mutex
	n           int
	first, last kernel.Snapshot
	restarted   bool
}

func (a *audited) Snapshot(ctx context.Context) (*kernel.Snapshot, error) {
	s, err := a.Source.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	totals := kernel.Snapshot{UploadTotal: s.UploadTotal, DownloadTotal: s.DownloadTotal}
	if a.n == 0 {
		a.first = totals
	} else if s.UploadTotal < a.last.UploadTotal || s.DownloadTotal < a.last.DownloadTotal {
		a.restarted = true
	}
	a.last = totals
	a.n++
	return s, nil
}

// Kernel passes on what the source says it is.
func (a *audited) Kernel() string {
	if nk, ok := a.Source.(kernel.NamedKernel); ok {
		return nk.Kernel()
	}
	return ""
}

// ProcessMode and SetProcessMode pass on to the source, so that wrapping it
// does not hide from the collector that it can look up processes. A source
// that cannot, as sing-box, answers with an error, which the collector
// takes for a kernel that has no mode.
func (a *audited) ProcessMode(ctx context.Context) (string, error) {
	pf, ok := a.Source.(kernel.ProcessFinder)
	if !ok {
		return "", fmt.Errorf("%s cannot look up processes", a.Key())
	}
	return pf.ProcessMode(ctx)
}

func (a *audited) SetProcessMode(ctx context.Context, mode string) error {
	pf, ok := a.Source.(kernel.ProcessFinder)
	if !ok {
		return fmt.Errorf("%s cannot look up processes", a.Key())
	}
	return pf.SetProcessMode(ctx, mode)
}

// Subscriptions passes on to the source as well: a kernel whose proxy
// providers report quotas, as mihomo, still does behind the wrapper.
func (a *audited) Subscriptions(ctx context.Context) ([]kernel.SubscriptionInfo, error) {
	sr, ok := a.Source.(kernel.SubscriptionReader)
	if !ok {
		return nil, fmt.Errorf("%s reports no subscriptions", a.Key())
	}
	return sr.Subscriptions(ctx)
}

func main() {
	db := flag.String("db", "flowtrace-test.db", "database file")
	dur := flag.Duration("for", 0, "how long to run; until interrupted when zero")
	interval := flag.Duration("interval", 0, "time between snapshots; the collector's own when zero")
	quiet := flag.Bool("quiet", false, "print the result alone")
	process := flag.Bool("process", false, "count by process while it runs")
	addr := flag.String("addr", "", "read the controller at this address alone, instead of those found here")
	secret := flag.String("secret", "", "the secret of the controller at -addr")
	kind := flag.String("kernel", collector.KernelMihomo, "the kernel at -addr: mihomo, sing-box, v2ray or xray")
	flag.Parse()
	kinds := []string{collector.KernelMihomo, collector.KernelSingBox, collector.KernelV2Ray, collector.KernelXray}
	if !slices.Contains(kinds, *kind) {
		log.Fatalf("-kernel %s: want one of %s", *kind, strings.Join(kinds, ", "))
	}

	st, err := store.Open(*db)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	var mu sync.Mutex
	sources := map[string]*audited{}
	logf := log.Printf
	if *quiet {
		logf = func(string, ...any) {}
	}
	proxy := sysproxy.Detect()
	logf("proxy mode %s: %s", proxy.Mode, proxy.Summary())
	local := collector.DiscoverLocal
	open := collector.OpenLocal
	if *addr != "" {
		// The controller at the address is the one source. It is not added
		// by hand, which would keep its secret in the database.
		m := collector.Manual{Kernel: *kind, Addr: *addr, Secret: *secret}
		local = func() []string { return []string{*addr} }
		open = func(string) kernel.Source { return collector.DialManual(m) }
	}
	c, err := collector.New(collector.Options{
		Store: st, Interval: *interval, Logf: logf,
		Local: local,
		Open: func(name string) kernel.Source {
			src := open(name)
			if src == nil {
				return nil
			}
			mu.Lock()
			defer mu.Unlock()
			if a := sources[src.Key()]; a != nil {
				src.Close()
				return a
			}
			a := &audited{Source: src}
			sources[src.Key()] = a
			return a
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	c.SetProcessTracking(*process)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *dur > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *dur)
		defer cancel()
	}
	started := time.Now()

	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
loop:
	for {
		select {
		case <-done:
			break loop
		case <-tick.C:
			for _, s := range c.Status() {
				logf("%-24s %s connected=%v open=%d aggregate=%v up=%.0f B/s down=%.0f B/s mode=%s %s",
					s.Name, s.Kernel, s.Connected, s.Open, s.Aggregate, s.UpRate, s.DownRate, s.ProcessMode, s.Err)
			}
			// A controller of the system proxy's program that wants a secret,
			// which the search for sources could not open.
			if p := c.Proxy(); p.AuthAddr != "" {
				logf("controller with a secret at %s (%s): add it with -addr %s -kernel %s -secret ...",
					p.AuthAddr, p.AuthKernel, p.AuthAddr, p.AuthKernel)
			}
			for _, sub := range c.Subscriptions() {
				logf("subscription %q: used %d of %d bytes, expires %d", sub.Provider, sub.Upload+sub.Download, sub.Total, sub.Expire)
			}
		}
	}

	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	fmt.Printf("\nran %s, interval %s; Go heap in use %.1f MB, from the system %.1f MB, %d collections\n",
		time.Since(started).Round(time.Second), *interval, float64(m.HeapInuse)/1e6, float64(m.Sys)/1e6, m.NumGC)
	for key, a := range sources {
		if a.n == 0 {
			continue
		}
		from := started.Truncate(time.Hour)
		t, err := st.Totals(store.Filter{From: from, Where: map[store.Dim]string{store.DimSource: key}})
		if err != nil {
			log.Fatal(err)
		}
		all := t.All()
		up, down := a.last.UploadTotal-a.first.UploadTotal, a.last.DownloadTotal-a.first.DownloadTotal
		fmt.Printf("%s: %d snapshots, kernel restarted: %v\n", key, a.n, a.restarted)
		fmt.Printf("  kernel carried   up %12d  down %12d\n", up, down)
		fmt.Printf("  store holds      up %12d  down %12d\n", all.Upload, all.Download)
		fmt.Printf("  difference       up %12d  down %12d\n", all.Upload-up, all.Download-down)
		fmt.Printf("  proxy %d  direct %d  reject %d  unattributed %d (%.2f%%)\n",
			t.Proxy.Bytes(), t.Direct.Bytes(), t.Reject.Bytes(), t.Unattributed.Bytes(),
			100*float64(t.Unattributed.Bytes())/float64(max(1, all.Bytes())))
		if mode, err := a.ProcessMode(context.Background()); err == nil {
			fmt.Printf("  find-process-mode after the run: %s\n", mode)
		}
		if *quiet {
			continue
		}
		for _, dim := range []struct {
			name string
			d    store.Dim
		}{{"groups", store.DimGroup}, {"domains", store.DimDomain}, {"nodes", store.DimNode}, {"rules", store.DimRule}, {"processes", store.DimProcess}} {
			rows, _ := st.Top(store.Filter{From: from, Kinds: []tally.Kind{tally.Proxy, tally.Direct, tally.Reject}}, dim.d, 5)
			fmt.Printf("  top %s:", dim.name)
			for _, r := range rows {
				fmt.Printf("  %q %d", r.Name, r.Bytes())
			}
			fmt.Println()
		}
	}
}
