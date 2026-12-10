// Package collector reads every kernel it finds, every couple of seconds,
// and keeps what they carried in the store. It runs on its own goroutines
// and knows nothing of the interface, which asks it for its Status and
// reads the store.
package collector

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"flowtrace/internal/kernel"
	"flowtrace/internal/mihomo"
	"flowtrace/internal/singbox"
	"flowtrace/internal/store"
	"flowtrace/internal/sysproxy"
	"flowtrace/internal/tally"
	"flowtrace/internal/v2ray"
)

// The kernels FlowTrace reads, as their sources name themselves
// (kernel.NamedKernel) and as a Manual names its own.
const (
	KernelMihomo  = "mihomo"
	KernelSingBox = "sing-box"
	// A v2ray and an Xray speak one protocol, and are added as either: the
	// source says which of the two it is once the kernel has answered.
	KernelV2Ray = "v2ray"
	KernelXray  = "xray"
)

// Manual is a controller the user added by its address, for a kernel that
// listens on a port: another client, a router, another computer.
type Manual struct {
	// Kernel is KernelSingBox for a sing-box, and KernelV2Ray or KernelXray
	// for the gRPC API of either, which takes no secret. It is mihomo
	// otherwise: a controller added before FlowTrace read any other names
	// none.
	Kernel string `json:"kernel,omitempty"`
	Addr   string `json:"addr"`
	Secret string `json:"secret,omitempty"`
}

// Status is how a source is doing.
type Status struct {
	Key, Name string
	Kernel    string // KernelMihomo, KernelSingBox, KernelV2Ray or KernelXray; none when the source names none
	Local     bool   // found on this computer, not added by hand
	Version   string // of the kernel, once it answered
	Connected bool
	Err       string // why not, when it is not
	Open      int    // connections open
	// Aggregate is whether the kernel counts by outbound instead of listing
	// its connections, as v2ray and Xray: it has no connections to count.
	Aggregate bool
	// UpRate and DownRate are bytes a second, over the last interval.
	UpRate, DownRate float64
	ProcessMode      string // the kernel's find-process-mode, when it has one
}

// Options sets a collector up.
type Options struct {
	Store    *store.Store
	Interval time.Duration // between snapshots; half a second when zero
	Flush    time.Duration // between writes to the store; a minute when zero
	Logf     func(format string, args ...any)
	// Local lists the local controllers, and Open opens one of them. They
	// are DiscoverLocal and OpenLocal when neither is set. With Open alone,
	// Local lists mihomo's pipes by their names, as it always did.
	Local func() []string
	Open  func(name string) kernel.Source
	// Dial opens a controller added by hand: DialManual when not set.
	Dial func(m Manual) kernel.Source
	// Proxy reads how this computer sends its traffic to a proxy:
	// sysproxy.Detect when not set.
	Proxy func() sysproxy.State
	// Listeners lists the loopback addresses a process listens on, each as
	// 127.0.0.1:port: sysproxy.ProcessListeners when not set.
	Listeners func(pid uint32) []string
	// ClientSubs lists what the clients on this computer last heard of the
	// plans of their subscriptions, from the files they keep
	// (quota.DiscoverClientSubs). It is asked now and then, as the clients
	// write their files anew. No file is read when it is not set.
	ClientSubs func() []kernel.SubscriptionInfo
	// AppName names a kernel found on this computer after the application
	// that runs it ("Clash Party"), by its source's key: "" leaves it called
	// as it calls itself. It is LocalAppName when neither Local nor Open is
	// set, and asked once of each kernel, when it is found.
	AppName func(snap *sysproxy.Snapshot, key string) string
}

// DiscoverLocal lists the controllers of every kernel found on this
// computer, each as OpenLocal takes it: the kernel, a colon, and what the
// kernel's package calls the controller.
func DiscoverLocal() []string {
	snap := sysproxy.TakeSnapshot()
	return discoverLocal(snap, sysproxy.DetectFrom(snap))
}

