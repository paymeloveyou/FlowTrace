package main

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/collector"
)

// The charts that move draw without masks. A path (FillPath, StrokePath and
// their gradients) is drawn from a mask rasterized into the window's mask
// atlas, cached by its shape: one whose shape changes at every paint, as a
// light running along a band or the line of the last five minutes, adds a
// mask at every paint, until the atlas, grown to its largest, is full and
// emptied again and again, or the paths are drawn on the CPU, frame after
// frame. The marks of the live flow and of the live chart are rounded
// rectangles instead (Painter.Fill and FillGradient, turned and slanted by
// Painter.Transform), which a GPU draws from their shapes. The Tester draws
// them from their shapes too, so what its atlas takes is what a GPU's
// would: unlike Painter.StrokePolyline, which draws without a mask on a GPU
// alone and from one in a Tester.

// atlasState is what the mask atlas of a Tester's window holds: its size,
// how many times it was emptied or repacked (Generation) and how many
// times something was put in it (Version).
type atlasState struct {
	w, h         int
	gen, version uint64
}

// testerEngine is the engine of a Tester's window, to read what its API
// does not tell.
func testerEngine(tt *ui.Tester) reflect.Value {
	return reflect.ValueOf(tt).Elem().FieldByName("rt").Elem()
}

// textSystem is what draws a Tester's text, and keeps the masks of its
// paths in the mask atlas.
func textSystem(t *testing.T, tt *ui.Tester) reflect.Value {
	t.Helper()
	s := testerEngine(tt).FieldByName("text")
	if !s.IsValid() || s.IsNil() {
		t.Fatal("the window has no text system to read")
	}
	return s.Elem()
}

// maskAtlasOf reads the mask atlas of a Tester's window.
func maskAtlasOf(t *testing.T, tt *ui.Tester) atlasState {
	t.Helper()
	a := textSystem(t, tt).FieldByName("MaskAtlas")
	if !a.IsValid() || a.IsNil() {
		t.Fatal("the window has no mask atlas to read")
	}
	a = a.Elem()
	return atlasState{w: int(a.FieldByName("W").Int()), h: int(a.FieldByName("H").Int()),
		gen: a.FieldByName("gen").Uint(), version: a.FieldByName("version").Uint()}
}

// maskKeys adds to keys those of the masks of paths the window holds, those
// drawn for the last frame alone, and those it asked for lately: the
// shapes of the paths it drew.
func maskKeys(t *testing.T, tt *ui.Tester, keys map[uint64]bool) {
	t.Helper()
	s := textSystem(t, tt)
	for _, name := range []string{"masks", "transient", "recent"} {
		m := s.FieldByName(name)
		if m.Kind() != reflect.Map {
			t.Fatalf("the text system's %s is no map", name)
		}
		for it := m.MapRange(); it.Next(); {
			keys[it.Key().Uint()] = true
		}
	}
}

// spillWarnings is the warnings of a Tester's window that paths were drawn
// on the CPU, or left out, as the atlas had no room for them.
func spillWarnings(tt *ui.Tester) []string {
	var out []string
	w := testerEngine(tt).FieldByName("warnings")
	for i := range w.Len() {
		if s := w.Index(i).String(); strings.Contains(s, "mask atlas") || strings.Contains(s, "on the CPU") || strings.Contains(s, "path") {
			out = append(out, s)
		}
	}
	return out
}

// jitterBackend is the test's collector with traffic that never holds
// still: at each read the rates swell and ebb, by turns, so that bands
// thicken and thin, cards change places and glide, and the five minutes of
// the live chart move on by a point, with a burst now and then.
type jitterBackend struct {
	*fakeBackend
	flows, lives int
}

func (j *jitterBackend) Flows(now time.Time) []collector.Flow {
	j.flows++
	out := append([]collector.Flow(nil), j.fakeBackend.Flows(now)...)
	for i := range out {
		// Each its own wave; every few reads the busiest pause and the
		// idle wake, so that the cards trade places.
		k := 1 + 0.7*math.Sin(float64(j.flows)*0.9+float64(i)*1.7)
		if (j.flows/6+i)%4 == 0 {
			k *= 0.05
		}
		if out[i].Up+out[i].Down == 0 && (j.flows/5+i)%3 == 0 {
			out[i].Down = 90 << 10
		}
		out[i].Up *= k
		out[i].Down *= k
	}
	return out
}

func (j *jitterBackend) Live(now time.Time) []collector.Rate {
	j.lives++
	out := j.fakeBackend.Live(now)
	shifted := make([]collector.Rate, len(out))
	for i := range out {
		r := out[(i+j.lives)%len(out)]
		if (i+j.lives)%37 < 2 {
			r.Down *= 3.5
			r.Up *= 2
		}
		shifted[i] = r
	}
	return shifted
}

