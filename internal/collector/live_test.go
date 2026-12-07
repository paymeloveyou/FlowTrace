package collector

import (
	"math"
	"testing"
	"time"

	"flowtrace/internal/kernel"
	"flowtrace/internal/tally"
)

func TestLiveSpreadsOverSeconds(t *testing.T) {
	var r liveRing
	t0 := time.Unix(1_800_000_000, 0)
	// Read every half second: two reads to a second.
	r.add(t0, t0.Add(500*time.Millisecond), Rate{Down: 100, Proxy: 80, Direct: 20})
	r.add(t0.Add(500*time.Millisecond), t0.Add(time.Second), Rate{Down: 100, Proxy: 80, Direct: 20})
	// Read after four seconds: 400 bytes, a hundred to each.
	r.add(t0.Add(time.Second), t0.Add(5*time.Second), Rate{Down: 400, Up: 40})

	s := r.seconds(t0.Add(5 * time.Second))
	if len(s) != liveSlots {
		t.Fatalf("%d seconds", len(s))
	}
	last := s[len(s)-5:]
	if last[0] != (Rate{Down: 200, Proxy: 160, Direct: 40}) {
		t.Errorf("first second %+v", last[0])
	}
	for i, r := range last[1:] {
		if math.Abs(r.Down-100) > 1e-9 || math.Abs(r.Up-10) > 1e-9 {
			t.Errorf("second %d: %+v", i+1, r)
		}
	}
	for i, r := range s[:len(s)-5] {
		if r != (Rate{}) {
			t.Fatalf("second %d before any traffic: %+v", i, r)
		}
	}

	// Five minutes on, those seconds are gone, and their slots hold the
	// new ones.
	later := t0.Add(LiveSpan + 10*time.Second)
	r.add(later.Add(-time.Second), later, Rate{Down: 7})
	s = r.seconds(later)
	var sum float64
	for _, r := range s {
		sum += r.Down
	}
	if sum != 7 {
		t.Errorf("five minutes on: %v bytes in the span, want 7", sum)
	}
}

func TestLiveForgetsWhatIsOlderThanTheSpan(t *testing.T) {
	var r liveRing
	t0 := time.Unix(1_800_000_000, 0)
	// A read an hour after the last: what falls in the span stays, in
	// proportion.
	r.add(t0, t0.Add(time.Hour), Rate{Down: 3600})
	var sum float64
	for _, r := range r.seconds(t0.Add(time.Hour)) {
		sum += r.Down
	}
	if math.Abs(sum-300) > 1e-6 {
		t.Errorf("%v bytes in the span, want the 300 of its seconds", sum)
	}
}

// What moves now is told path by path, with the connections open on each.
func TestFlowsOfThisMoment(t *testing.T) {
	video := kernel.Conn{ID: "v", Host: "rr3.googlevideo.com", Node: "香港 01", Group: "流媒体", Rule: "RuleSet(video)", Process: "chrome.exe"}
	idle := kernel.Conn{ID: "i", Host: "www.baidu.com", Node: "DIRECT", Group: "全球直连", Rule: "GeoIP(CN)"}
	f := &fake{key: "k", conns: []kernel.Conn{video, idle}}
	h := start(t, f)
	f.await(t, func() bool { return f.reads > 0 })

	// Nothing has moved: both are there, as their connections are open.
	flows := h.c.Flows(time.Now())
	if len(flows) != 2 || flows[0].Open != 1 || flows[1].Open != 1 || flows[0].Up+flows[0].Down+flows[1].Up+flows[1].Down != 0 {
		t.Fatalf("before anything moved: %+v", flows)
	}

	// The video carries 30000 bytes down and 300 up.
	f.set(t, func() {
		f.up, f.dn = 300, 30000
		f.conns[0].Upload, f.conns[0].Download = 300, 30000
	})
	flows = h.c.Flows(time.Now())
	if len(flows) != 2 {
		t.Fatalf("%d flows: %+v", len(flows), flows)
	}
	busy, quiet := flows[0], flows[1]
	if busy.Host != "rr3.googlevideo.com" || busy.Domain != "googlevideo.com" || busy.Node != "香港 01" || busy.Group != "流媒体" ||
		busy.Process != "chrome.exe" || busy.Kind != tally.Proxy || busy.Open != 1 {
		t.Errorf("the busy one: %+v", busy)
	}
	if secs := FlowSpan.Seconds(); math.Abs(busy.Down-30000/secs) > 1e-6 || math.Abs(busy.Up-300/secs) > 1e-6 {
		t.Errorf("its rates: %v down, %v up", busy.Down, busy.Up)
	}
	if quiet.Host != "www.baidu.com" || quiet.Kind != tally.Direct || quiet.Up+quiet.Down != 0 || quiet.Open != 1 {
		t.Errorf("the quiet one: %+v", quiet)
	}

	// A kernel that went away carries nothing now.
	f.mu.Lock()
	f.down = true
	f.mu.Unlock()
	waitStatus(t, h.c, func(s Status) bool { return !s.Connected })
	if flows := h.c.Flows(time.Now()); len(flows) != 0 {
		t.Errorf("after the kernel went away: %+v", flows)
	}
}

// A pulse counts for the part of it within the span, so that a kernel read
// every few seconds shows a steady rate.
func TestFlowsOfASlowKernel(t *testing.T) {
	d := tally.Dims{Host: "a.example.com", Node: "n"}
	t0 := time.Unix(1_800_000_000, 0)
	c := &Collector{workers: map[string]*worker{}}
	w := &worker{tracker: newTracker(), status: Status{Connected: true}}
	c.workers["k"] = w
	// Read every six seconds, 6000 bytes each time: a thousand a second.
	for i := 1; i <= 3; i++ {
		to := t0.Add(time.Duration(6*i) * time.Second)
		w.beat(pulse{from: to.Add(-6 * time.Second), to: to, moved: map[tally.Dims][2]int64{d: {0, 6000}}})
	}
	if len(w.pulses) != 1 {
		t.Errorf("%d pulses kept, want the last alone", len(w.pulses))
	}
	// Four seconds after the last read, it still tells that rate.
	flows := c.Flows(t0.Add(22 * time.Second))
	if len(flows) != 1 || math.Abs(flows[0].Down-1000) > 1e-6 {
		t.Errorf("flows %+v, want 1000 bytes a second", flows)
	}
	// Long after, nothing is known of now.
	if flows := c.Flows(t0.Add(60 * time.Second)); len(flows) != 0 {
		t.Errorf("a minute on: %+v", flows)
	}
}
