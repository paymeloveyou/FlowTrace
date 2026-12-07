package main

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A band's curve is measured once while the band stays where it is, and
// anew where it moves to, in the curve of a band painted no longer: what
// is kept is the curves of the last paint, and as many spare.
func TestLiveCurves(t *testing.T) {
	var s liveState
	at := func(i int) [4]float32 { return [4]float32{12, float32(i), 300, float32(2*i) + 0.5} }
	measure := func(k [4]float32) *liveCurve {
		t.Helper()
		c := s.curve(k[0], k[1], k[2], k[3])
		if want := newLiveCurve(k[0], k[1], k[2], k[3]); *c != want {
			t.Fatalf("the curve at %v is not as newLiveCurve measures it", k)
		}
		return c
	}
	first := map[[4]float32]*liveCurve{}
	for i := range 10 {
		first[at(i)] = measure(at(i))
	}
	s.paintedCurves()
	for i := range 10 {
		if measure(at(i)) != first[at(i)] {
			t.Errorf("band %d, where it was, measured again", i)
		}
	}
	if measure(at(3)) != first[at(3)] {
		t.Error("a band painted twice in a paint measured twice")
	}
	s.paintedCurves()

	// Half of them move.
	for i := range 5 {
		measure(at(i))
	}
	for i := 100; i < 105; i++ {
		measure(at(i))
	}
	s.paintedCurves()
	if len(s.curves) != 10 || len(s.spare) != 5 {
		t.Errorf("%d curves kept and %d spare, want 10 and 5", len(s.curves), len(s.spare))
	}
	// Bands that move at every paint are measured in the spare curves.
	n := 0
	allocs := testing.AllocsPerRun(50, func() {
		n++
		for i := range 5 {
			measure(at(i))
		}
		for i := range 5 {
			measure(at(1000 + 5*n + i))
		}
		s.paintedCurves()
	})
	if allocs != 0 {
		t.Errorf("%v allocations to paint bands that move", allocs)
	}

	// However many bands, and whatever their ends, as many curves are kept
	// as liveCurvesMax at most, and as many spare.
	nan := float32(math.NaN())
	for paint := range 20 {
		for i := range 3 * liveCurvesMax {
			s.curve(0, nan, 300, float32(paint*10000+i))
		}
		s.paintedCurves()
		if len(s.curves) > liveCurvesMax || len(s.spare) > 2*liveCurvesMax {
			t.Fatalf("paint %d: %d curves kept, %d spare", paint, len(s.curves), len(s.spare))
		}
	}
}

// The live flow fills the same maps of bands at each build, and paints the
// bands that stay with the curves they had; closed, the window forgets all
// of it, and draws it anew once it opens again.
func TestFlowLiveKeepsItsMaps(t *testing.T) {
	a, _ := newTestApp(t)
	tt := ui.NewTester(a.view, 1060, 740)
	if err := tt.Click("流向"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(3 * time.Second)
	s := &a.live
	if len(s.links[0]) == 0 || len(s.links[1]) == 0 || len(s.curves) == 0 {
		t.Fatalf("%d and %d bands, %d curves", len(s.links[0]), len(s.links[1]), len(s.curves))
	}
	maps := [2]uintptr{reflect.ValueOf(s.links[0]).Pointer(), reflect.ValueOf(s.links[1]).Pointer()}
	bands := [2]int{len(s.links[0]), len(s.links[1])}
	curves := map[[4]float32]*liveCurve{}
	for k, c := range s.curves {
		curves[k] = c
	}
	paints := s.paints
	tt.Advance(2 * time.Second)
	if s.paints-paints < 20 {
		t.Fatalf("%d paints in two seconds", s.paints-paints)
	}
	for i := range maps {
		if reflect.ValueOf(s.links[i]).Pointer() != maps[i] || len(s.links[i]) != bands[i] {
			t.Errorf("the bands of stage %d: another map, or %d bands for %d", i, len(s.links[i]), bands[i])
		}
	}
	for k, c := range curves {
		if s.curves[k] != c {
			t.Errorf("the band at %v, which stayed, measured again", k)
		}
	}
	if len(s.curves) > liveCurvesMax {
		t.Errorf("%d curves kept", len(s.curves))
	}

	// The window closes, and opens again.
	a.forget()
	if s.links[0] != nil || s.curves != nil || s.nodes[0] != nil || a.data.key != "" || a.list.made || a.inView != nil {
		t.Fatalf("remembered once closed: %d bands, %d curves, %d domains, data %q", len(s.links[0]), len(s.curves), len(s.nodes[0]), a.data.key)
	}
	tt.Frame()
	a.ask(true)
	tt.Advance(3 * time.Second)
	if len(s.nodes[0]) != 6 || len(s.links[0]) == 0 || len(s.curves) == 0 || !tt.HasText("实时 · 域名 → 策略组 → 节点") {
		t.Errorf("opened again: %d domains, %d bands, %d curves: %q", len(s.nodes[0]), len(s.links[0]), len(s.curves), tt.Texts())
	}
}