// The lights of the live flow run, its bands thicken and thin and its
// cards glide, for 300 frames and more, and the atlas takes no mask: none
// at all is put in it.
func TestLiveFlowDrawsNoMasks(t *testing.T) {
	a, back := newTestApp(t)
	j := &jitterBackend{fakeBackend: back}
	a.col = j
	for _, dark := range []bool{false, true} {
		name := map[bool]string{false: "light", true: "dark"}[dark]
		tt := ui.NewTesterWith(a.view, 1060, 740, ui.TesterOptions{Dark: dark, Now: testNow})
		if err := tt.Click("流向"); err != nil {
			t.Fatal(err)
		}
		// Every name shows, every glyph of the rates is drawn, and each card
		// has stood where it glides to and from.
		known := map[uint64]bool{}
		for range 240 {
			tt.Advance(time.Second / liveFrames)
			maskKeys(t, tt, known)
		}
		s := &a.live
		before := maskAtlasOf(t, tt)
		paints, reads, glides := s.paints, j.flows, 0
		var lit, most int
		fresh := map[uint64]bool{}
		ys := map[*liveNode]float32{}
		for range 330 {
			tt.Advance(time.Second / liveFrames)
			keys := map[uint64]bool{}
			maskKeys(t, tt, keys)
			for k := range keys {
				if !known[k] {
					fresh[k] = true
				}
			}
			n := 0
			for i := range s.links {
				for _, k := range s.links[i] {
					if liveLit(k, false) {
						n++
					}
				}
			}
			lit, most = max(lit, n), max(most, len(s.links[0])+len(s.links[1]))
			for i := range s.nodes {
				for _, n := range s.nodes[i] {
					if y, ok := ys[n]; ok && math.Abs(float64(n.y-y)) > 0.01 {
						glides++
					}
					ys[n] = n.y
				}
			}
		}
		if s.paints-paints < 300 || j.flows-reads < 15 || lit < 4 || most < 8 || glides == 0 {
			t.Fatalf("%s: %d paints, %d reads of the collector, %d bands lit of %d, %d glide steps", name, s.paints-paints, j.flows-reads, lit, most, glides)
		}
		after := maskAtlasOf(t, tt)
		if len(fresh) > 0 || after != before {
			t.Errorf("%s: %d masks of paths drawn anew; the atlas took %d bitmaps, was emptied %d times, %dx%d then %dx%d",
				name, len(fresh), after.version-before.version, after.gen-before.gen, before.w, before.h, after.w, after.h)
		}
		if w := spillWarnings(tt); len(w) > 0 {
			t.Errorf("%s: warned %q", name, w)
		}
		t.Logf("%s: %d paints, %d bands at most, %d lit, %d glide steps", name, s.paints-paints, most, lit, glides)
		a.forget()
	}
}

// The live chart of the overview, drawn anew at every second for two
// minutes, takes no mask of a path: with the pointer off it, and with it
// on the chart, where it marks the moment under it and tells its rates in
// a tip. (The glyphs of new rates and times go in the atlas.)
func TestLiveChartDrawsNoMasks(t *testing.T) {
	a, back := newTestApp(t)
	j := &jitterBackend{fakeBackend: back}
	a.col = j
	for _, dark := range []bool{false, true} {
		name := map[bool]string{false: "light", true: "dark"}[dark]
		tt := ui.NewTesterWith(a.view, 1060, 740, ui.TesterOptions{Dark: dark, Now: testNow})
		tt.Frame()
		chart, ok := tt.Find("最近 5 分钟的速度")
		if !ok {
			t.Fatalf("no live chart among %q", tt.Texts())
		}
		over := func(i int) {
			tt.Move(chart.X+chart.W*float32(15+10*(i%8))/100, chart.Y+chart.H/2)
		}
		away := func() { tt.Move(chart.X+chart.W/2, chart.Y-60) }
		// A second, and the window drawn anew, as the app has it at every
		// second while it shows (liveTick).
		second := func() {
			tt.Advance(time.Second)
			tt.Frame()
		}
		known := map[uint64]bool{}
		for i := range 24 {
			if i%3 == 0 {
				away()
			} else {
				over(i)
			}
			second()
			maskKeys(t, tt, known)
		}

		away()
		second()
		before := maskAtlasOf(t, tt)
		lives := j.lives
		fresh := map[uint64]bool{}
		check := func() {
			keys := map[uint64]bool{}
			maskKeys(t, tt, keys)
			for k := range keys {
				if !known[k] {
					fresh[k] = true
				}
			}
		}
		for range 120 {
			second()
			check()
		}
		if j.lives-lives < 120 {
			t.Fatalf("%s: the live chart read %d times in 120 seconds", name, j.lives-lives)
		}
		// The static charts of the overview keep the atlas nearly full: a
		// glyph of the rates at a place it was not drawn at yet has it
		// repacked now and then, and their masks put back, while drawing
		// the chart as paths had it emptied every four seconds.
		if after := maskAtlasOf(t, tt); len(fresh) > 0 || after.w != before.w || after.h != before.h ||
			after.gen-before.gen > 2 || after.version-before.version > 24 {
			t.Errorf("%s, the pointer away: %d masks of paths drawn anew; the atlas took %d bitmaps, was emptied %d times, %dx%d then %dx%d",
				name, len(fresh), after.version-before.version, after.gen-before.gen, before.w, before.h, after.w, after.h)
		}

		before = maskAtlasOf(t, tt)
		for i := range 40 {
			over(i)
			second()
			check()
		}
		if after := maskAtlasOf(t, tt); len(fresh) > 0 || after.w != before.w || after.h != before.h {
			t.Errorf("%s, the pointer on it: %d masks of paths drawn anew; the atlas %dx%d then %dx%d",
				name, len(fresh), before.w, before.h, after.w, after.h)
		}
		if w := spillWarnings(tt); len(w) > 0 {
			t.Errorf("%s: warned %q", name, w)
		}
		a.forget()
	}
}
