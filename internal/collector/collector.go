// Package collector reads every kernel it finds, every couple of seconds,
// and keeps what they carried in the store. It runs on its own goroutines
// and knows nothing of the interface, which asks it for its Status and
// reads the store.
package collector

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"syscall"
	"time"

	"flowtally/internal/kernel"
	"flowtally/internal/mihomo"
	"flowtally/internal/store"
	"flowtally/internal/tally"
)

// Manual is a controller the user added by its address, for a kernel that
// listens on a port: another client, a router, another computer.
type Manual struct {
	Addr   string `json:"addr"`
	Secret string `json:"secret,omitempty"`
}

// Status is how a source is doing.
type Status struct {
	Key, Name string
	Local     bool   // found on this computer, not added by hand
	Version   string // of the kernel, once it answered
	Connected bool
	Err       string // why not, when it is not
	Open      int    // connections open
	// UpRate and DownRate are bytes a second, over the last interval.
	UpRate, DownRate float64
	ProcessMode      string // the kernel's find-process-mode
}

// Options sets a collector up.
type Options struct {
	Store    *store.Store
	Interval time.Duration // between snapshots; half a second when zero
	Flush    time.Duration // between writes to the store; a minute when zero
	Logf     func(format string, args ...any)
	// Local lists the local controllers, and Open opens one. They are
	// mihomo's unless a test sets them.
	Local func() []string
	Open  func(name string) kernel.Source
	// Dial opens a controller added by hand.
	Dial func(m Manual) kernel.Source
}

// settings is what the collector keeps in the store between runs.
type settings struct {
	Manual  []Manual `json:"manual,omitempty"`
	Process bool     `json:"process,omitempty"`
	// Restore is the find-process-mode each kernel had before FlowTally
	// set it, to put it back.
	Restore map[string]string `json:"restore,omitempty"`
}

const settingsKey = "collector"

// Collector is the running collection.
type Collector struct {
	opt Options

	mu      sync.Mutex
	set     settings
	workers map[string]*worker
	ledgers map[string]tally.Ledger
	scanned bool // the local controllers have been listed once
	live    liveRing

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
	fresh   bool    // its kernel appeared while FlowTally was watching
	pulses  []pulse // what it carried lately, read by read, for Flows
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
	if opt.Local == nil {
		opt.Local = mihomo.Discover
	}
	if opt.Open == nil {
		opt.Open = func(name string) kernel.Source { return mihomo.NewLocal(name) }
	}
	if opt.Dial == nil {
		opt.Dial = func(m Manual) kernel.Source { return mihomo.NewTCP(m.Addr, m.Secret) }
	}
	c := &Collector{
		opt:     opt,
		workers: map[string]*worker{},
		ledgers: map[string]tally.Ledger{},
		rescan:  make(chan struct{}, 1),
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
	defer scan.Stop()
	defer flush.Stop()
	defer compact.Stop()
	c.sync(ctx)
	for {
		select {
		case <-ctx.Done():
			c.stop()
			return
		case <-scan.C:
			c.sync(ctx)
		case <-c.rescan:
			c.sync(ctx)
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

// sync starts a reader for each source that is there and stops those of
// the sources that are gone.
func (c *Collector) sync(ctx context.Context) {
	local := c.opt.Local()
	c.mu.Lock()
	defer c.mu.Unlock()

	want := map[string]bool{}
	for _, name := range local {
		src := c.opt.Open(name)
		if src == nil {
			continue
		}
		key := src.Key()
		want[key] = true
		w := c.workers[key]
		if w == nil {
			// A controller that shows up after the first look started
			// since: all it has carried is new.
			w = &worker{src: src, local: true, tracker: newTracker(), fresh: c.scanned}
			w.status = Status{Key: key, Name: src.Name(), Local: true}
			c.workers[key] = w
		} else {
			src.Close()
		}
		c.start(ctx, w)
	}
	for _, m := range c.set.Manual {
		src := c.opt.Dial(m)
		key := src.Key()
		want[key] = true
		w := c.workers[key]
		if w == nil {
			w = &worker{src: src, tracker: newTracker()}
			w.status = Status{Key: key, Name: src.Name()}
			c.workers[key] = w
		} else {
			src.Close()
		}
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
	go c.read(ctx, w, w.done, w.kick)
}

// read follows one source until ctx is done.
func (c *Collector) read(ctx context.Context, w *worker, done chan struct{}, kick chan struct{}) {
	defer c.wg.Done()
	defer close(done)
	defer w.src.Close()

	var (
		connected bool
		failures  int
		sawDown   bool // the controller refused a connection: no kernel there
		tick      int
		lastAt    time.Time
		lastUp    int64
		lastDown  int64
	)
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
			c.opt.Logf("%s: %v", w.src.Key(), err)
		}
		connected = false
		failures++
		c.mu.Lock()
		w.status.Connected, w.status.Open, w.status.UpRate, w.status.DownRate = false, 0, 0, 0
		w.status.Err = err.Error()
		w.pulses = nil
		c.mu.Unlock()
		w.src.Close()
	}

	for ctx.Err() == nil {
		if !connected {
			vctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			version, err := w.src.Version(vctx)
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
			c.mu.Unlock()
			c.opt.Logf("%s: connected, %s", w.src.Key(), version)
		}

		// The outbounds change when the user changes profile, and the mode
		// goes back to the profile's when the kernel reloads.
		if tick%1200 == 0 {
			c.outbounds(ctx, w)
		}
		if tick%60 == 0 {
			c.processMode(ctx, w)
		}
		tick++

		asked := time.Now()
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		snap, err := w.src.Snapshot(sctx)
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
		key := w.src.Key()
		l := c.ledgers[key]
		if l == nil {
			l = tally.Ledger{}
			c.ledgers[key] = l
		}
		// What this read books is also the traffic of this moment.
		beat := pulse{from: lastAt, to: now, moved: map[tally.Dims][2]int64{}}
		if lastAt.IsZero() {
			beat.from = now.Add(-c.opt.Interval)
		}
		w.tracker.Each = func(d tally.Dims, up, down int64) {
			v := beat.moved[d]
			beat.moved[d] = [2]int64{v[0] + up, v[1] + down}
		}
		w.tracker.ApplyAt(snap, now, l)
		w.tracker.Each = nil
		w.beat(beat)
		w.status.Open = len(snap.Conns)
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
		// part of its work, and of FlowTally's.
		t := time.NewTimer(min(max(c.opt.Interval, 40*now.Sub(asked)), 5*time.Second))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-kick:
			// Asked to look at the process mode now.
			t.Stop()
			c.processMode(ctx, w)
		}
	}
}

func (c *Collector) outbounds(ctx context.Context, w *worker) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	direct, reject, err := w.src.Outbounds(ctx)
	if err != nil {
		return // the built-in names still tell
	}
	c.mu.Lock()
	w.tracker.SetOutbounds(direct, reject)
	c.mu.Unlock()
}

// processMode makes the kernel look up every connection's process while
// the user wants traffic by process, and puts its own mode back when they
// no longer do. It changes the running kernel alone, never a file.
func (c *Collector) processMode(ctx context.Context, w *worker) {
	pf, ok := w.src.(kernel.ProcessFinder)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	mode, err := pf.ProcessMode(ctx)
	if err != nil {
		return
	}
	key := w.src.Key()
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
		return out[i].Name < out[j].Name
	})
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