// discoverLocal is DiscoverLocal with what is known of the system proxy,
// in a snapshot of the system's processes and their ports. The kernels are
// found by their names; the program the system proxy points to is asked as
// well when it is named after none of them, as a kernel someone renamed.
func discoverLocal(snap *sysproxy.Snapshot, proxy sysproxy.State) []string {
	singboxes, v2rays := singbox.DiscoverFrom(snap), v2ray.DiscoverFrom(snap)
	if proxy.ProxyEnabled && proxy.OwnerPID != 0 {
		owner := map[uint32]bool{proxy.OwnerPID: true}
		// A program named after a kernel is asked as that kernel alone: the
		// ports of a mihomo are not asked, minute after minute, whether they
		// are a sing-box's or an Xray's.
		is := processKernel(proxy.OwnerProcess)
		if is == "" || is == KernelSingBox {
			singboxes = append(singboxes, singbox.DiscoverPIDsFrom(snap, owner)...)
		}
		if is == "" || is == KernelV2Ray {
			v2rays = append(v2rays, v2ray.DiscoverPIDsFrom(snap, owner)...)
		}
	}
	return listLocal(mihomo.Discover(), singboxes, v2rays)
}

// processKernel is the kernel a program is by its name, and none when it
// is named after no kernel FlowTrace reads.
func processKernel(exe string) string {
	n := strings.ToLower(exe)
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(n, part) {
				return true
			}
		}
		return false
	}
	switch {
	case has("sing-box", "singbox"):
		return KernelSingBox
	case has("mihomo", "clash"):
		return KernelMihomo
	case has("v2ray", "xray"):
		return KernelV2Ray
	}
	return ""
}

// listLocal names what the kernels' packages found for OpenLocal.
func listLocal(pipes, singboxes, v2rays []string) []string {
	var found []string
	theirs := map[string]bool{}
	for _, desc := range singboxes {
		theirs[desc] = true
	}
	for _, pipe := range pipes {
		// A pipe named after both kernels (clash-sing-box) is sing-box's.
		if !theirs["pipe:"+pipe] {
			found = append(found, KernelMihomo+":"+pipe)
		}
	}
	for _, desc := range singboxes {
		found = append(found, KernelSingBox+":"+desc)
	}
	for _, desc := range v2rays {
		found = append(found, KernelV2Ray+":"+desc)
	}
	return found
}

// OpenLocal opens a controller DiscoverLocal listed. A name without a
// kernel is a pipe of mihomo's.
func OpenLocal(id string) kernel.Source {
	if desc, ok := strings.CutPrefix(id, KernelSingBox+":"); ok {
		if c := singbox.NewLocal(desc); c != nil {
			return c
		}
		return nil
	}
	if desc, ok := strings.CutPrefix(id, KernelV2Ray+":"); ok {
		if c := v2ray.NewLocal(desc); c != nil {
			return c
		}
		return nil
	}
	if c := mihomo.NewLocal(strings.TrimPrefix(id, KernelMihomo+":")); c != nil {
		return c
	}
	return nil
}

