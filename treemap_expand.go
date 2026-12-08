package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flowtrace/internal/store"
	"flowtrace/internal/tally"
)

// The ranking treemap expands a clicked tile in place (Scheme C: Topology-
// Preserving Elastic Stretch + Monochrome Dim + Fluid Spring + Glass Sweep):
//
//   - The base treemap layout is stretched along its X and Y axes with a
//     monotone piecewise-linear rubber-sheet map so the focused tile grows to
//     at least expandTargetShare of the box while keeping every tile in its
//     exact quadrant with zero crossings, zero overlaps, and zero pop-in/out.
//   - Transitions run on a real damped harmonic spring (Default Fluid Spring:
//     subtle overshoot on open, crisp critically-damped return on collapse).
//   - Sibling tiles lock to their destination typography tier during motion
//     (no mid-flight font snapping) and recede into calm monochrome frosted
//     glass so the full-color focused container commands immediate attention.
//   - The focused container renders at its final crisp size and unfolds from
//     its source tile via GPU ClipInset + gentle overshoot scale + optical
//     de-blur + a diagonal node-colored specular glass sweep.

const (
	// expandTargetShare is the minimum share of the treemap area given to an
	// expanded tile so even a small tile (e.g. 2%) shows readable sub-tiles.
	expandTargetShare = 0.56

	expandSweepTime = 520 * time.Millisecond
)

var (
	// Default Fluid Spring (matches Apple Fluid UI / liquidglass.onemorethink.dev):
	// lively ~2% overshoot on open, crisp settle on collapse.
	expandOpenSpring  = ui.SpringOptions{Stiffness: 250, Damping: 23}
	expandCloseSpring = ui.SpringOptions{Stiffness: 340, Damping: 35}
	expandOpenSettle  = expandOpenSpring.SettleTime()
	expandCloseSettle = expandCloseSpring.SettleTime()
	expandSweepEase   = ui.CubicBezier(0.22, 1, 0.36, 1)
)

// expandTarget identifies one expandable tile for previous/next stepping.
type expandTarget struct {
	key     string
	proxied bool
}

// mapExpand holds the in-place expansion state of the ranking treemap.
type mapExpand struct {
	contextKey string // data key + search query; a change resets expansion
	active     bool
	key        string // raw Name of the expanded tile (mapItem.Key)
	proxied    bool   // distinguishes proxied vs direct tile of a mixed name

	subDim    store.Dim
	sub       *mapData
	subCount  int
	subAt     time.Time // data.at when sub was loaded
	loading   bool
	loadedKey string

	// Smooth fluid-spring transition across expand / switch / collapse.
	animState string
	animStart time.Time
	opening   bool
	fromRects map[string]ui.Rect // normalized 0..1 rects at transition start
	lastRects map[string]ui.Rect // normalized 0..1 rects from last frame
	// order lists currently visible expandable tiles for ← / → stepping.
	order []expandTarget
}

func (e *mapExpand) clear() {
	*e = mapExpand{}
}

func (e *mapExpand) collapse() {
	e.active = false
	e.key = ""
	e.proxied = false
	e.sub = nil
	e.subCount = 0
	e.loading = false
	e.loadedKey = ""
}

func (e *mapExpand) syncContext(ctxKey string) {
	if e.contextKey != ctxKey {
		e.clear()
		e.contextKey = ctxKey
	}
}

func (e *mapExpand) focus(key string, proxied bool, subDim store.Dim) {
	if e.active && e.key == key && e.proxied == proxied {
		return
	}
	e.active = true
	e.key = key
	e.proxied = proxied
	e.subDim = subDim
	e.sub = nil
	e.subCount = 0
	e.subAt = time.Time{}
	e.loading = false
	e.loadedKey = ""
}

