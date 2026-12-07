package collector

import "time"

// LiveSpan is how far back Live reaches: the last five minutes, a second
// at a time. They are kept in memory alone, for the window's live chart.
const LiveSpan = liveSlots * time.Second

const liveSlots = 300

// Rate is the traffic of one second, in bytes.
type Rate struct {
	Up, Down float64 // what the kernels carried each way
	// Proxy and Direct are both ways together, by how it left, as booked;
	// what is booked to no one is in neither.
	Proxy, Direct float64
}

func (r *Rate) add(v Rate, k float64) {
	r.Up += v.Up * k
	r.Down += v.Down * k
	r.Proxy += v.Proxy * k
	r.Direct += v.Direct * k
}

// liveRing is the seconds of the last LiveSpan, each in the slot of its
// second modulo liveSlots.
type liveRing struct {
	secs  [liveSlots]int64 // the second each slot holds
	rates [liveSlots]Rate
}

// add spreads what was carried from one time to another over its
// seconds, by how much of each it covers, so that a kernel read less
// often draws no spikes.
func (r *liveRing) add(from, to time.Time, v Rate) {
	d := to.Sub(from).Seconds()
	if d <= 0 {
		r.slot(to.Unix()).add(v, 1)
		return
	}
	// Seconds older than the ring holds are gone already.
	if lo := to.Add(-LiveSpan); from.Before(lo) {
		from = lo
	}
	for s := from.Unix(); s <= to.Unix(); s++ {
		start, end := time.Unix(s, 0), time.Unix(s+1, 0)
		if from.After(start) {
			start = from
		}
		if to.Before(end) {
			end = to
		}
		if over := end.Sub(start).Seconds(); over > 0 {
			r.slot(s).add(v, over/d)
		}
	}
}

// slot is the rate of second s, emptied if it held an older second.
func (r *liveRing) slot(s int64) *Rate {
	i := ((s % liveSlots) + liveSlots) % liveSlots
	if r.secs[i] != s {
		r.secs[i], r.rates[i] = s, Rate{}
	}
	return &r.rates[i]
}

// seconds lists the seconds of the LiveSpan before the one now is in, the
// oldest first: that one is still filling.
func (r *liveRing) seconds(now time.Time) []Rate {
	out := make([]Rate, liveSlots)
	end := now.Unix()
	for i := range out {
		s := end - liveSlots + int64(i)
		j := ((s % liveSlots) + liveSlots) % liveSlots
		if r.secs[j] == s {
			out[i] = r.rates[j]
		}
	}
	return out
}

// Live is the traffic of every kernel together, second by second, over
// the LiveSpan before now's second, the oldest first.
func (c *Collector) Live(now time.Time) []Rate {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live.seconds(now)
}