// LocalAppName is the application that runs the kernel behind a source's
// key, as its file names it: the process serving a pipe (pipe:...), or
// listening at a loopback address (tcp:127.0.0.1:9090, and the like of
// sing-box and v2ray). What names a client gives its pipes and its folders
// says less: Clash Party still serves MihomoParty\mihomo-admin-....
func LocalAppName(snap *sysproxy.Snapshot, key string) string {
	kind, rest, ok := strings.Cut(key, ":")
	if !ok {
		return ""
	}
	if kind == "pipe" {
		return sysproxy.AppName(sysproxy.PipeServer(`\\.\pipe\` + rest))
	}
	host, port, err := net.SplitHostPort(rest)
	if err != nil {
		return ""
	}
	if ip, err := netip.ParseAddr(host); host != "localhost" && (err != nil || !ip.IsLoopback()) {
		return ""
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return ""
	}
	return sysproxy.AppName(snap.PortOwner(uint16(n)))
}

// DialManual opens a controller added by hand, as the kernel it is.
func DialManual(m Manual) kernel.Source {
	switch m.Kernel {
	case KernelSingBox:
		return singbox.NewTCP(m.Addr, m.Secret)
	case KernelV2Ray, KernelXray:
		return v2ray.NewTCP(m.Addr)
	}
	return mihomo.NewTCP(m.Addr, m.Secret)
}

// ManualKey is the key of the source a controller added by hand makes.
func ManualKey(m Manual) string {
	src := DialManual(m)
	defer src.Close()
	return src.Key()
}

// kernelOf is the kernel a source says it is.
func kernelOf(src kernel.Source) string {
	if nk, ok := src.(kernel.NamedKernel); ok {
		return nk.Kernel()
	}
	return ""
}

// settings is what the collector keeps in the store between runs.
type settings struct {
	Manual  []Manual `json:"manual,omitempty"`
	Process bool     `json:"process,omitempty"`
	// Restore is the find-process-mode each kernel had before FlowTrace
	// set it, to put it back.
	Restore map[string]string `json:"restore,omitempty"`
}

const settingsKey = "collector"

// Collector is the running collection.
type Collector struct {
	opt Options
	// The sources are looked for in one snapshot of the system each time,
	// which proxy reads the system proxy from, local lists the local
	// controllers from, given the system proxy as it was just read, and
	// listeners the ports of a process from: what Options sets, or the
	// same in the snapshot.
	proxy     func(*sysproxy.Snapshot) sysproxy.State
	local     func(*sysproxy.Snapshot, sysproxy.State) []string
	listeners func(*sysproxy.Snapshot, uint32) []string

	mu      sync.Mutex
	set     settings
	sys     sysproxy.State // the system proxy, as the last look at the sources found it
	workers map[string]*worker
	ledgers map[string]tally.Ledger
	scanned bool // the local controllers have been listed once
	live    liveRing
	// clientSubs is what Options.ClientSubs last listed.
	clientSubs []kernel.SubscriptionInfo

	// auth is what the ports of the program the system proxy points to
	// answered when asked whether they are an API that wants a secret, and
	// when. It is read and written while the sources are looked at, by Run's
	// goroutine alone.
	auth map[authPort]authAnswer

	rescan chan struct{}
	wg     sync.WaitGroup
}

// worker follows one source. It outlives the goroutine that reads it: a
// kernel that goes away and comes back is the same source, and its tracker
// tells that it restarted.
type worker struct {
	src     kernel.Source
	local   bool
	tracker *tally.Tracker
	status  Status
	cancel  context.CancelFunc // nil while no goroutine reads it
	done    chan struct{}
	kick    chan struct{}
	fresh   bool    // its kernel appeared while FlowTrace was watching
	pulses  []pulse // what it carried lately, read by read, for Flows
	// subs is what the kernel's proxy providers last reported of their
	// subscriptions' quotas, when the kernel reports such.
	subs []kernel.SubscriptionInfo
}

// New makes a collector over a store. Run starts it.
func New(opt Options) (*Collector, error) {
	if opt.Interval == 0 {
		opt.Interval = 500 * time.Millisecond
	}
	if opt.Flush == 0 {
		opt.Flush = time.Minute
	}
	if opt.Logf == nil {
		opt.Logf = func(string, ...any) {}
	}
	local := func(*sysproxy.Snapshot, sysproxy.State) []string { return opt.Local() }
	switch {
	case opt.Local == nil && opt.Open == nil:
		// The collector's own search takes the system proxy it has just
		// read, rather than read it again.
		opt.Local, opt.Open, local = DiscoverLocal, OpenLocal, discoverLocal
		if opt.AppName == nil {
			opt.AppName = LocalAppName
		}
	case opt.Local == nil:
		// Whoever opens them takes the names of mihomo's pipes.
		opt.Local = mihomo.Discover
	case opt.Open == nil:
		opt.Open = OpenLocal
	}
	if opt.Dial == nil {
		opt.Dial = DialManual
	}
	proxy := func(*sysproxy.Snapshot) sysproxy.State { return opt.Proxy() }
	if opt.Proxy == nil {
		opt.Proxy, proxy = sysproxy.Detect, sysproxy.DetectFrom
	}
	listeners := func(_ *sysproxy.Snapshot, pid uint32) []string { return opt.Listeners(pid) }
	if opt.Listeners == nil {
		opt.Listeners, listeners = sysproxy.ProcessListeners, (*sysproxy.Snapshot).ProcessListeners
	}
	c := &Collector{
		opt:       opt,
		proxy:     proxy,
		local:     local,
		listeners: listeners,
		workers:   map[string]*worker{},
		ledgers:   map[string]tally.Ledger{},
		rescan:    make(chan struct{}, 1),
	}
	raw, err := opt.Store.Setting(settingsKey)
	if err != nil {
		return nil, err
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &c.set); err != nil {
			opt.Logf("settings unreadable, starting with none: %v", err)
			c.set = settings{}
		}
	}
	return c, nil
}

// Run collects until ctx is done, then writes what is left and puts back
// what it changed in the kernels.
func (c *Collector) Run(ctx context.Context) {
	if n, err := c.opt.Store.Compact(time.Now()); err != nil {
		c.opt.Logf("compact: %v", err)
	} else if n > 0 {
		c.opt.Logf("summed %d days of hours into days", n)
	}
	scan := time.NewTicker(5 * time.Second)
	flush := time.NewTicker(c.opt.Flush)
	compact := time.NewTicker(6 * time.Hour)
	clients := time.NewTicker(clientSubsEvery)
	defer scan.Stop()
	defer flush.Stop()
	defer compact.Stop()
	defer clients.Stop()
	c.readClientSubs()
	c.sync(ctx)
	for {
		select {
		case <-ctx.Done():
			c.stop()
			return
		case <-scan.C:
			c.sync(ctx)
		case <-c.rescan:
			// Asked to look now: at the clients' files as well.
			c.readClientSubs()
			c.sync(ctx)
		case <-clients.C:
			c.readClientSubs()
		case <-flush.C:
			if err := c.Flush(); err != nil {
				c.opt.Logf("write: %v", err)
			}
		case <-compact.C:
			if _, err := c.opt.Store.Compact(time.Now()); err != nil {
				c.opt.Logf("compact: %v", err)
			}
		}
	}
}

// clientSubsEvery is how often the files of the clients are read again: a
// client writes its file anew when it asks its subscription, every few
// hours, or when the user chooses another profile.
const clientSubsEvery = 30 * time.Second

// readClientSubs reads what the clients on this computer last heard of the
// plans of their subscriptions, where that is asked for, and keeps it. The
// files are read with the lock not held: they are not the collector's.
func (c *Collector) readClientSubs() {
	if c.opt.ClientSubs == nil {
		return
	}
	subs := c.opt.ClientSubs()
	c.mu.Lock()
	c.clientSubs = append([]kernel.SubscriptionInfo(nil), subs...)
	c.mu.Unlock()
}

// sync starts a reader for each source that is there and stops those of
// the sources that are gone.
func (c *Collector) sync(ctx context.Context) {
	// What runs and listens is asked of the system once for all of it.
	snap := sysproxy.TakeSnapshot()
	proxy := c.proxy(snap)
	local := c.local(snap, proxy)
	proxy.AuthAddr, proxy.AuthKernel = c.authHint(ctx, snap, proxy)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sys = proxy

	want := map[string]bool{}
	for _, name := range local {
		src := c.opt.Open(name)
		if src == nil {
			continue
		}
		key := src.Key()
		if want[key] {
			src.Close() // listed twice
			continue
		}
		want[key] = true
		w := c.workers[key]
		if w == nil {
			// A controller that shows up after the first look started
			// since: all it has carried is new.
			w = &worker{src: src, tracker: newTracker(), fresh: c.scanned}
			w.status = Status{Key: key, Name: src.Name(), Kernel: kernelOf(src)}
			if c.opt.AppName != nil {
				if name := c.opt.AppName(snap, key); name != "" {
					w.status.Name = name
				}
			}
			c.workers[key] = w
		} else {
			src.Close()
		}
		// Found here now, though it may have been added by hand before.
		w.local, w.status.Local = true, true
		c.start(ctx, w)
	}
	for _, m := range c.set.Manual {
		src := c.opt.Dial(m)
		key := src.Key()
		// A controller added by hand that is also found here, or added
		// twice, is one source: the one found, or the first added.
		if want[key] {
			src.Close()
			continue
		}
		want[key] = true
		w := c.workers[key]
		if w == nil {
			w = &worker{src: src, tracker: newTracker()}
			w.status = Status{Key: key, Name: src.Name(), Kernel: kernelOf(src)}
			c.workers[key] = w
		} else if w.local {
			// A controller once discovered without a secret may later require
			// one: replace its client when a manual entry takes it over.
			if w.cancel != nil {
				w.cancel()
				w.cancel = nil
			}
			w.src = src
		} else {
			src.Close()
		}
		w.local, w.status.Local = false, false
		c.start(ctx, w)
	}
	for key, w := range c.workers {
		if want[key] || w.cancel == nil {
			continue
		}
		w.cancel()
		w.cancel = nil
		w.status.Connected, w.status.Open, w.status.UpRate, w.status.DownRate = false, 0, 0, 0
		if w.local {
			w.status.Err = ""
		} else {
			// Taken off the list by the user.
			delete(c.workers, key)
		}
	}
	c.scanned = true
}

// start runs a worker's reader if none runs. The collector's lock is held.
func (c *Collector) start(ctx context.Context, w *worker) {
	if w.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.done = make(chan struct{})
	w.kick = make(chan struct{}, 1)
	c.wg.Add(1)
	go c.read(ctx, w, w.src, w.done, w.kick)
}

// read follows one source until ctx is done.
func (c *Collector) read(ctx context.Context, w *worker, src kernel.Source, done chan struct{}, kick chan struct{}) {
	defer c.wg.Done()
	defer close(done)
	defer src.Close()

	var (
		connected bool
		failures  int
		sawDown   bool // the controller refused a connection: no kernel there
		tick      int
		lastAt    time.Time
		lastUp    int64
		lastDown  int64
		// beat is what the read being booked moved, path by path. Its
		// paths are made only once something moved: a kernel read twice a
		// second mostly idles.
		beat pulse
	)
	each := func(d tally.Dims, up, down int64) {
		if beat.moved == nil {
			beat.moved = make(map[tally.Dims][2]int64, 4)
		}
		v := beat.moved[d]
		beat.moved[d] = [2]int64{v[0] + up, v[1] + down}
	}
	wait := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		case <-kick:
		}
		return true
	}
	fail := func(err error) {
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			sawDown = true
		}
		if connected || failures == 0 {
			c.opt.Logf("%s: %v", src.Key(), err)
		}
		connected = false
		failures++
		c.mu.Lock()
		w.status.Connected, w.status.Open, w.status.UpRate, w.status.DownRate = false, 0, 0, 0
		w.status.Err = err.Error()
		w.pulses = nil
		// What its providers reported is asked for again once it is back.
		w.subs = nil
		c.mu.Unlock()
		src.Close()
	}

	for ctx.Err() == nil {
		if !connected {
			vctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			version, err := src.Version(vctx)
			cancel()
			if err != nil {
				fail(err)
				// A kernel that is starting answers within seconds; one
				// that never has, as a pipe of another program, is asked
				// less and less often.
				if !wait(min(time.Duration(failures)*c.opt.Interval, 30*time.Second)) {
					return
				}
				continue
			}
			connected, failures, tick = true, 0, 0
			lastAt = time.Time{}
			c.mu.Lock()
			if w.fresh || sawDown {
				w.tracker.StartFresh()
			}
			w.fresh, sawDown = false, false
			w.status.Version, w.status.Connected, w.status.Err = version, true, ""
			// A source may know which kernel it reads only once that
			// answered: a v2ray and an Xray are told apart by their answers.
			w.status.Kernel = kernelOf(src)
			c.mu.Unlock()
			c.opt.Logf("%s: connected, %s", src.Key(), version)
		}

		// The outbounds change when the user changes profile, and the mode
		// goes back to the profile's when the kernel reloads. What is left
		// of a subscription changes as the kernel asks its provider anew,
		// every few hours.
		if tick%1200 == 0 {
			c.outbounds(ctx, w, src)
			c.subscriptions(ctx, w, src)
		}
		if tick%60 == 0 {
			c.processMode(ctx, w, src)
		}
		tick++

		asked := time.Now()
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		snap, err := src.Snapshot(sctx)
		cancel()
		if err != nil {
			fail(err)
			if !wait(c.opt.Interval) {
				return
			}
			continue
		}
		now := time.Now()
		c.mu.Lock()
		key := src.Key()
		l := c.ledgers[key]
		if l == nil {
			l = tally.Ledger{}
			c.ledgers[key] = l
		}
		// What this read books is also the traffic of this moment.
		beat = pulse{from: lastAt, to: now}
		if lastAt.IsZero() {
			beat.from = now.Add(-c.opt.Interval)
		}
		w.tracker.Each = each
		w.tracker.ApplyAt(snap, now, l)
		w.tracker.Each = nil
		w.beat(beat)
		// The counters of outbounds are no connections open.
		w.status.Aggregate, w.status.Open = snap.Aggregate, 0
		if !snap.Aggregate {
			w.status.Open = len(snap.Conns)
		}
		if dt := now.Sub(lastAt).Seconds(); !lastAt.IsZero() && dt > 0 && snap.UploadTotal >= lastUp && snap.DownloadTotal >= lastDown {
			up, down := float64(snap.UploadTotal-lastUp), float64(snap.DownloadTotal-lastDown)
			w.status.UpRate, w.status.DownRate = up/dt, down/dt
			b := w.tracker.Booked()
			both := func(k tally.Kind) float64 { return float64(b[k].Upload + b[k].Download) }
			c.live.add(lastAt, now, Rate{Up: up, Down: down, Proxy: both(tally.Proxy), Direct: both(tally.Direct) + both(tally.Reject)})
		} else {
			w.status.UpRate, w.status.DownRate = 0, 0
		}
		c.mu.Unlock()
		lastAt, lastUp, lastDown = now, snap.UploadTotal, snap.DownloadTotal

		// A kernel with thousands of connections takes a while to list
		// them: it is asked less often then, so that asking stays a small
		// part of its work, and of FlowTrace's.
		t := time.NewTimer(min(max(c.opt.Interval, 40*now.Sub(asked)), 5*time.Second))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-kick:
			// Asked to look at the process mode now.
			t.Stop()
			c.processMode(ctx, w, src)
		}
	}
}

func (c *Collector) outbounds(ctx context.Context, w *worker, src kernel.Source) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	direct, reject, err := src.Outbounds(ctx)
	if err != nil {
		return // the built-in names still tell
	}
	c.mu.Lock()
	w.tracker.SetOutbounds(direct, reject)
	c.mu.Unlock()
}

// subscriptions reads what the kernel's proxy providers report of their
// subscriptions' quotas, from a kernel that reports such. One that cannot
// be asked now leaves what it reported before.
func (c *Collector) subscriptions(ctx context.Context, w *worker, src kernel.Source) {
	sr, ok := src.(kernel.SubscriptionReader)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	subs, err := sr.Subscriptions(ctx)
	if err != nil {
		return
	}
	c.mu.Lock()
	w.subs = subs
	c.mu.Unlock()
}

// processMode makes the kernel look up every connection's process while
// the user wants traffic by process, and puts its own mode back when they
// no longer do. It changes the running kernel alone, never a file.
func (c *Collector) processMode(ctx context.Context, w *worker, src kernel.Source) {
	pf, ok := src.(kernel.ProcessFinder)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	mode, err := pf.ProcessMode(ctx)
	if err != nil {
		return
	}
	key := src.Key()
	c.mu.Lock()
	want := c.set.Process
	restore, changed := c.set.Restore[key]
	c.mu.Unlock()

	switch {
	case want && mode != "always":
		if err := pf.SetProcessMode(ctx, "always"); err != nil {
			c.opt.Logf("%s: find-process-mode: %v", key, err)
			break
		}
		c.opt.Logf("%s: find-process-mode %s -> always", key, mode)
		c.mu.Lock()
		if c.set.Restore == nil {
			c.set.Restore = map[string]string{}
		}
		// The mode it had is the profile's, also after a reload.
		c.set.Restore[key] = mode
		c.save()
		c.mu.Unlock()
		mode = "always"
	case !want && changed:
		if mode == "always" && restore != "" && restore != "always" {
			if err := pf.SetProcessMode(ctx, restore); err != nil {
				c.opt.Logf("%s: find-process-mode: %v", key, err)
				break
			}
			c.opt.Logf("%s: find-process-mode always -> %s", key, restore)
			mode = restore
		}
		c.mu.Lock()
		delete(c.set.Restore, key)
		c.save()
		c.mu.Unlock()
	}
	c.mu.Lock()
	w.status.ProcessMode = mode
	c.mu.Unlock()
}

// save keeps the settings. The collector's lock is held.
func (c *Collector) save() {
	raw, err := json.Marshal(c.set)
	if err == nil {
		err = c.opt.Store.SetSetting(settingsKey, string(raw))
	}
	if err != nil {
		c.opt.Logf("settings: %v", err)
	}
}

// stop ends the readers, puts the kernels' process modes back and writes
// what is left.
func (c *Collector) stop() {
	c.mu.Lock()
	var running []*worker
	for _, w := range c.workers {
		if w.cancel != nil {
			w.cancel()
			w.cancel = nil
			running = append(running, w)
		}
	}
	c.mu.Unlock()
	c.wg.Wait()

	for _, w := range running {
		c.mu.Lock()
		restore, changed := c.set.Restore[w.src.Key()]
		connected := w.status.Connected
		w.status.Connected = false
		c.mu.Unlock()
		if pf, ok := w.src.(kernel.ProcessFinder); ok && changed && connected && restore != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if err := pf.SetProcessMode(ctx, restore); err == nil {
				c.opt.Logf("%s: find-process-mode always -> %s", w.src.Key(), restore)
			}
			cancel()
			w.src.Close()
		}
	}
	if err := c.Flush(); err != nil {
		c.opt.Logf("write: %v", err)
	}
}

// Flush writes what was collected since the last write to the store. The
// interface calls it before it reads the store, to show the last seconds
// too.
func (c *Collector) Flush() error {
	c.mu.Lock()
	pending := c.ledgers
	c.ledgers = map[string]tally.Ledger{}
	c.mu.Unlock()

	var first error
	for key, l := range pending {
		if err := c.opt.Store.Write(key, l); err != nil {
			if first == nil {
				first = err
			}
			// Kept for the next write.
			c.mu.Lock()
			into := c.ledgers[key]
			if into == nil {
				into = tally.Ledger{}
				c.ledgers[key] = into
			}
			for k, n := range l {
				sum := into[k]
				sum.Upload += n.Upload
				sum.Download += n.Download
				sum.Conns += n.Conns
				into[k] = sum
			}
			c.mu.Unlock()
		}
	}
	return first
}

// Status lists the sources, those found here first, then by name.
func (c *Collector) Status() []Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Status, 0, len(c.workers))
	for _, w := range c.workers {
		// A local pipe that never answered as a kernel is another
		// program's, and not worth showing.
		if w.local && w.status.Version == "" {
			continue
		}
		out = append(out, w.status)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Local != out[j].Local {
			return out[i].Local
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		// The two kernels at one address have one name.
		return out[i].Key < out[j].Key
	})
	return out
}

// Proxy is how this computer sends its traffic to a proxy, as the last
// look at the sources found it, every few seconds.
func (c *Collector) Proxy() sysproxy.State {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.sys
	p.TUNs = append([]string(nil), p.TUNs...)
	return p
}

// Subscriptions is what is known of the subscriptions' quotas without the
// user saying anything: what the proxy providers of the kernels connected
// report, in the order of the providers' names, a provider two sources of
// one kernel report there once; then what the clients on this computer keep
// of their subscriptions, in the order they were listed in. A subscription
// of a client that is there already is left out: one called as one before
// it, or one that says of its plan, number for number, what one before it
// says, as the same subscription does in a kernel and in its client.
func (c *Collector) Subscriptions() []kernel.SubscriptionInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []kernel.SubscriptionInfo
	for _, w := range c.workers {
		if w.status.Connected {
			out = append(out, w.subs...)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Provider != b.Provider:
			return a.Provider < b.Provider
		case a.Total != b.Total:
			return a.Total > b.Total
		case a.Upload+a.Download != b.Upload+b.Download:
			return a.Upload+a.Download > b.Upload+b.Download
		case a.Download != b.Download:
			return a.Download > b.Download
		}
		return a.Expire > b.Expire
	})
	out = slices.Compact(out)
	for _, sub := range c.clientSubs {
		same := func(have kernel.SubscriptionInfo) bool {
			return have.Provider == sub.Provider ||
				(have.Upload == sub.Upload && have.Download == sub.Download && have.Total == sub.Total && have.Expire == sub.Expire)
		}
		if !slices.ContainsFunc(out, same) {
			out = append(out, sub)
		}
	}
	return out
}

// Manual lists the controllers added by hand.
func (c *Collector) Manual() []Manual {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Manual(nil), c.set.Manual...)
}

// SetManual replaces the controllers added by hand.
func (c *Collector) SetManual(list []Manual) {
	c.mu.Lock()
	c.set.Manual = append([]Manual(nil), list...)
	c.save()
	c.mu.Unlock()
	select {
	case c.rescan <- struct{}{}:
	default:
	}
}

// ProcessTracking reports whether traffic is counted by process.
func (c *Collector) ProcessTracking() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.set.Process
}

// SetProcessTracking turns counting by process on and off, in every
// kernel connected, at once.
func (c *Collector) SetProcessTracking(on bool) {
	c.mu.Lock()
	c.set.Process = on
	c.save()
	for _, w := range c.workers {
		if w.cancel != nil {
			select {
			case w.kick <- struct{}{}:
			default:
			}
		}
	}
	c.mu.Unlock()
}

// tailMemory is how long a connection that was busy still counts as busy
// when it closes: see tally.Tracker.TailMemory.
const tailMemory = 2 * time.Second

func newTracker() *tally.Tracker {
	t := tally.NewTracker()
	t.TailMemory = tailMemory
	return t
}
