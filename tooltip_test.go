package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"flowtrace/internal/store"
)

// The tooltip reads today's traffic once the store was written to, or the
// day changed, and not while nothing did; it tells whether it changed.
func TestTipper(t *testing.T) {
	a, back := newTestApp(t)
	gen := uint64(7)
	reads := 0
	var fail error
	p := &tipper{
		gen: func() uint64 { return gen },
		totals: func(f store.Filter) (store.Totals, error) {
			reads++
			if fail != nil {
				return store.Totals{}, fail
			}
			return a.st.Totals(f)
		},
		status: back.Status,
	}
	now := testNow
	tip, changed := p.next(now)
	want, _ := a.st.Totals(store.Filter{From: midnight(now), To: midnight(now).AddDate(0, 0, 1)})
	if !changed || reads != 1 || !strings.HasPrefix(tip, appName+"\n今日 "+formatBytes(want.All().Bytes())+"\nSparkle  ↓ ") {
		t.Fatalf("first tooltip %q, changed %v, %d reads", tip, changed, reads)
	}
	for range 3 {
		now = now.Add(5 * time.Second)
		if again, changed := p.next(now); changed || again != tip || reads != 1 {
			t.Errorf("nothing written: %q, changed %v, %d reads", again, changed, reads)
		}
	}
	// Written to: read again, and told only if it shows otherwise.
	gen++
	if _, changed := p.next(now); changed || reads != 2 {
		t.Errorf("written to, the same: changed %v, %d reads", changed, reads)
	}
	back.status[0].DownRate *= 2
	if _, changed := p.next(now); !changed || reads != 2 {
		t.Errorf("the rate changed: changed %v, %d reads", changed, reads)
	}
	// Past midnight, the new day is read.
	now = midnight(now).AddDate(0, 0, 1).Add(time.Minute)
	if tip, changed := p.next(now); !changed || reads != 3 || !strings.Contains(tip, "今日 0 B") {
		t.Errorf("the next day: %q, changed %v, %d reads", tip, changed, reads)
	}
	// What could not be read is left out, and read again the next time.
	fail = errors.New("busy")
	gen++
	if tip, _ := p.next(now); strings.Contains(tip, "今日") || reads != 4 {
		t.Errorf("unreadable: %q, %d reads", tip, reads)
	}
	fail = nil
	if tip, _ := p.next(now); !strings.Contains(tip, "今日") || reads != 5 {
		t.Errorf("readable again: %q, %d reads", tip, reads)
	}
	// No kernel: it waits.
	back.status = nil
	if tip, changed := p.next(now); !changed || !strings.HasSuffix(tip, "等待内核运行…") || reads != 5 {
		t.Errorf("no kernel: %q, changed %v, %d reads", tip, changed, reads)
	}
}
