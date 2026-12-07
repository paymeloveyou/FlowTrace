package collector

import (
	"math"
	"testing"
	"time"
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
