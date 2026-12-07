package collector

import (
	"sort"
	"time"

	"flowtrace/internal/tally"
)

// FlowSpan is the time a Flow's rates are over: long enough to even out
// the bursts of a kernel read twice a second, short enough to be now.
const FlowSpan = 3 * time.Second

// flowStale is how long after a kernel was last read nothing is known of
// what it carries now.
const flowStale = 10 * time.Second

// Flow is what moves along one path through a kernel now: the connections
// of a program to a host, by the rule that matched them, through a group's
// node. They are kept in memory alone, for the window's live flow.
type Flow struct {
	tally.Dims
	Up, Down float64 // bytes a second, over the FlowSpan before the kernel was last read
	Open     int     // connections open on it
}

// pulse is what a kernel's connections carried between two reads of it,
// path by path, up and down.
type pulse struct {
	from, to time.Time
	moved    map[tally.Dims][2]int64
}

// beat keeps a pulse of the worker, and forgets those too old to be of
// any FlowSpan. The collector's lock is held.
func (w *worker) beat(p pulse) {
	keep := w.pulses[:0]
	for _, old := range w.pulses {
		if p.to.Sub(old.to) < 2*FlowSpan {
			keep = append(keep, old)
		}
	}
	w.pulses = append(keep, p)
}

// Flows is the traffic of this moment, path by path, of every kernel
// connected: the busiest first, then those with the most connections
// open. A path that carried nothing lately is there while a connection of
// it is open.
func (c *Collector) Flows(now time.Time) []Flow {
	c.mu.Lock()
	defer c.mu.Unlock()
	sum := map[tally.Dims]*Flow{}
	at := func(d tally.Dims) *Flow {
		f := sum[d]
		if f == nil {
			f = &Flow{Dims: d}
			sum[d] = f
		}
		return f
	}
	for _, w := range c.workers {
		if !w.status.Connected || len(w.pulses) == 0 {
			continue
		}
		last := w.pulses[len(w.pulses)-1].to
		if now.Sub(last) > flowStale {
			continue
		}
		// The span ends at the last read, not now: a kernel read every few
		// seconds would else show nothing between its reads.
		lo := last.Add(-FlowSpan)
		for _, p := range w.pulses {
			if !p.to.After(lo) {
				continue
			}
			// Of a pulse that began before the span, the part within it.
			k := 1.0
			if d := p.to.Sub(p.from); p.from.Before(lo) && d > 0 {
				k = p.to.Sub(lo).Seconds() / d.Seconds()
			}
			for d, v := range p.moved {
				f := at(d)
				f.Up += float64(v[0]) * k
				f.Down += float64(v[1]) * k
			}
		}
		// The counters of a kernel that counts by outbound are no
		// connections that idle.
		if !w.status.Aggregate {
			w.tracker.Conns(func(d tally.Dims) { at(d).Open++ })
		}
	}
	out := make([]Flow, 0, len(sum))
	for _, f := range sum {
		f.Up /= FlowSpan.Seconds()
		f.Down /= FlowSpan.Seconds()
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Up+a.Down != b.Up+b.Down:
			return a.Up+a.Down > b.Up+b.Down
		case a.Open != b.Open:
			return a.Open > b.Open
		case a.Host != b.Host:
			return a.Host < b.Host
		case a.Node != b.Node:
			return a.Node < b.Node
		}
		return a.Process < b.Process
	})
	return out
}