// step moves focus to the previous (delta < 0) or next (delta > 0) expandable
// tile in visual order without collapsing.
func (e *mapExpand) step(delta int) bool {
	if !e.active || len(e.order) < 2 {
		return false
	}
	idx := -1
	for i, t := range e.order {
		if t.key == e.key && t.proxied == e.proxied {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	n := len(e.order)
	next := e.order[(idx+delta%n+n)%n]
	if next.key == e.key && next.proxied == e.proxied {
		return false
	}
	e.focus(next.key, next.proxied, e.subDim)
	return true
}

func (e *mapExpand) wantKey() string {
	if !e.active {
		return ""
	}
	return fmt.Sprintf("%s\x00%t\x00%d\x00%s", e.contextKey, e.proxied, e.subDim, e.key)
}

// The treemap zooms between the levels of a drill-down (Zoomable Treemap):
//
//   - Looking into a name from the expanded container, by one of its child
//     tiles or by its "明细" button, keeps where the tile clicked stood in the
//     treemap, as shares of its box. Once the answer of the level below is in,
//     that level unfolds out of the rectangle until it fills the box: a clip
//     that opens from it, a short ride and scale of what is inside, a blur
//     that clears, and a band of light in the tile's color across it.
//   - Going back up, by the breadcrumbs or by Escape, the level above settles
//     back from a little nearer, about the tile that was looked into from it.
//
// Both run on springs of their own, crisper than the expansion's, and both
// show at once where less motion is asked for.

var (
	// zoomInSpring overshoots by a percent or two; zoomOutSpring returns
	// without overshooting.
	zoomInSpring  = ui.SpringOptions{Stiffness: 270, Damping: 26}
	zoomOutSpring = ui.SpringOptions{Stiffness: 320, Damping: 32}
	zoomInSettle  = zoomInSpring.SettleTime()
	zoomOutSettle = zoomOutSpring.SettleTime()

	// zoomCenter is what a level zooms about where no tile is kept for it,
	// as one looked into from the list: the middle of the treemap.
	zoomCenter = ui.Rect{X: 0.2, Y: 0.2, W: 0.6, H: 0.6}
)

// zoomOrigin remembers where a drilled-down treemap level came from so that
// navigating back via breadcrumbs can zoom out toward the same tile.
type zoomOrigin struct {
	steps int      // len(a.steps) before drilling down
	norm  ui.Rect  // normalized 0..1 rect of the clicked tile in the treemap area
	color ui.Color // node accent color of the clicked tile
}

// mapZoomState drives fluid zoom-in / zoom-out transitions across treemap
// drill-down levels.
type mapZoomState struct {
	// pending is armed when a treemap click / breadcrumb back triggers a
	// level change, and starts animating once the new level's fresh data lands.
	pending     bool
	active      bool
	zoomIn      bool
	targetSteps int      // len(a.steps) we are transitioning into
	targetKey   string   // a.question() we are transitioning into
	origin      ui.Rect  // normalized 0..1 rect in treemap area
	color       ui.Color // accent color for sweep/rim
	startedAt   time.Time

	// stack stores zoom origins for each drill-down hop so back/breadcrumb
	// can zoom out toward the matching tile, the shallowest hop first.
	stack []zoomOrigin

	// contextKey is the range, source and search the origins were kept in:
	// another lays the levels out anew, and the tiles are elsewhere.
	contextKey string
	// drawKey is the answer whose tiles a zoom brought in: they do not fade
	// in one after another as well while the page draws itself in.
	drawKey string
}

// clear forgets the zoom altogether: the transition under way and the
// origins of every level looked into.
func (z *mapZoomState) clear() {
	*z = mapZoomState{}
}

// clearContext clears the zoom once the ranking shows another range, source
// or search than ctx, the one it was armed in.
func (z *mapZoomState) clearContext(ctx string) {
	if z.contextKey != ctx {
		z.clear()
		z.contextKey = ctx
	}
}

// settle ends the transition under way where it goes to, and keeps the
// origins for the way back.
func (z *mapZoomState) settle() {
	z.pending, z.active = false, false
}

// arm starts a transition that waits for its level: setTarget says which.
func (z *mapZoomState) arm(in bool, origin ui.Rect, color ui.Color) {
	if origin.W <= 0 || origin.H <= 0 {
		origin = zoomCenter
	}
	z.pending, z.active, z.zoomIn = true, false, in
	z.origin, z.color = origin, color
	z.targetSteps, z.targetKey, z.drawKey = -1, "", ""
}

// armIn arms a zoom out of the tile at origin into the level below it, from
// a level of steps choices, and keeps the origin for the way back.
func (z *mapZoomState) armIn(steps int, origin ui.Rect, color ui.Color) {
	z.dropFrom(steps)
	z.arm(true, origin, color)
	z.stack = append(z.stack, zoomOrigin{steps: steps, norm: z.origin, color: color})
}

// armOut arms a zoom back out to the level above, about the tile at origin.
func (z *mapZoomState) armOut(origin ui.Rect, color ui.Color) {
	z.arm(false, origin, color)
}

// setTarget binds the transition armed to the level it goes to: steps
// choices and the question key, in the range, source and search ctx.
func (z *mapZoomState) setTarget(steps int, key, ctx string) {
	z.targetSteps, z.targetKey, z.contextKey = steps, key, ctx
}

// dropFrom forgets the origins kept at n choices and deeper: the levels they
// lead to are left.
func (z *mapZoomState) dropFrom(n int) {
	i := len(z.stack)
	for i > 0 && z.stack[i-1].steps >= n {
		i--
	}
	z.stack = z.stack[:i]
}

// take is the origin to zoom back out about on returning to n choices: the
// one kept at that level, or, where a hop went past it, the deepest kept
// below it. It forgets those of the levels left.
func (z *mapZoomState) take(n int) (o zoomOrigin, ok bool) {
	for i := len(z.stack) - 1; i >= 0 && z.stack[i].steps >= n; i-- {
		if !ok || z.stack[i].steps == n {
			o, ok = z.stack[i], true
		}
	}
	z.dropFrom(n)
	return o, ok
}

// zoomContext is what the origins of the zoom hold in: the range, the source
// and what is searched for.
func (a *app) zoomContext() string {
	ctx := a.rangeName + "\x00" + a.source + "\x00" + strings.ToLower(strings.TrimSpace(a.query))
	if a.rangeIndex() == rangeCustom {
		ctx += fmt.Sprintf("\x00%d\x00%d", a.customFrom.Unix(), a.customTo.Unix())
	}
	return ctx
}

// zoomInto looks into a name from the treemap, as open says, and arms the
// zoom out of the tile at origin into the level that shows then.
func (a *app) zoomInto(origin ui.Rect, color ui.Color, open func()) {
	a.mapZoom.armIn(len(a.steps), origin, color)
	open()
	a.mapZoom.setTarget(len(a.steps), a.question(), a.zoomContext())
}

// zoomBack returns to the n first choices, as back does. In the treemap the
// level above zooms back out about the tile that was looked into from it,
// and about its middle where none is kept.
func (a *app) zoomBack(n int) {
	if n < 0 || n >= len(a.steps) {
		return
	}
	if a.page != pageRank || a.form.Rank != rankMap {
		a.back(n)
		return
	}
	o, ok := a.mapZoom.take(n)
	if !ok {
		o = zoomOrigin{norm: zoomCenter}
	}
	a.mapZoom.armOut(o.norm, o.color)
	a.back(n)
	a.mapZoom.setTarget(len(a.steps), a.question(), a.zoomContext())
}

// normRect is r, of a box w by h, as shares of the box: the part of it in
// the box, a DIP across at the least.
func normRect(r ui.Rect, w, h float32) ui.Rect {
	if w <= 0 || h <= 0 {
		return ui.Rect{}
	}
	x0, y0 := clampRange(r.X, 0, w), clampRange(r.Y, 0, h)
	x1, y1 := clampRange(r.X+r.W, x0, w), clampRange(r.Y+r.H, y0, h)
	rw, rh := max(x1-x0, min(1, w-x0)), max(y1-y0, min(1, h-y0))
	return ui.Rect{X: x0 / w, Y: y0 / h, W: rw / w, H: rh / h}
}

// zoomInsets is how far in from the edges of a layer w by h a clip stands,
// top, right, bottom and left, that shows as win once the layer is scaled by
// s about its middle and then moved by dx and dy: a clip is set in the
// layer's own box, before its transform.
func zoomInsets(win ui.Rect, w, h, s, dx, dy float32) (top, right, bottom, left float32) {
	x0 := w/2 + (win.X-dx-w/2)/s
	x1 := w/2 + (win.X+win.W-dx-w/2)/s
	y0 := h/2 + (win.Y-dy-h/2)/s
	y1 := h/2 + (win.Y+win.H-dy-h/2)/s
	return y0, w - x1, h - y1, x0
}

// zoomFrame is the zoom of one frame of the treemap.
type zoomFrame struct {
	flying bool    // the layer of the tiles is on its way this frame
	in     bool    // into a level, not back out of one
	covers bool    // the tiles show whole: the zoom brings them in, not the page's draw-in
	p      float32 // the spring: from 0, a little past 1 on the way in, to 1
	sweepT float32 // the band of light across a level zoomed into, 0 to 1
	origin ui.Rect // the tile zoomed out of, or about, as shares of the box
	color  ui.Color
}

// zoomStep moves the zoom on by a frame of the treemap in area: a transition
// armed starts once the answer of its level is the one shown, at once where
// changes show at once (still), and is dropped when another level is asked
// for meanwhile.
func (a *app) zoomStep(c *ui.Context, area ui.Element, still bool) zoomFrame {
	z := &a.mapZoom
	asked := a.question()
	if (z.pending || z.active) && (asked != z.targetKey || len(a.steps) != z.targetSteps) {
		z.settle()
	}
	if z.pending && a.data.key == z.targetKey {
		z.pending = false
		if !still {
			z.active, z.startedAt, z.drawKey = true, c.Now(), z.targetKey
			area.Jump("zoom", 0)
			area.Jump("zoom-sweep", 0)
		}
	}
	if z.active && still {
		z.settle()
	}
	f := zoomFrame{in: z.zoomIn, p: 1, sweepT: 1, origin: z.origin, color: z.color}
	if z.active {
		opts, settle := zoomOutSpring, zoomOutSettle
		if z.zoomIn {
			opts, settle = zoomInSpring, zoomInSettle
			f.sweepT = area.AnimateTo("zoom-sweep", 1, ui.Animation{Duration: expandSweepTime, Ease: expandSweepEase})
		}
		f.p = area.Spring("zoom", 1, opts)
		// Done once the spring is as good as there after its time, or rests
		// sooner: a spring at rest asks for no frame to end it in.
		if (c.Now().Sub(z.startedAt) >= settle && math.Abs(float64(f.p-1)) < 0.002) || area.Settled("zoom") {
			f.p = 1
			z.active = false
		}
		f.flying = z.active
	}
	// The tiles a zoom brought in stay whole until the page has drawn itself
	// in, so that they do not fade back to where its wave across them is.
	if z.drawKey != "" && !z.active && !z.pending && (a.drawn >= 1 || z.drawKey != a.data.key) {
		z.drawKey = ""
	}
	f.covers = z.drawKey != "" && z.drawKey == a.data.key && a.data.key == asked
	return f
}

// place sets the layer of the tiles, w by h, where the zoom has it in this
// frame. Into a level, a clip opens from the tile clicked to the whole box
// while what is inside rides in from the tile's side, grows the last of the
// way and clears. Back out of one, the level starts a little nearer, about
// the tile it was entered by, and a little faint: nothing of it is clipped
// but what the scale carries past the box.
func (f zoomFrame) place(layer ui.Element, w, h float32) {
	if !f.flying {
		return
	}
	z := clamp01(f.p)
	k := 1 - z
	box := ui.Rect{W: w, H: h}
	o := ui.Rect{X: f.origin.X * w, Y: f.origin.Y * h, W: f.origin.W * w, H: f.origin.H * h}
	if !f.in {
		scale := 1 + 0.10*k
		dx := (w/2 - (o.X + o.W/2)) * k * 0.18
		dy := (h/2 - (o.Y + o.H/2)) * k * 0.18
		top, right, bottom, left := zoomInsets(box, w, h, scale, dx, dy)
		layer.ClipInset(top, right, bottom, left, innerRadius).
			Scale(scale, scale).Translate(dx, dy).Opacity(0.55 + 0.45*z)
		return
	}
	scale := clampRange(0.88+0.12*f.p, 0.86, 1.015)
	if z >= 0.995 {
		// Unclipped, the last of the spring's overshoot settles.
		if scale != 1 {
			layer.Scale(scale, scale)
		}
		return
	}
	dx := (o.X + o.W/2 - w/2) * k * 0.25
	dy := (o.Y + o.H/2 - h/2) * k * 0.25
	// The clip shows from the tile's own rectangle to the whole box, whatever
	// the ride and the scale do to what is inside it.
	top, right, bottom, left := zoomInsets(lerpRect(o, box, z), w, h, scale, dx, dy)
	layer.ClipInset(top, right, bottom, left, innerRadius*k).Scale(scale, scale).Translate(dx, dy)
	if z < 0.94 {
		if sigma := k * 2.5; sigma > 0.15 {
			layer.Blur(sigma)
		}
	}
}

// sweeps reports whether the band of light is on its way across the level
// zoomed into.
func (f zoomFrame) sweeps() bool {
	return f.flying && f.in && f.sweepT > 0.01 && f.sweepT < 0.99
}

// glassSweep is a diagonal band of light in color over the element it is
// built in, t of the way across it: brightest midway, gone at either end.
func glassSweep(c *ui.Context, key any, color ui.Color, t float32) ui.Element {
	l := lookOf(c.Theme())
	white := ui.RGB(255, 255, 255)
	return ui.Box(c.Key(key)).Absolute().Top(0).Left(0).Right(0).Bottom(0).PassThrough().Draw(func(p *ui.Painter, r ui.Rect) {
		alpha := float32(math.Sin(math.Pi*float64(t))) * 0.48
		if l.dark {
			alpha *= 0.85
		}
		bandW := r.W * 0.42
		skew := r.H * 0.36
		cx := r.X - bandW + (r.W+bandW*2+skew)*t
		var path ui.Path
		path.MoveTo(cx-bandW/2, r.Y)
		path.LineTo(cx+bandW/2, r.Y)
		path.LineTo(cx+bandW/2-skew, r.Y+r.H)
		path.LineTo(cx-bandW/2-skew, r.Y+r.H)
		path.Close()
		beam := color.Mix(white, 0.62)
		p.FillPathGradient(&path, ui.LinearGradient{
			Angle: 112,
			Stops: []ui.GradientStop{
				{Color: beam.Alpha(0), At: 0},
				{Color: color.Alpha(alpha * 0.6), At: 0.32},
				{Color: white.Alpha(alpha), At: 0.50},
				{Color: color.Alpha(alpha * 0.45), At: 0.68},
				{Color: beam.Alpha(0), At: 1},
			},
		})
	})
}

func mapTileID(it *mapItem) string {
	if it.Rest > 0 {
		if it.Proxied {
			return "p:rest"
		}
		return "d:rest"
	}
	if it.Proxied {
		return "p:" + it.Key
	}
	return "d:" + it.Key
}

func mapFocusID(key string, proxied bool) string {
	if proxied {
		return "p:" + key
	}
	return "d:" + key
}

func majorKindOf(m *mapData) int {
	if m.sums[1] > m.sums[0] {
		return 1
	}
	return 0
}

// mapFitKeepTop works like mapFit, except it never collapses a kind's sole
// dominant named tile into an anonymous "其他" bucket just because a tiny tail
// falls under mapThin.
func mapFitKeepTop(m *mapData, per float64, major int, w, h float32) (tiles [2][]mapItem, rects [2][]ui.Rect) {
	most := [2]int{mapTilesMost, mapTilesMost}
	for range 2 * mapTilesMost {
		tiles = [2][]mapItem{mapTiles(m.kinds[0], m.rest[0], per, most[0]), mapTiles(m.kinds[1], m.rest[1], per, most[1])}
		rects[major], rects[1-major] = mapPlaces(tiles[major], tiles[1-major], w, h)
		thin := false
		for k := range tiles {
			named := len(tiles[k])
			if named > 0 && tiles[k][named-1].Rest > 0 {
				named--
			}
			for i, r := range rects[k] {
				tw, th := r.W-mapGap, r.H-mapGap
				switch {
				case named == 0:
					continue
				case i >= named && (min(tw, th) >= mapThin || named == 1):
					continue
				case i < named && tw >= tileNamedW && th >= tileNamedH:
					continue
				}
				next := min(i, named-1)
				if next == 0 && named >= 1 && i > 0 {
					next = 1
				}
				if next == most[k] {
					continue
				}
				most[k], thin = next, true
				break
			}
		}
		if !thin {
			break
		}
	}
	return tiles, rects
}

// elasticStretchRects applies a monotone piecewise-linear rubber-sheet stretch
// in the unshifted [0, W] x [0, H] coordinate space so that focused rect
// rects[fk][fi] expands in place to at least targetShare of W*H while
// preserving every tile's exact quadrant, zero overlap, and exact total area.
func elasticStretchRects(base [2][]ui.Rect, fk, fi int, w, h, targetShare float32) [2][]ui.Rect {
	const half = mapGap / 2
	W, H := w+mapGap, h+mapGap
	f := base[fk][fi]
	fx0, fy0 := f.X+half, f.Y+half
	fw, fh := f.W, f.H
	curShare := (fw * fh) / (W * H)
	if curShare >= targetShare || fw <= 0 || fh <= 0 {
		return base
	}

	targetArea := targetShare * W * H
	aspect := clampRange((fw/max(fh, 1))*0.45+1.48*0.55, 1.15, 1.85)
	tw := min(W*0.76, max(fw, float32(math.Sqrt(float64(targetArea*aspect)))))
	th := min(H*0.78, max(fh, targetArea/max(tw, 1)))
	tw = min(W*0.76, max(tw, targetArea/max(th, 1)))

	leftM, rightM := fx0, W-(fx0+fw)
	topM, botM := fy0, H-(fy0+fh)
	hSlack, vSlack := max(0, W-tw), max(0, H-th)
	hSum, vSum := leftM+rightM, topM+botM

	tx0 := hSlack / 2
	if hSum > 1e-3 {
		tx0 = hSlack * (leftM / hSum)
	}
	ty0 := vSlack / 2
	if vSum > 1e-3 {
		ty0 = vSlack * (topM / vSum)
	}
	if leftM > 1 && rightM > 1 && hSlack >= 72 {
		tx0 = clampRange(tx0, 36, hSlack-36)
	}
	if topM > 1 && botM > 1 && vSlack >= 56 {
		ty0 = clampRange(ty0, 28, vSlack-28)
	}
	tx1, ty1 := tx0+tw, ty0+th

	map1D := func(v, a0, a1, b0, b1, L float32) float32 {
		if v <= a0 {
			if a0 > 1e-4 {
				return (v / a0) * b0
			}
			return b0
		}
		if v >= a1 {
			if L-a1 > 1e-4 {
				return b1 + ((v-a1)/(L-a1))*(L-b1)
			}
			return b1
		}
		return b0 + ((v-a0)/max(a1-a0, 1e-4))*(b1-b0)
	}

	var out [2][]ui.Rect
	for k := range base {
		if len(base[k]) == 0 {
			continue
		}
		out[k] = make([]ui.Rect, len(base[k]))
		for i, r := range base[k] {
			rx0, ry0 := r.X+half, r.Y+half
			rx1, ry1 := rx0+r.W, ry0+r.H
			nx0 := map1D(rx0, fx0, fx0+fw, tx0, tx1, W)
			nx1 := map1D(rx1, fx0, fx0+fw, tx0, tx1, W)
			ny0 := map1D(ry0, fy0, fy0+fh, ty0, ty1, H)
			ny1 := map1D(ry1, fy0, fy0+fh, ty0, ty1, H)
			out[k][i] = ui.Rect{X: nx0 - half, Y: ny0 - half, W: nx1 - nx0, H: ny1 - ny0}
		}
	}
	return out
}

func clampRange(v, lo, hi float32) float32 { return min(max(v, lo), hi) }

// mapFitFocus lays out m in a box w by h. When active and the focused item is
// present among the base tiles, its rectangle is stretched in place via
// elasticStretchRects so it occupies at least expandTargetShare of the box
// without reordering or teleporting any tile; all Bytes stay honest.
func mapFitFocus(m *mapData, focusKey string, focusProxied, active bool, w, h float32) (tiles [2][]mapItem, rects [2][]ui.Rect, fk, fi int) {
	fk, fi = -1, -1
	whole := m.whole()
	if whole <= 0 {
		return tiles, rects, -1, -1
	}
	per := float64(w) * float64(h) / float64(whole)
	tiles, rects = mapFitKeepTop(m, per, majorKindOf(m), w, h)
	if !active {
		return tiles, rects, -1, -1
	}
	k := 1
	if focusProxied {
		k = 0
	}
	for i := range tiles[k] {
		if tiles[k][i].Rest == 0 && tiles[k][i].Key == focusKey {
			fk, fi = k, i
			break
		}
	}
	if fk < 0 {
		return tiles, rects, -1, -1
	}
	rects = elasticStretchRects(rects, fk, fi, w, h, expandTargetShare)
	return tiles, rects, fk, fi
}

func lerpRect(a, b ui.Rect, t float32) ui.Rect {
	return ui.Rect{
		X: a.X + (b.X-a.X)*t,
		Y: a.Y + (b.Y-a.Y)*t,
		W: a.W + (b.W-a.W)*t,
		H: a.H + (b.H-a.H)*t,
	}
}

// loadMapSub fetches the child dimension rows for the currently expanded tile
// off the UI thread (or inline in tests) and publishes them once ready.
func (a *app) loadMapSub() {
	exp := &a.mapExp
	if !exp.active || exp.loading {
		return
	}
	want := exp.wantKey()
	if exp.loadedKey == want && exp.subAt.Equal(a.data.at) {
		return
	}
	if a.data.key != a.question() {
		return
	}
	exp.loading = true
	st := a.st
	parentDim := a.data.by
	parentKey := exp.key
	subDim := exp.subDim
	dataAt := a.data.at

	where := make(map[store.Dim]string, len(a.data.rankFilter.Where)+1)
	for k, v := range a.data.rankFilter.Where {
		where[k] = v
	}
	where[parentDim] = parentKey
	kinds := []tally.Kind{tally.Direct, tally.Reject}
	if exp.proxied {
		kinds = []tally.Kind{tally.Proxy}
	}
	f := store.Filter{
		From:  a.data.rankFilter.From,
		To:    a.data.rankFilter.To,
		Where: where,
		Kinds: kinds,
	}
	answer := func() {
		rows, err := st.Top(f, subDim, rankLimit+1)
		var sub *mapData
		var count int
		if err == nil {
			if len(rows) > rankLimit {
				rows = rows[:rankLimit]
			}
			count = len(rows)
			sub = mapOf(subDim, rows, [2]int64{}, [2]int{})
		}
		a.update(func() {
			a.mapExp.loading = false
			if a.mapExp.wantKey() != want {
				return
			}
			a.mapExp.loadedKey = want
			a.mapExp.subAt = dataAt
			if err == nil {
				a.mapExp.sub = sub
				a.mapExp.subCount = count
			}
		})
	}
	if a.inline {
		answer()
	} else {
		go answer()
	}
}

// rankMapResult is what a frame of rankTreemap reports back to rankMap.
type rankMapResult struct {
	clicked   *mapItem // a non-expanded tile was clicked (sibling or normal)
	subClick  *mapItem // a nested child tile inside the expanded container was clicked
	openFull  bool     // the expanded container's "明细" button was clicked
	collapsed bool     // user requested collapse (header, close button, right-click)
	stepDelta int      // -1 / +1 when user clicked previous / next stepper
	lined     []string // hero tiles eligible for sparklines

	// Where a zoom into the level below starts from, as shares 0..1 of the
	// treemap's box, and in which color: the child tile clicked, and the
	// expanded container its "明细" button belongs to.
	subRect    ui.Rect
	subColor   ui.Color
	focusRect  ui.Rect
	focusColor ui.Color
}

// rankTreemap renders the ranking treemap with Scheme C topology-preserving
// elastic stretch, monochrome sibling recede, Default Fluid Spring physics,
// ClipInset unfold, optical de-blur, and a diagonal specular glass sweep.
func (a *app) rankTreemap(c *ui.Context, area ui.Element, m *mapData, lines map[string][]int64, w, h float32) rankMapResult {
	var res rankMapResult
	if b := area.Bounds(); b.W > 0 && b.H > 0 {
		w, h = b.W, b.H
	} else {
		c.Invalidate()
	}
	whole := m.whole()
	if whole <= 0 {
		return res
	}

	exp := &a.mapExp
	tiles, rects, fk, fi := mapFitFocus(m, exp.key, exp.proxied, exp.active, w, h)
	hasFocus := fk >= 0 && fi >= 0

	// Record visible expandable tiles in visual order for ← / → stepping.
	major := majorKindOf(m)
	exp.order = exp.order[:0]
	for _, k := range [2]int{major, 1 - major} {
		for i := range tiles[k] {
			if tiles[k][i].Rest == 0 {
				exp.order = append(exp.order, expandTarget{key: tiles[k][i].Key, proxied: tiles[k][i].Proxied})
			}
		}
	}

	// Drive real damped harmonic spring whenever focus state changes.
	curState := ""
	if hasFocus {
		curState = mapFocusID(exp.key, exp.proxied)
	}
	still := a.still(c)
	if curState != exp.animState {
		wasOpen := exp.animState != ""
		if len(exp.lastRects) > 0 && !still {
			exp.fromRects = make(map[string]ui.Rect, len(exp.lastRects))
			for id, r := range exp.lastRects {
				exp.fromRects[id] = r
			}
			startP := float32(0)
			if wasOpen && hasFocus {
				startP = 0.12
			}
			area.Jump("expand", startP)
		} else {
			exp.fromRects = nil
		}
		if hasFocus && !still {
			area.Jump("sweep", 0)
		}
		exp.opening = hasFocus
		exp.animState = curState
		exp.animStart = c.Now()
	}

	springP := float32(1)
	if !still && len(exp.fromRects) > 0 {
		opts, settle := expandCloseSpring, expandCloseSettle
		if exp.opening {
			opts, settle = expandOpenSpring, expandOpenSettle
		}
		springP = area.Spring("expand", 1, opts)
		if c.Now().Sub(exp.animStart) >= settle && math.Abs(float64(springP-1)) < 0.002 {
			springP = 1
			exp.fromRects = nil
		}
	}
	clampedP := clamp01(springP)

	sweepT := float32(1)
	if hasFocus && !still {
		sweepT = area.AnimateTo("sweep", 1, ui.Animation{Duration: expandSweepTime, Ease: expandSweepEase})
	}

	// Smoothly animate sibling monochrome dimming in on open, out on collapse.
	dimMix := float32(0)
	switch {
	case hasFocus:
		dimMix = clampedP
	case len(exp.fromRects) > 0:
		dimMix = 1 - clampedP
	}

	// A zoom between levels brings the tiles in as one: they do not fade in
	// one after another under it as well.
	zoom := a.zoomStep(c, area, still)
	t := a.drawn
	if zoom.covers {
		t = 1
	}
	n := len(tiles[0]) + len(tiles[1])
	nextLast := make(map[string]ui.Rect, n)

	interp := func(id string, target ui.Rect) (cur ui.Rect, from ui.Rect, hasFrom bool) {
		nt := ui.Rect{X: target.X / w, Y: target.Y / h, W: target.W / w, H: target.H / h}
		nr := nt
		if len(exp.fromRects) > 0 {
			if fr, ok := exp.fromRects[id]; ok {
				hasFrom = true
				from = ui.Rect{X: fr.X * w, Y: fr.Y * h, W: fr.W * w, H: fr.H * h}
				// Slight overshoot clamping keeps rubber-sheet edges inside bounds.
				nr = lerpRect(fr, nt, clampRange(springP, 0, 1.015))
			}
		}
		nextLast[id] = nr
		cur = ui.Rect{X: nr.X * w, Y: nr.Y * h, W: nr.W * w, H: nr.H * h}
		return cur, from, hasFrom
	}

	area.Children(func() {
		// The tiles stand in a layer of their own, as large as the area and
		// there in every frame, which a zoom clips, moves and scales as one.
		layer := ui.Box(c.Key("zoom-layer")).Fill()
		zoom.place(layer, w, h)
		layer.Children(func() {
			at := 0
			var focusItem *mapItem
			var focusCur, focusTarget ui.Rect
			for _, k := range [2]int{major, 1 - major} {
				if len(rects[k]) != len(tiles[k]) {
					continue
				}
				for i := range tiles[k] {
					it := &tiles[k][i]
					tr := rects[k][i]
					cur, _, _ := interp(mapTileID(it), tr)
					if hasFocus && k == fk && i == fi {
						focusItem, focusCur, focusTarget = it, cur, tr
						at++
						continue
					}
					shown := stagger(t, at, n, 0.45)
					// Lock sibling typography tier to its destination rect so text
					// never jumps size mid-flight while the rubber-sheet stretches.
					opts := mapTileOpts{
						dimMix: dimMix,
						tierW:  tr.W - mapGap,
						tierH:  tr.H - mapGap,
					}
					hit, rclick, line := a.mapTileEx(c, it, cur, i, len(tiles[k]), whole, lines, w, h, shown, opts)
					if hit {
						res.clicked = it
					}
					if rclick && hasFocus {
						res.collapsed = true
					}
					if line {
						res.lined = append(res.lined, it.Key)
					}
					at++
				}
			}
			if focusItem != nil {
				subHit, subAt, openFull, collapsed, stepDelta := a.expandedTile(
					c, focusItem, focusCur, focusTarget, whole, w, h, springP, sweepT, len(exp.order) > 1,
				)
				l := lookOf(c.Theme())
				res.focusRect = normRect(focusTarget, w, h)
				res.focusColor = a.nodeColor(l, focusItem.Node, focusItem.Proxied)
				if subHit != nil {
					res.subClick = subHit
					res.subRect = normRect(subAt, w, h)
					res.subColor = a.nodeColor(l, subHit.Node, subHit.Proxied)
				}
				if openFull {
					res.openFull = true
				}
				if collapsed {
					res.collapsed = true
				}
				if stepDelta != 0 {
					res.stepDelta = stepDelta
				}
			}
			if zoom.sweeps() {
				glassSweep(c, "zoom-sweep", zoom.color, zoom.sweepT).ZIndex(20)
			}
		})
	})
	exp.lastRects = nextLast
	return res
}

// expandedTile renders the focused parent tile at its final target size
// (eliminating inner text reflow) and unfolds it from curRect via GPU
// ClipInset, subtle spring overshoot scale, optical de-blur, a luminous
// double-rim + top accent beam, and a diagonal specular glass sweep. Of a
// child tile clicked it tells where it stands (subAt), in the treemap's box.
func (a *app) expandedTile(c *ui.Context, it *mapItem, cur, target ui.Rect, whole int64, w, h, springP, sweepT float32, canStep bool) (subClicked *mapItem, subAt ui.Rect, openFull, collapsed bool, stepDelta int) {
	l := lookOf(c.Theme())
	exp := &a.mapExp
	color := a.nodeColor(l, it.Node, it.Proxied)
	hi := color.Mix(ui.RGB(255, 255, 255), 0.45)
	iconInk := color.Mix(l.ink, 0.22)
	if l.dark {
		iconInk = color.Mix(l.ink, 0.55)
	}
	bytes, share := formatBytes(it.Bytes), formatShare(it.Bytes, whole)
	tw, th := target.W-mapGap, target.H-mapGap
	clamped := clamp01(springP)

	const (
		headerH     = 38
		accentH     = 3
		innerPad    = 7
		frameBorder = 2
		frameRad    = innerRadius + 2
	)
	// Where the child tiles' area starts in the treemap's box: inside the
	// cell's half gap, the frame's border, the beam, the bar with the rule
	// under it, and the body's padding.
	bodyX := target.X + mapGap/2 + frameBorder + innerPad
	bodyY := target.Y + mapGap/2 + frameBorder + accentH + headerH + 1 + innerPad

	// Position at final target rect so nested sub-tiles never reflow; unfold
	// smoothly from cur rect via GPU ClipInset + subtle center ride + spring zoom.
	cell := ui.Box(c.Key(mapTileID(it))).Absolute().
		LeftPercent(100 * target.X / w).TopPercent(100 * target.Y / h).
		WidthPercent(100 * target.W / w).HeightPercent(100 * target.H / h).
		Padding(mapGap / 2).ZIndex(10)

	if clamped < 0.995 {
		topIn := clampRange(cur.Y-target.Y, 0, max(target.H-8, 0))
		leftIn := clampRange(cur.X-target.X, 0, max(target.W-8, 0))
		rightIn := clampRange((target.X+target.W)-(cur.X+cur.W), 0, max(target.W-leftIn-8, 0))
		bottomIn := clampRange((target.Y+target.H)-(cur.Y+cur.H), 0, max(target.H-topIn-8, 0))
		cell.ClipInset(topIn, rightIn, bottomIn, leftIn, frameRad)
		curCx, curCy := cur.X+cur.W/2, cur.Y+cur.H/2
		toCx, toCy := target.X+target.W/2, target.Y+target.H/2
		rideX := (curCx - toCx) * (1 - clamped) * 0.28
		rideY := (curCy - toCy) * (1 - clamped) * 0.28
		zoom := 0.95 + 0.05*springP
		cell.Translate(rideX, rideY).Scale(zoom, zoom)
	} else if springP != 1 {
		// Preserve gentle spring overshoot settle once unclipped!
		zoom := 0.95 + 0.05*springP
		cell.Scale(zoom, zoom)
	}

	cell.Children(func() {
		white := ui.RGB(255, 255, 255)
		bg := l.surface.Mix(color, 0.055)
		rim := color
		glowA, haloA := float32(0.32), float32(0.18)
		if l.dark {
			bg = l.surface.Mix(color, 0.13)
			rim = color.Mix(white, 0.16)
			glowA, haloA = 0.46, 0.26
		}
		frame := ui.Column(c.Key("expanded")).Fill().Radius(frameRad).Clip().
			Background(bg).
			Border(frameBorder, rim).
			Shadow(0, 14, 34, -2, color.Alpha(glowA)).
			Shadow(0, 0, 0, 2.5, color.Alpha(haloA)).
			InsetShadow(0, 1.5, 0, 0, white.Alpha(boolf(!l.dark, 0.65)+boolf(l.dark, 0.24))).
			Label(it.Name + " 已展开，" + bytes + "，占 " + share)
		if frame.RightClicked() {
			collapsed = true
		}
		frame.Children(func() {
			// Luminous 3px specular accent beam across the top rim.
			ui.Box(c.Key("accent")).Height(accentH).Draw(func(p *ui.Painter, r ui.Rect) {
				p.FillGradient(r, ui.LinearGradient{
					Angle: 90,
					Stops: []ui.GradientStop{
						{Color: color.Alpha(0), At: 0},
						{Color: color.Alpha(0.95), At: 0.22},
						{Color: hi, At: 0.50},
						{Color: color.Alpha(0.95), At: 0.78},
						{Color: color.Alpha(0), At: 1},
					},
				}, 0)
			})

			// Header with subtle node-colored top wash, honest share badge,
			// previous/next steppers, full drill-down link, and close button.
			ui.Row(c.Key("bar")).Height(headerH).Padding(0, 8, 0, 12).Gap(6).AlignItems(ui.Center).
				LinearGradient(ui.LinearGradient{Angle: 180, From: color.Alpha(0.11), To: color.Alpha(0)}).
				Children(func() {
					head := ui.ButtonBase(c.Key("head")).Grow(1).Basis(0).MinWidth(0).Height(headerH - 6).
						Radius(7).Padding(0, 5).Row().Gap(7).AlignItems(ui.Center).
						Label("收起 " + it.Name).Tooltip("点击收起，恢复全部比例")
					if head.Hovered() {
						head.Background(l.hover)
					}
					if head.Clicked() || head.RightClicked() {
						collapsed = true
					}
					head.Children(func() {
						if it.Icon != nil {
							ui.Icon(c, it.Icon).Size(15, 15).Shrink(0).TextColor(iconInk)
						} else {
							glowDot(c, color)
						}
						ui.Text(c, it.Name).FontSize(13.5).FontWeight(600).SingleLine().TruncateMiddle().Shrink(1).MinWidth(0)
						// Honest global share pill so magnified area never misleads.
						ui.Box(c).Padding(2, 7).Radius(99).Shrink(0).Background(color.Alpha(0.15)).Children(func() {
							num(c, "占 "+share).FontSize(11).FontWeight(600).TextColor(iconInk)
						})
						num(c, bytes).FontSize(11.5).TextColor(l.mute).NoWrap()
						if tw >= 430 && exp.sub != nil && exp.subCount > 0 {
							note(c, fmt.Sprintf("· %d 个%s", exp.subCount, dimNames[exp.subDim])).FontSize(11).NoWrap()
						}
					})

					if canStep && tw >= 320 {
						prevBtn := ui.ButtonBase(c.Key("prev")).Size(24, 24).Radius(12).Center().Shrink(0).
							Label("上一个").Tooltip("上一个 (←)")
						if prevBtn.Hovered() {
							prevBtn.Background(l.hover)
						}
						if prevBtn.Clicked() {
							stepDelta = -1
						}
						prevBtn.Children(func() {
							ic := l.mute
							if prevBtn.Hovered() {
								ic = l.ink
							}
							ui.Icon(c, iconChevronLeft).Size(12, 12).TextColor(ic)
						})

						nextBtn := ui.ButtonBase(c.Key("next")).Size(24, 24).Radius(12).Center().Shrink(0).
							Label("下一个").Tooltip("下一个 (→)")
						if nextBtn.Hovered() {
							nextBtn.Background(l.hover)
						}
						if nextBtn.Clicked() {
							stepDelta = 1
						}
						nextBtn.Children(func() {
							ic := l.mute
							if nextBtn.Hovered() {
								ic = l.ink
							}
							ui.Icon(c, iconChevronRight).Size(12, 12).TextColor(ic)
						})
					}

					detail := ui.ButtonBase(c.Key("detail")).Height(24).Padding(0, 7, 0, 8).Radius(12).
						Row().Gap(2).AlignItems(ui.Center).Shrink(0).
						Label("查看 " + it.Name + " 的明细").Tooltip("进入 " + it.Name + " 的完整明细页")
					if detail.Hovered() {
						detail.Background(l.hover)
					}
					if detail.Clicked() {
						openFull = true
					}
					detail.Children(func() {
						ui.Text(c, "明细").FontSize(11.5).FontWeight(500).TextColor(iconInk).NoWrap()
						ui.Icon(c, iconChevronRight).Size(11, 11).TextColor(iconInk)
					})

					closeBtn := ui.ButtonBase(c.Key("close")).Size(24, 24).Radius(12).Center().Shrink(0).
						Background(l.faint).
						Label("收起").Tooltip("收起 (Esc)")
					if closeBtn.Hovered() {
						closeBtn.Background(l.hover)
					}
					if closeBtn.Clicked() {
						collapsed = true
					}
					closeBtn.Children(func() {
						ic := l.mute
						if closeBtn.Hovered() {
							ic = l.ink
						}
						ui.Icon(c, iconClose).Size(12, 12).TextColor(ic)
					})
				})
			ui.Box(c).Height(1).Background(l.line)

			// Body: nested treemap of the child dimension, crystallizing out of
			// soft optical blur as the spring unfolds.
			body := ui.Box(c.Key("body")).Grow(1).Basis(0).Padding(innerPad)
			if clamped < 0.96 {
				if sigma := (1 - clamped) * 3.5; sigma > 0.15 {
					body.Blur(sigma)
				}
			}
			body.Children(func() {
				switch {
				case exp.sub == nil && exp.loading:
					ui.Row(c).Fill().Center().Gap(8).Children(func() {
						ui.Spinner(c).Label("正在读取" + dimNames[exp.subDim])
						note(c, "正在读取"+dimNames[exp.subDim]+"…").FontSize(12)
					})
				case exp.sub == nil || exp.sub.whole() == 0:
					ui.Box(c).Fill().Center().Children(func() {
						note(c, "没有更细的记录").FontSize(12)
					})
				default:
					subArea := ui.Box(c.Key("sub")).Fill()
					estW := max(tw-2*innerPad-2*frameBorder, 120)
					estH := max(th-headerH-accentH-2*innerPad-2*frameBorder-1, 80)
					hit, at, rclick := a.treemapInner(c, subArea, exp.sub, it.Name, estW, estH, clamped)
					if hit != nil {
						subClicked = hit
						subAt = ui.Rect{X: bodyX + at.X, Y: bodyY + at.Y, W: at.W, H: at.H}
					}
					if rclick {
						collapsed = true
					}
				}
			})

			// Diagonal specular glass sweep washing across the newly opened glass.
			if sweepT > 0.01 && sweepT < 0.99 {
				glassSweep(c, "sweep", color, sweepT)
			}
		})
	})
	return subClicked, subAt, openFull, collapsed, stepDelta
}

// treemapInner lays out and renders the nested child tiles inside an expanded
// parent container with subtle staggered optical entrance. Of a tile clicked
// it tells its place in the area (at), the half gaps around it included.
func (a *app) treemapInner(c *ui.Context, area ui.Element, m *mapData, parentName string, w, h, progress float32) (clicked *mapItem, at ui.Rect, rightClicked bool) {
	if b := area.Bounds(); b.W > 0 && b.H > 0 {
		w, h = b.W, b.H
	}
	whole := m.whole()
	if whole <= 0 || w <= 0 || h <= 0 {
		return nil, ui.Rect{}, false
	}
	per := float64(w) * float64(h) / float64(whole)
	major := majorKindOf(m)
	tiles, rects := mapFitKeepTop(m, per, major, w, h)
	n := len(tiles[0]) + len(tiles[1])
	area.Children(func() {
		seq := 0
		for _, k := range [2]int{major, 1 - major} {
			if len(rects[k]) != len(tiles[k]) {
				continue
			}
			for i := range tiles[k] {
				it := &tiles[k][i]
				st := stagger(progress, seq, n, 0.35)
				opts := mapTileOpts{
					parentName: parentName,
					slideY:     (1 - st) * 6,
				}
				hit, rc, _ := a.mapTileEx(c, it, rects[k][i], i, len(tiles[k]), whole, nil, w, h, st, opts)
				if hit {
					clicked, at = it, rects[k][i]
				}
				if rc {
					rightClicked = true
				}
				seq++
			}
		}
	})
	return clicked, at, rightClicked
}
