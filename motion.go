package main

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

// Motion is kept to what tells something: the charts of a page draw
// themselves in when it shows data it did not show yet, as on opening it
// or choosing another range, and not when the same question is answered
// again with the traffic since. Lines trace themselves from their start,
// the areas under them following; cells and tiles fade in; bars, sectors
// and arcs grow. Besides, the glass of a choice slides to it.
//
// Asked for less motion, by Windows (its animation effects turned off) or
// in the settings, all of it shows at once.

// drawInTime is how long the charts of a page take to draw themselves in.
const drawInTime = 900 * time.Millisecond

// drawInEase starts fast and settles slowly, as a pen that slows to a stop.
var drawInEase = ui.CubicBezier(0.25, 0.65, 0.25, 1)

// still reports whether changes are to show at once: the user asked for
// less motion, in Windows or here.
func (a *app) still(c *ui.Context) bool { return a.calm || c.Preferences().ReduceMotion }

// drawIn is how far the charts of the page have drawn themselves in, from
// 0 to 1, its motion kept by e, an element that stays from frame to frame.
func (a *app) drawIn(c *ui.Context, e ui.Element) float32 {
	if a.still(c) || a.page == pageSettings {
		a.drawnKey = a.data.key
		return 1
	}
	key := a.data.key
	if key != a.question() {
		// The answer is on its way: nothing is drawn of another question's.
		return 0
	}
	if key != a.drawnKey {
		a.drawnKey = key
		e.Jump("draw", 0)
	}
	return e.AnimateTo("draw", 1, ui.Animation{Duration: drawInTime, Ease: drawInEase})
}

// stagger is how far an item at place i among n has drawn in when the
// draw-in is at t: the first starts at once and the last after spread of
// it, as a wave across them.
func stagger(t float32, i, n int, spread float32) float32 {
	if n <= 1 || t >= 1 {
		return t
	}
	start := spread * float32(i) / float32(n-1)
	return clamp01((t - start) / (1 - spread))
}

// tail is how large a mark at the end of a line is when the line has drawn
// in as far as t: it grows in over the last part of the draw.
func tail(t float32) float32 { return clamp01((t - 0.8) / 0.2) }

func clamp01(v float32) float32 { return min(max(v, 0), 1) }

// calmSetting is the store's setting of the user's asking for less motion
// here: "1" when asked.
const calmSetting = "reduce-motion"

// setCalm keeps the user's asking for less motion, or not.
func (a *app) setCalm(on bool) {
	a.calm = on
	v := "0"
	if on {
		v = "1"
	}
	if err := a.st.SetSetting(calmSetting, v); err != nil {
		a.settingsErr = tr("保存设置失败：", "Could not save the setting: ") + err.Error()
	}
}

// traceArea fills the area under a line through pts as fadeArea does, as
// far across as the line has drawn itself in at t of its length: the area
// follows the line, never ahead of it.
func traceArea(p *ui.Painter, pts []ui.Point, base float32, color ui.Color, alpha, t float32) {
	if t <= 0 {
		return
	}
	if t >= 1 || len(pts) < 2 {
		fadeArea(p, pts, base, color, alpha)
		return
	}
	x0 := pts[0].X
	p.Clip(ui.Rect{X: x0 - 1, Y: -1e5, W: reach(pts, t) - x0 + 1, H: 2e5}, 0, func() {
		fadeArea(p, pts, base, color, alpha)
	})
}

// reach is how far across a line through pts goes when drawn to t of its
// length, by the straight segments between them, which the curve keeps
// near.
func reach(pts []ui.Point, t float32) float32 {
	var total float32
	for i := 1; i < len(pts); i++ {
		total += dist(pts[i-1], pts[i])
	}
	left := total * clamp01(t)
	for i := 1; i < len(pts); i++ {
		d := dist(pts[i-1], pts[i])
		if d >= left && d > 0 {
			return pts[i-1].X + (pts[i].X-pts[i-1].X)*left/d
		}
		left -= d
	}
	return pts[len(pts)-1].X
}

func dist(a, b ui.Point) float32 {
	return float32(math.Hypot(float64(b.X-a.X), float64(b.Y-a.Y)))
}
