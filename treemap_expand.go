package main

import (
	"fmt"
	"maps"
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
//
// A tile inside an expanded container expands in place in its turn, the same
// way and on the same page (In-Place Nested Elastic Expansion):
//
//   - The tiles expanded are a stack of levels (mapExpand.frames): the tile of
//     the treemap, the tile expanded inside it, and so on down the dimensions
//     left to look into. Nothing is chosen on the way: a.steps stays as it is.
//   - Two containers show at the most, however deep the stack: the outer one,
//     which keeps its place among the treemap's receded tiles, and one nested
//     in its body, among the receded tiles of its own level.
//   - With a tile expanded inside it the outer container takes more of the
//     treemap (expandNestedOuterShare). It grows there on the spring, and
//     shrinks back the same way: it is the same container, so it is not
//     clipped, blurred or swept anew.
//   - Deeper than two levels the outer container shows the level above the
//     deepest: its header is the way back up, a trail of the levels above,
//     and its body the names of the last of them, the deepest expanded
//     among them.
//   - Only a container's "明细" button leaves the page, for the full page of
//     its name, on the Zoomable Treemap transition below.

const (
	// expandTargetShare is the minimum share of the treemap area given to an
	// expanded tile so even a small tile (e.g. 2%) shows readable sub-tiles.
	expandTargetShare = 0.56
	// expandNestedOuterShare is what the expanded tile takes of the treemap
	// once a tile inside it is expanded in its turn: the room two containers
	// need, with the treemap's other tiles still in sight round them.
	expandNestedOuterShare = 0.74
	// expandInnerTargetShare is the least share of the outer container's
	// body given to the tile expanded inside it.
	expandInnerTargetShare = 0.64
	// expandFillShare is nearly the whole of a body: what the tile a level
	// was stepped back out of starts from, as its names filled the body.
	expandFillShare = 0.93

	expandSweepTime = 520 * time.Millisecond
	// expandEnterTime is how long the names of another level take to show
	// in a body whose container stays as it is.
	expandEnterTime = 260 * time.Millisecond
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

// expandLevel is a tile expanded in place: a name of a dimension, and the
// names of the next dimension that show inside it.
type expandLevel struct {
	dim     store.Dim // the dimension the tile is a name of
	key     string    // raw Name of the expanded tile (mapItem.Key)
	name    string    // as it shows (displayName)
	proxied bool      // distinguishes proxied vs direct tile of a mixed name

	subDim    store.Dim // the dimension that shows inside it
	sub       *mapData
	subCount  int
	subAt     time.Time // data.at when sub was loaded
	loading   bool
	loadedKey string
}

func newExpandLevel(dim store.Dim, key string, proxied bool, subDim store.Dim) expandLevel {
	return expandLevel{dim: dim, key: key, name: displayName(dim, key), proxied: proxied, subDim: subDim}
}

// expandAnim is the motion of one elastic layer of tiles: the treemap's own
// (outer), or the body of its expanded container (inner).
type expandAnim struct {
	// animState is the tile expanded in the layer and how much of the layer
	// it takes ("" with none): a change of it starts the spring. focusID is
	// the tile alone: only a change of it unfolds a container anew.
	animState string
	focusID   string
	animStart time.Time
	opening   bool // on the spring that overshoots, not the one that returns
	// unfold is that the transition under way opened another container; else
	// the one that was open only takes more of the layer, or less.
	unfold bool
	// settleIn is set for a layer that starts with the tile to expand filling
	// it: its container is that tile, settling into its place, and is not
	// unfolded. The transition that starts then takes it.
	settleIn bool
	// prevFocus is the tile that was expanded before the transition under
	// way, and dimFrom how far the other tiles had receded then (dimNow is
	// that of the last frame).
	prevFocus string
	dimFrom   float32
	dimNow    float32

	fromRects map[string]ui.Rect // normalized 0..1 rects at transition start
	lastRects map[string]ui.Rect // normalized 0..1 rects from last frame
	spare     map[string]ui.Rect // the map of the frame before, to fill again
	// order lists currently visible expandable tiles for ← / → stepping.
	order []expandTarget
}

// mapExpand holds the in-place expansion state of the ranking treemap: the
// levels expanded, the outermost first, and the motion of the two layers of
// tiles that show them.
type mapExpand struct {
	contextKey string // data key + search query; a change resets expansion
	// frames are the tiles expanded: none (depth 0), a tile of the treemap
	// (1), a tile inside it (2), and so on down the dimensions left.
	frames []expandLevel

	outer expandAnim // the treemap's own tiles, frames[0] expanded among them
	inner expandAnim // the outer container's body, the deepest level expanded in it
	// innerContext is the level whose names the body shows, by its wantKey:
	// the names of another level are other tiles, and start their own motion.
	innerContext string

	// leafRects is where the tiles in the nested container's body stood in
	// the last frame, as shares of the outer body, and leafContext the level
	// they are the names of: expanded one level deeper, they are the outer
	// body's tiles, and go on from where they stood.
	leafRects   map[string]ui.Rect
	leafContext string
	// seedFill is set on stepping back up from three levels or deeper: the
	// names the body showed are those of the tile it expands now, which
	// starts from the whole of the body and settles among its siblings.
	seedFill bool
}

func (e *mapExpand) active() bool { return len(e.frames) > 0 }

// depth is how many tiles are expanded, one inside the other.
func (e *mapExpand) depth() int { return len(e.frames) }

// clear forgets the expansion altogether, its motion too.
func (e *mapExpand) clear() {
	*e = mapExpand{}
}

// resetInner forgets the motion of the outer container's body: the body
// shows another tile's names then, or none.
func (e *mapExpand) resetInner() {
	e.inner = expandAnim{}
	e.innerContext, e.leafRects, e.leafContext, e.seedFill = "", nil, "", false
}

// collapseAll expands no tile any more. The treemap's own motion is kept, so
// that its tiles spring back to their true proportions.
func (e *mapExpand) collapseAll() {
	e.frames = nil
	e.resetInner()
}

// pop collapses the deepest level: back to the level above it, or to no tile
// expanded from the first. Back at one level, the tile inside it springs
// back among its siblings while the outer container gives back the room it
// took for it.
func (e *mapExpand) pop() {
	e.popTo(len(e.frames) - 1)
}

// popTo keeps the n outermost levels, of more.
func (e *mapExpand) popTo(n int) {
	if n < 0 || n >= len(e.frames) {
		return
	}
	if n == 0 {
		e.collapseAll()
		return
	}
	// From three levels or deeper the body showed the names of a level that
	// is the nested container's again; back at one, it shows the same names
	// as with two, and its tiles go on from where they are.
	e.seedFill = n >= 2
	clear(e.frames[n:])
	e.frames = e.frames[:n]
}

func (e *mapExpand) syncContext(ctxKey string) {
	if e.contextKey != ctxKey {
		e.clear()
		e.contextKey = ctxKey
	}
}

// focusTop expands the tile key of the treemap itself, a name of dim with
// subDim inside it, in place of any other: what was expanded inside the
// other goes with it. On the tile that is expanded already it collapses
// what is expanded inside that.
func (e *mapExpand) focusTop(dim store.Dim, key string, proxied bool, subDim store.Dim) {
	if len(e.frames) > 0 {
		if f := &e.frames[0]; f.dim == dim && f.key == key && f.proxied == proxied {
			e.popTo(1)
			return
		}
	}
	e.frames = []expandLevel{newExpandLevel(dim, key, proxied, subDim)}
	e.resetInner()
}

// focusChild expands a tile inside what is expanded: a name of the dimension
// that shows inside the deepest level is a level deeper, and a name of the
// deepest level's own dimension, a sibling of it in the outer body, takes
// its place.
func (e *mapExpand) focusChild(dim store.Dim, key string, proxied bool, subDim store.Dim) {
	n := len(e.frames)
	if n == 0 {
		return
	}
	last := &e.frames[n-1]
	switch {
	case n >= 2 && last.dim == dim:
		if last.key != key || last.proxied != proxied {
			*last = newExpandLevel(dim, key, proxied, subDim)
		}
	case last.subDim == dim:
		e.frames = append(e.frames, newExpandLevel(dim, key, proxied, subDim))
	}
}

// stepIn is the tile delta places after (key, proxied) in order, round its
// ends, and whether it is another.
func stepIn(order []expandTarget, key string, proxied bool, delta int) (expandTarget, bool) {
	n := len(order)
	if n < 2 {
		return expandTarget{}, false
	}
	idx := -1
	for i, t := range order {
		if t.key == key && t.proxied == proxied {
			idx = i
			break
		}
	}
	if idx < 0 {
		return expandTarget{}, false
	}
	next := order[((idx+delta)%n+n)%n]
	return next, next.key != key || next.proxied != proxied
}

// stepTop moves the expansion to the previous (delta < 0) or next (delta > 0)
// tile of the treemap in visual order without collapsing it; what was
// expanded inside the tile left goes with it.
func (e *mapExpand) stepTop(delta int) bool {
	if len(e.frames) == 0 {
		return false
	}
	f := e.frames[0]
	next, ok := stepIn(e.outer.order, f.key, f.proxied, delta)
	if !ok {
		return false
	}
	e.focusTop(f.dim, next.key, next.proxied, f.subDim)
	return true
}

// stepDeepest moves the nested expansion to the previous or next of the
// deepest level's siblings in the outer body.
func (e *mapExpand) stepDeepest(delta int) bool {
	n := len(e.frames)
	if n < 2 {
		return false
	}
	f := e.frames[n-1]
	next, ok := stepIn(e.inner.order, f.key, f.proxied, delta)
	if !ok {
		return false
	}
	e.focusChild(f.dim, next.key, next.proxied, f.subDim)
	return true
}

// step moves the deepest expanded tile to the previous or next of its
// siblings: the nested one with two levels or more, else the treemap's.
func (e *mapExpand) step(delta int) bool {
	if len(e.frames) >= 2 {
		return e.stepDeepest(delta)
	}
	return e.stepTop(delta)
}

// wantKey says what the level idx shows inside it: the data and search it
// is of, how deep it is, the names expanded down to it, and the dimension
// inside. It is "" where no such level is expanded.
func (e *mapExpand) wantKey(idx int) string {
	if idx < 0 || idx >= len(e.frames) {
		return ""
	}
	var b strings.Builder
	b.WriteString(e.contextKey)
	fmt.Fprintf(&b, "\x00%d", idx)
	for i := 0; i <= idx; i++ {
		f := &e.frames[i]
		fmt.Fprintf(&b, "\x00%d\x00%t\x00%s", f.dim, f.proxied, f.key)
	}
	fmt.Fprintf(&b, "\x00%d", e.frames[idx].subDim)
	return b.String()
}

// elasticPass is a frame of an elastic layer of tiles, laid out w by h: how
// far its spring is, and where that has each tile.
type elasticPass struct {
	an     *expandAnim
	w, h   float32
	p      float32 // the spring: from 0, a little past 1 on the way open, to 1
	sweepT float32 // the band of light across a container opened, 0 to 1
	dim    float32 // how far the tiles not expanded have receded, 0 to 1
	moving bool
	next   map[string]ui.Rect
}

// begin moves the layer's motion on by a frame, in area, the element that
// keeps its spring: focusID is the tile expanded in the layer now ("" with
// none), and nested whether a tile is expanded inside that one, which has
// it take more of the layer. A change of either starts the spring from
// where the tiles stood; only another tile unfolds a container, and has the
// light sweep across it. Where changes show at once (still) nothing moves.
func (an *expandAnim) begin(c *ui.Context, area ui.Element, focusID string, nested bool, w, h float32, still bool) elasticPass {
	animKey := ""
	if focusID != "" {
		animKey = focusID + ":1"
		if nested {
			animKey = focusID + ":2"
		}
	}
	if animKey != an.animState {
		wasOpen := an.animState != ""
		another := focusID != an.focusID
		// A container whose tile filled the layer is that tile settling into
		// its place among the others: nothing of it unfolds.
		unfolds := another && !an.settleIn
		an.settleIn = false
		if len(an.lastRects) > 0 && !still {
			an.fromRects = maps.Clone(an.lastRects)
			// From one tile to another the spring is under way already.
			startP := float32(0)
			if wasOpen && focusID != "" && another {
				startP = 0.12
			}
			area.Jump("expand", startP)
		} else {
			an.fromRects = nil
		}
		if focusID != "" && unfolds && !still {
			area.Jump("sweep", 0)
		}
		an.unfold = unfolds
		an.opening = focusID != "" && (unfolds || nested)
		an.prevFocus, an.dimFrom = an.focusID, an.dimNow
		an.animState, an.focusID, an.animStart = animKey, focusID, c.Now()
	}
	if still {
		an.fromRects = nil
	}

	ps := elasticPass{an: an, w: w, h: h, p: 1, sweepT: 1}
	if len(an.fromRects) > 0 {
		opts, settle := expandCloseSpring, expandCloseSettle
		if an.opening {
			opts, settle = expandOpenSpring, expandOpenSettle
		}
		ps.p = area.Spring("expand", 1, opts)
		// Done once the spring is as good as there after its time, or rests
		// sooner: a spring at rest asks for no frame to end it in.
		if (c.Now().Sub(an.animStart) >= settle && math.Abs(float64(ps.p-1)) < 0.002) || area.Settled("expand") {
			ps.p = 1
			an.fromRects = nil
		}
	}
	ps.moving = len(an.fromRects) > 0
	if focusID != "" && !still {
		ps.sweepT = area.AnimateTo("sweep", 1, ui.Animation{Duration: expandSweepTime, Ease: expandSweepEase})
	}

	// The tiles not expanded recede while one is, and come back in color
	// once none is: from as far as they had receded, so that those receded
	// already stay so from one tile to another, and while one grows or shrinks.
	to := float32(0)
	if focusID != "" {
		to = 1
	}
	ps.dim = to
	if ps.moving {
		ps.dim = an.dimFrom + (to-an.dimFrom)*clamp01(ps.p)
	}

	ps.next = an.spare
	if ps.next == nil {
		ps.next = make(map[string]ui.Rect, len(an.lastRects))
	}
	clear(ps.next)
	return ps
}

// place is where the tile id stands in this frame, on its way to target,
// both in the layer's w by h.
func (ps *elasticPass) place(id string, target ui.Rect) ui.Rect {
	nt := ui.Rect{X: target.X / ps.w, Y: target.Y / ps.h, W: target.W / ps.w, H: target.H / ps.h}
	nr := nt
	if fr, ok := ps.an.fromRects[id]; ok {
		// Slight overshoot clamping keeps rubber-sheet edges inside bounds.
		nr = lerpRect(fr, nt, clampRange(ps.p, 0, 1.015))
	}
	ps.next[id] = nr
	return ui.Rect{X: nr.X * ps.w, Y: nr.Y * ps.h, W: nr.W * ps.w, H: nr.H * ps.h}
}

// dimOf is how far the tile id has receded in this frame. The tile that was
// expanded until now was the one in color: it recedes as another opens, and
// stays in color as it collapses among the others coming back.
func (ps *elasticPass) dimOf(id string) float32 {
	if ps.moving && id != "" && id == ps.an.prevFocus {
		if ps.an.focusID == "" {
			return 0
		}
		return clamp01(ps.p)
	}
	return ps.dim
}

// unfolding is how far the container opened in the transition under way has
// unfolded, 0 to 1: 1 once it rests, and for one that only grows or shrinks.
func (ps *elasticPass) unfolding() float32 {
	if !ps.moving || !ps.an.unfold {
		return 1
	}
	return clamp01(ps.p)
}

// end keeps where the tiles stood in this frame for the next.
func (ps *elasticPass) end() {
	ps.an.spare, ps.an.lastRects = ps.an.lastRects, ps.next
	ps.an.dimNow = ps.dim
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

	// The tile grows to most of the box either way and no further, so that
	// the others keep a margin round it: the more of the box, the larger the
	// share asked for. It never shrinks either way: a side that reaches
	// further already, as a tile's across the whole box, stays as it is
	// (pulled in, it would leave the box's edges bare), and the other side
	// grows by what is still missing of the share.
	capW, capH := float32(0.76), float32(0.78)
	if targetShare > capW*capH {
		capW = min(float32(math.Sqrt(float64(targetShare)))+0.03, 0.97)
		capH = min(targetShare/capW+0.02, 0.97)
	}
	mostW, mostH := max(fw, W*capW), max(fh, H*capH)
	targetArea := targetShare * W * H
	aspect := clampRange((fw/max(fh, 1))*0.45+1.48*0.55, 1.15, 1.85)
	tw := clampRange(float32(math.Sqrt(float64(targetArea*aspect))), fw, mostW)
	th := clampRange(targetArea/max(tw, 1), fh, mostH)
	tw = clampRange(targetArea/max(th, 1), fw, mostW)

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

// mapFitBase lays out m in a box w by h with no tile expanded: the tiles of
// each kind, and their places.
func mapFitBase(m *mapData, w, h float32) (tiles [2][]mapItem, rects [2][]ui.Rect) {
	whole := m.whole()
	if whole <= 0 {
		return tiles, rects
	}
	per := float64(w) * float64(h) / float64(whole)
	return mapFitKeepTop(m, per, majorKindOf(m), w, h)
}

// focusSlot is where the tile of the name key stands among tiles, the
// proxied one or the other: -1, -1 where the name has no tile of its own.
func focusSlot(tiles [2][]mapItem, rects [2][]ui.Rect, key string, proxied bool) (fk, fi int) {
	k := 1
	if proxied {
		k = 0
	}
	if len(rects[k]) != len(tiles[k]) {
		return -1, -1
	}
	for i := range tiles[k] {
		if tiles[k][i].Rest == 0 && tiles[k][i].Key == key {
			return k, i
		}
	}
	return -1, -1
}

// mapFitFocus lays out m in a box w by h. When active and the focused item is
// present among the base tiles, its rectangle is stretched in place via
// elasticStretchRects so it occupies at least targetShare of the box without
// reordering or teleporting any tile; all Bytes stay honest. targetShare is
// expandTargetShare for a tile of the treemap, expandNestedOuterShare once a
// tile is expanded inside it, and expandInnerTargetShare for that one.
func mapFitFocus(m *mapData, focusKey string, focusProxied, active bool, targetShare, w, h float32) (tiles [2][]mapItem, rects [2][]ui.Rect, fk, fi int) {
	tiles, rects = mapFitBase(m, w, h)
	if !active {
		return tiles, rects, -1, -1
	}
	if fk, fi = focusSlot(tiles, rects, focusKey, focusProxied); fk < 0 {
		return tiles, rects, -1, -1
	}
	return tiles, elasticStretchRects(rects, fk, fi, w, h, targetShare), fk, fi
}

// normRects is the places rects of tiles, of a box w by h, as shares of the
// box, by the tiles' ids.
func normRects(tiles [2][]mapItem, rects [2][]ui.Rect, w, h float32) map[string]ui.Rect {
	out := make(map[string]ui.Rect, len(tiles[0])+len(tiles[1]))
	for k := range tiles {
		if len(rects[k]) != len(tiles[k]) {
			continue
		}
		for i := range tiles[k] {
			r := rects[k][i]
			out[mapTileID(&tiles[k][i])] = ui.Rect{X: r.X / w, Y: r.Y / h, W: r.W / w, H: r.H / h}
		}
	}
	return out
}

// expandOrder lists the tiles that can be expanded in visual order, the kind
// major first, into dst.
func expandOrder(dst []expandTarget, tiles [2][]mapItem, major int) []expandTarget {
	dst = dst[:0]
	for _, k := range [2]int{major, 1 - major} {
		for i := range tiles[k] {
			if tiles[k][i].Rest == 0 {
				dst = append(dst, expandTarget{key: tiles[k][i].Key, proxied: tiles[k][i].Proxied})
			}
		}
	}
	return dst
}

func lerpRect(a, b ui.Rect, t float32) ui.Rect {
	return ui.Rect{
		X: a.X + (b.X-a.X)*t,
		Y: a.Y + (b.Y-a.Y)*t,
		W: a.W + (b.W-a.W)*t,
		H: a.H + (b.H-a.H)*t,
	}
}

// loadMapSub fetches the child dimension rows of every expanded level that
// has none of this answer yet, off the UI thread (or inline in tests), and
// publishes them once ready.
func (a *app) loadMapSub() {
	exp := &a.mapExp
	if !exp.active() || a.data.key != a.question() {
		return
	}
	for idx := range exp.frames {
		lvl := &exp.frames[idx]
		want := exp.wantKey(idx)
		if lvl.loading || (lvl.loadedKey == want && lvl.subAt.Equal(a.data.at)) {
			continue
		}
		a.loadMapLevel(idx, want)
	}
}

// loadMapLevel reads what shows inside the level idx, which want says: the
// names of its dimension inside, of the traffic of the names expanded down
// to it, that left the way its tile's did.
func (a *app) loadMapLevel(idx int, want string) {
	frames := a.mapExp.frames
	frames[idx].loading = true
	st := a.st
	subDim := frames[idx].subDim
	dataAt := a.data.at

	where := make(map[store.Dim]string, len(a.data.rankFilter.Where)+idx+1)
	maps.Copy(where, a.data.rankFilter.Where)
	for i := 0; i <= idx; i++ {
		where[frames[i].dim] = frames[i].key
	}
	kinds := []tally.Kind{tally.Direct, tally.Reject}
	if frames[idx].proxied {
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
			// The level may be another by now, or gone: the answer is of the
			// one that asked.
			now := &a.mapExp
			if idx >= len(now.frames) || now.wantKey(idx) != want {
				return
			}
			got := &now.frames[idx]
			got.loading = false
			got.loadedKey = want
			got.subAt = dataAt
			if err == nil {
				got.sub = sub
				got.subCount = count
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
	clicked   *mapItem // a tile of the treemap itself was clicked (sibling or normal)
	bodyClick *mapItem // a tile in the outer container's body was clicked
	leafClick *mapItem // a tile in the nested container's body was clicked
	lined     []string // hero tiles eligible for sparklines

	openFull      bool // the outer container's "明细" button was clicked
	innerOpenFull bool // the nested container's
	collapsed     bool // collapse everything (outer header at one level, close button, right-click)
	popped        bool // collapse the deepest level alone (nested header, close button, right-click)
	popTo         int  // a level of the outer header's trail was clicked: keep this many (0: none was)
	stepDelta     int  // -1 / +1 when the outer previous / next stepper was clicked
	innerStep     int  // the nested container's

	// Where a zoom into the level below starts from, as shares 0..1 of the
	// treemap's box, and in which color: the container whose "明细" button
	// was clicked, the outer one or the one nested in it.
	focusRect       ui.Rect
	focusColor      ui.Color
	innerFocusRect  ui.Rect
	innerFocusColor ui.Color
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
	depth := exp.depth()
	// With a tile expanded inside it, the expanded tile takes more of the box.
	share := float32(expandTargetShare)
	if depth >= 2 {
		share = expandNestedOuterShare
	}
	var topKey string
	var topProxied bool
	if depth > 0 {
		topKey, topProxied = exp.frames[0].key, exp.frames[0].proxied
	}
	tiles, rects, fk, fi := mapFitFocus(m, topKey, topProxied, depth > 0, share, w, h)
	hasFocus := fk >= 0 && fi >= 0

	// Record visible expandable tiles in visual order for ← / → stepping.
	major := majorKindOf(m)
	exp.outer.order = expandOrder(exp.outer.order, tiles, major)

	// Drive real damped harmonic spring whenever focus state changes: another
	// tile expanded, or the same one taking more of the box, or less.
	focusID := ""
	if hasFocus {
		focusID = mapFocusID(topKey, topProxied)
	} else {
		// No container, no body: its motion is not one to go on from.
		exp.resetInner()
	}
	still := a.still(c)
	ps := exp.outer.begin(c, area, focusID, depth >= 2, w, h, still)

	// A zoom between levels brings the tiles in as one: they do not fade in
	// one after another under it as well.
	zoom := a.zoomStep(c, area, still)
	t := a.drawn
	if zoom.covers {
		t = 1
	}
	n := len(tiles[0]) + len(tiles[1])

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
					id := mapTileID(it)
					cur := ps.place(id, tr)
					if hasFocus && k == fk && i == fi {
						focusItem, focusCur, focusTarget = it, cur, tr
						at++
						continue
					}
					shown := stagger(t, at, n, 0.45)
					// Lock sibling typography tier to its destination rect so text
					// never jumps size mid-flight while the rubber-sheet stretches.
					opts := mapTileOpts{
						dimMix: ps.dimOf(id),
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
				a.outerContainer(c, focusItem, focusCur, focusTarget, whole, w, h, &ps, len(exp.outer.order) > 1, &res)
			}
			if zoom.sweeps() {
				glassSweep(c, "zoom-sweep", zoom.color, zoom.sweepT).ZIndex(20)
			}
		})
	})
	ps.end()
	return res
}

// expandChrome is the measures of an expanded container, round the tiles in
// its body.
type expandChrome struct {
	headerH     float32 // its bar
	accentH     float32 // the beam of light over the bar
	innerPad    float32 // round the body's tiles
	frameBorder float32
	frameRad    float32
	barL, barR  float32 // the bar's padding, and the gap between what is in it
	barGap      float32
	glowY, glow float32 // the shadow in its color under it
	halo        float32 // the ring in its color round it
	minW, minH  float32 // the least its body's tiles are laid out in
}

var (
	// outerChrome is the container of a tile of the treemap itself.
	outerChrome = expandChrome{
		headerH: 38, accentH: 3, innerPad: 7, frameBorder: 2, frameRad: innerRadius + 2,
		barL: 12, barR: 8, barGap: 6, glowY: 14, glow: 34, halo: 2.5, minW: 120, minH: 80,
	}
	// innerChrome is the compact one of a tile expanded in the outer
	// container's body: a lower bar, a finer rim and tighter type, so that it
	// stays airy and legible at its size.
	innerChrome = expandChrome{
		headerH: 32, accentH: 2, innerPad: 5, frameBorder: 1.5, frameRad: innerRadius,
		barL: 8, barR: 6, barGap: 4, glowY: 6, glow: 16, halo: 1.5, minW: 60, minH: 40,
	}
)

// body is where the tiles in the body of a container stand whose cell is at
// r: inside the cell's half gap, the frame's border, the beam, the bar with
// the rule under it, and the body's padding.
func (ch *expandChrome) body(r ui.Rect) ui.Rect {
	side := mapGap/2 + ch.frameBorder + ch.innerPad
	top := mapGap/2 + ch.frameBorder + ch.accentH + ch.headerH + 1 + ch.innerPad
	return ui.Rect{X: r.X + side, Y: r.Y + top, W: r.W - 2*side, H: r.H - top - side}
}

// bodyFrame is the body of the outer container, for the tiles in it.
type bodyFrame struct {
	// at is the body at rest in the treemap's box, which is w by h.
	at   ui.Rect
	w, h float32
	// lw and lh are what the body's tiles are laid out in: the body at rest,
	// whatever its container's size on its way there, so that they keep
	// their places in it.
	lw, lh float32
	// sx and sy are how much of that the body shows at in this frame.
	sx, sy float32
	// enter is how far the body's container has unfolded, 0 to 1.
	enter float32
}

// out is r of the body's layout as shares of the treemap's box.
func (b *bodyFrame) out(r ui.Rect) ui.Rect {
	kx, ky := b.at.W/b.lw, b.at.H/b.lh
	return normRect(ui.Rect{X: b.at.X + r.X*kx, Y: b.at.Y + r.Y*ky, W: r.W * kx, H: r.H * ky}, b.w, b.h)
}

// expandedSpec is an expanded container among the tiles of a layer laid out
// w by h.
type expandedSpec struct {
	key      any    // of its cell among the layer's tiles: its tile's own
	frameKey string // of the frame in the cell
	label    string
	color    ui.Color
	chrome   *expandChrome
	// cur is where its tile is in this frame, and target where it comes to
	// rest, in the layer's w by h; sx and sy how much of those the layer
	// shows at in this frame.
	cur, target ui.Rect
	w, h        float32
	sx, sy      float32
	p, sweepT   float32
	// unfold is that the container opens out of its tile; else it is the
	// tile, as large as that is in this frame.
	unfold bool
}

// expandedTile builds an expanded container: a luminous double rim, a beam
// of light over its bar, which header fills, and under it its body, which
// body fills given where its tiles stand at rest in the layer and how much
// of that it shows at in this frame.
//
// A container that opens renders at its final target size (eliminating inner
// text reflow) and unfolds from cur via GPU ClipInset, subtle spring
// overshoot scale, optical de-blur, and a diagonal specular glass sweep. One
// that only takes more of its layer, or less, is at cur as it is: nothing is
// clipped, blurred or swept, and its tiles, placed by shares of the body,
// follow its size. It reports a right click on the container itself.
func (a *app) expandedTile(c *ui.Context, s expandedSpec, header func(), body func(at ui.Rect, sx, sy float32)) (rightClicked bool) {
	l := lookOf(c.Theme())
	ch := s.chrome
	color := s.color
	hi := color.Mix(ui.RGB(255, 255, 255), 0.45)
	clamped := clamp01(s.p)
	cur, target := s.cur, s.target

	at := cur
	if s.unfold {
		at = target
	}
	cell := ui.Box(c.Key(s.key)).Absolute().
		LeftPercent(100 * at.X / s.w).TopPercent(100 * at.Y / s.h).
		WidthPercent(100 * at.W / s.w).HeightPercent(100 * at.H / s.h).
		Padding(mapGap / 2).ZIndex(10)

	if s.unfold && clamped < 0.995 {
		// The clip and the ride are of the cell as it shows: of its layer's
		// layout by as much as the layer shows at.
		topIn := clampRange(cur.Y-target.Y, 0, max(target.H-8, 0))
		leftIn := clampRange(cur.X-target.X, 0, max(target.W-8, 0))
		rightIn := clampRange((target.X+target.W)-(cur.X+cur.W), 0, max(target.W-leftIn-8, 0))
		bottomIn := clampRange((target.Y+target.H)-(cur.Y+cur.H), 0, max(target.H-topIn-8, 0))
		cell.ClipInset(topIn*s.sy, rightIn*s.sx, bottomIn*s.sy, leftIn*s.sx, ch.frameRad)
		curCx, curCy := cur.X+cur.W/2, cur.Y+cur.H/2
		toCx, toCy := target.X+target.W/2, target.Y+target.H/2
		rideX := (curCx - toCx) * (1 - clamped) * 0.28 * s.sx
		rideY := (curCy - toCy) * (1 - clamped) * 0.28 * s.sy
		zoom := 0.95 + 0.05*s.p
		cell.Translate(rideX, rideY).Scale(zoom, zoom)
	} else if s.unfold && s.p != 1 {
		// Preserve gentle spring overshoot settle once unclipped!
		zoom := 0.95 + 0.05*s.p
		cell.Scale(zoom, zoom)
	}

	// The body at rest, and how much of it shows in this frame: of a cell as
	// large as its tile is now, less the frame round the body, which stays
	// as thick.
	rest := ch.body(target)
	now := ch.body(at)
	bsx, bsy := float32(1), float32(1)
	if rest.W > 0 && rest.H > 0 {
		bsx = max(at.W*s.sx-(at.W-now.W), 1) / rest.W
		bsy = max(at.H*s.sy-(at.H-now.H), 1) / rest.H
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
		frame := ui.Column(c.Key(s.frameKey)).Fill().Radius(ch.frameRad).Clip().
			Background(bg).
			Border(ch.frameBorder, rim).
			Shadow(0, ch.glowY, ch.glow, -2, color.Alpha(glowA)).
			Shadow(0, 0, 0, ch.halo, color.Alpha(haloA)).
			InsetShadow(0, 1.5, 0, 0, white.Alpha(boolf(!l.dark, 0.65)+boolf(l.dark, 0.24))).
			Label(s.label)
		if frame.RightClicked() {
			rightClicked = true
		}
		frame.Children(func() {
			// Luminous specular accent beam across the top rim.
			ui.Box(c.Key("accent")).Height(ch.accentH).Draw(func(p *ui.Painter, r ui.Rect) {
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

			// Header with subtle node-colored top wash.
			ui.Row(c.Key("bar")).Height(ch.headerH).Padding(0, ch.barR, 0, ch.barL).Gap(ch.barGap).AlignItems(ui.Center).
				LinearGradient(ui.LinearGradient{Angle: 180, From: color.Alpha(0.11), To: color.Alpha(0)}).
				Children(header)
			ui.Box(c).Height(1).Background(l.line)

			// Body: the tiles inside, crystallizing out of soft optical blur as
			// the spring unfolds.
			inside := ui.Box(c.Key("body")).Grow(1).Basis(0).Padding(ch.innerPad)
			if s.unfold && clamped < 0.96 {
				if sigma := (1 - clamped) * 3.5; sigma > 0.15 {
					inside.Blur(sigma)
				}
			}
			inside.Children(func() { body(rest, bsx, bsy) })

			// Diagonal specular glass sweep washing across the newly opened glass.
			if s.sweepT > 0.01 && s.sweepT < 0.99 {
				glassSweep(c, "sweep", color, s.sweepT)
			}
		})
	})
	return rightClicked
}

// roundButton is a small round button in a container's bar, size across,
// with an icon half as large: filled where it is the one that closes.
func roundButton(c *ui.Context, key any, icon *ui.SVG, size float32, label, tip string, filled bool) bool {
	l := lookOf(c.Theme())
	b := ui.ButtonBase(c.Key(key)).Size(size, size).Radius(size / 2).Center().Shrink(0).
		Label(label).Tooltip(tip)
	if filled {
		b.Background(l.faint)
	}
	hot := b.Hovered()
	if hot {
		b.Background(l.hover)
	}
	clicked := b.Clicked()
	b.Children(func() {
		ink := l.mute
		if hot {
			ink = l.ink
		}
		ui.Icon(c, icon).Size(size/2, size/2).TextColor(ink)
	})
	return clicked
}

// detailButton is the "明细" button of a container's bar, h high: the way to
// the full page of name, which the container's is.
func detailButton(c *ui.Context, name string, ink ui.Color, h float32) bool {
	l := lookOf(c.Theme())
	b := ui.ButtonBase(c.Key("detail")).Height(h).Padding(0, 7, 0, 8).Radius(h / 2).
		Row().Gap(2).AlignItems(ui.Center).Shrink(0).
		Label("查看 " + name + " 的明细").Tooltip("进入 " + name + " 的完整明细页")
	if b.Hovered() {
		b.Background(l.hover)
	}
	clicked := b.Clicked()
	b.Children(func() {
		ui.Text(c, "明细").FontSize(11.5).FontWeight(500).TextColor(ink).NoWrap()
		ui.Icon(c, iconChevronRight).Size(11, 11).TextColor(ink)
	})
	return clicked
}

// expandInk is the color of what a container says in its own color: its
// icon, its share, its "明细".
func expandInk(l *look, color ui.Color) ui.Color {
	if l.dark {
		return color.Mix(l.ink, 0.55)
	}
	return color.Mix(l.ink, 0.22)
}

// outerContainer is the expanded tile of the treemap itself, it, on its way
// from cur to target in the treemap's box w by h. Its bar names it, with its
// honest share, previous/next steppers, the way to its full page and a close
// button; with levels expanded deeper than the one inside it, the bar is the
// way back up through them instead. Its body shows the names of the level
// above the deepest, the deepest expanded among them.
func (a *app) outerContainer(c *ui.Context, it *mapItem, cur, target ui.Rect, whole int64, w, h float32, ps *elasticPass, canStep bool, res *rankMapResult) {
	l := lookOf(c.Theme())
	exp := &a.mapExp
	depth := exp.depth()
	// The level whose names the body shows.
	parIdx := max(depth-2, 0)
	par := &exp.frames[parIdx]
	color := a.nodeColor(l, it.Node, it.Proxied)
	ink := expandInk(l, color)
	bytes, share := formatBytes(it.Bytes), formatShare(it.Bytes, whole)
	tw := target.W - mapGap
	ch := &outerChrome
	res.focusRect, res.focusColor = normRect(target, w, h), color
	// Inside the container a right click steps back one level, as Escape.
	back := func() {
		if depth >= 2 {
			res.popped = true
		} else {
			res.collapsed = true
		}
	}

	header := func() {
		counted := func() {
			if tw >= 430 && par.sub != nil && par.subCount > 0 {
				note(c, fmt.Sprintf("· %d 个%s", par.subCount, dimNames[par.subDim])).FontSize(11).NoWrap().Shrink(0)
			}
		}
		mark := func() {
			if it.Icon != nil {
				ui.Icon(c, it.Icon).Size(15, 15).Shrink(0).TextColor(ink)
			} else {
				glowDot(c, color)
			}
		}
		if depth >= 3 {
			// The way back up: a step, and the levels above the deepest,
			// each of which a click returns to.
			if roundButton(c, "up", iconChevronLeft, 24, "收起一层", "收起最里面展开的一层 (Esc)", false) {
				res.popped = true
			}
			ui.Row(c.Key("trail")).Grow(1).Basis(0).MinWidth(0).Gap(1).AlignItems(ui.Center).Children(func() {
				for i := 0; i <= parIdx; i++ {
					lvl := &exp.frames[i]
					if i > 0 {
						ui.Icon(c.Key(-i), iconChevronRight).Size(10, 10).Shrink(0).TextColor(l.mute)
					}
					crumb := ui.ButtonBase(c.Key(i)).Height(ch.headerH-8).Radius(7).Padding(0, 6).
						Row().Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).
						Label("回到 " + lvl.name).Tooltip("回到" + dimNames[lvl.dim] + "：" + lvl.name)
					if crumb.Hovered() {
						crumb.Background(l.hover)
					}
					if crumb.Clicked() {
						res.popTo = i + 1
					}
					if crumb.RightClicked() {
						res.popped = true
					}
					crumb.Children(func() {
						if i == 0 {
							mark()
						}
						name := ui.Text(c, lvl.name).FontSize(13).SingleLine().TruncateMiddle().Shrink(1).MinWidth(0)
						if i == parIdx {
							name.FontWeight(600)
						} else {
							name.FontWeight(500).TextColor(l.mute)
						}
					})
				}
				counted()
			})
		} else {
			tip := "点击收起，恢复全部比例"
			label := "收起 " + it.Name
			if depth == 2 {
				label, tip = "回到 "+it.Name, "收起里面展开的 "+exp.frames[1].name
			}
			head := ui.ButtonBase(c.Key("head")).Grow(1).Basis(0).MinWidth(0).Height(ch.headerH-6).
				Radius(7).Padding(0, 5).Row().Gap(7).AlignItems(ui.Center).
				Label(label).Tooltip(tip)
			if head.Hovered() {
				head.Background(l.hover)
			}
			// With a tile expanded inside, its name is the way back to it
			// alone; with none, it collapses.
			switch clicked := head.Clicked(); {
			case clicked && depth == 2:
				res.popTo = 1
			case clicked || head.RightClicked():
				back()
			}
			head.Children(func() {
				mark()
				ui.Text(c, it.Name).FontSize(13.5).FontWeight(600).SingleLine().TruncateMiddle().Shrink(1).MinWidth(0)
				// Honest global share pill so magnified area never misleads.
				ui.Box(c).Padding(2, 7).Radius(99).Shrink(0).Background(color.Alpha(0.15)).Children(func() {
					num(c, "占 "+share).FontSize(11).FontWeight(600).TextColor(ink)
				})
				num(c, bytes).FontSize(11.5).TextColor(l.mute).NoWrap()
				counted()
			})
		}

		// The arrow keys step the deepest level: the treemap's own tile only
		// while nothing is expanded inside it.
		if room := float32(320 + 100*boolf(depth >= 3, 1)); canStep && tw >= room {
			prevTip, nextTip := "上一个 (←)", "下一个 (→)"
			if depth >= 2 {
				prevTip, nextTip = "上一个"+dimNames[exp.frames[0].dim], "下一个"+dimNames[exp.frames[0].dim]
			}
			if roundButton(c, "prev", iconChevronLeft, 24, "上一个", prevTip, false) {
				res.stepDelta = -1
			}
			if roundButton(c, "next", iconChevronRight, 24, "下一个", nextTip, false) {
				res.stepDelta = 1
			}
		}
		if detailButton(c, par.name, ink, 24) {
			res.openFull = true
		}
		closeTip := "收起 (Esc)"
		if depth >= 2 {
			closeTip = "全部收起，恢复全部比例"
		}
		if roundButton(c, "close", iconClose, 24, "收起", closeTip, true) {
			res.collapsed = true
		}
	}

	body := func(at ui.Rect, sx, sy float32) {
		switch {
		case par.sub == nil && par.loading:
			ui.Row(c).Fill().Center().Gap(8).Children(func() {
				ui.Spinner(c).Label("正在读取" + dimNames[par.subDim])
				note(c, "正在读取"+dimNames[par.subDim]+"…").FontSize(12)
			})
		case par.sub == nil || par.sub.whole() == 0:
			ui.Box(c).Fill().Center().Children(func() {
				note(c, "没有更细的记录").FontSize(12)
			})
		default:
			bf := bodyFrame{
				at: at, w: w, h: h,
				lw: max(at.W, ch.minW), lh: max(at.H, ch.minH),
				sx: sx, sy: sy, enter: ps.unfolding(),
			}
			a.expandBody(c, parIdx, &bf, back, res)
		}
	}

	spec := expandedSpec{
		key: mapTileID(it), frameKey: "expanded",
		label: it.Name + " 已展开，" + bytes + "，占 " + share,
		color: color, chrome: ch,
		cur: cur, target: target, w: w, h: h, sx: 1, sy: 1,
		p: ps.p, sweepT: ps.sweepT, unfold: ps.an.unfold,
	}
	if a.expandedTile(c, spec, header, body) {
		back()
	}
}

// expandBody fills the outer container's body with the names of the level
// parIdx, and expands the level below it among them in place, where one is:
// the same elastic stretch, spring and monochrome recede as the treemap's
// own, a layer further in. back is what a right click on a tile does.
//
// The layer is of that level alone, and keeps the motion of its tiles: the
// names of another level are other tiles in another layer, which start where
// they were seen last. Expanded one level deeper, they were the nested
// container's tiles and go on from there; stepped back out of, the tile that
// held them starts from the whole of the body.
func (a *app) expandBody(c *ui.Context, parIdx int, bf *bodyFrame, back func(), res *rankMapResult) {
	exp := &a.mapExp
	par := &exp.frames[parIdx]
	var deep *expandLevel
	if parIdx+1 < len(exp.frames) {
		deep = &exp.frames[parIdx+1]
	}
	ctx := exp.wantKey(parIdx)
	area := ui.Box(c.Key("sub\x00" + ctx)).Fill()

	m := par.sub
	whole := m.whole()
	tiles, base := mapFitBase(m, bf.lw, bf.lh)
	fk, fi := -1, -1
	if deep != nil {
		fk, fi = focusSlot(tiles, base, deep.key, deep.proxied)
	}
	hasFocus := fk >= 0 && fi >= 0
	rects := base
	if hasFocus {
		rects = elasticStretchRects(base, fk, fi, bf.lw, bf.lh, expandInnerTargetShare)
	}
	major := majorKindOf(m)
	still := a.still(c)

	if exp.innerContext != ctx {
		next := expandAnim{}
		switch {
		case still:
		case exp.leafContext == ctx && len(exp.leafRects) > 0:
			// A level deeper: these were the nested container's tiles, in
			// color, and go on from where they stood in it.
			next.lastRects = exp.leafRects
		case exp.seedFill && hasFocus:
			// Back up a level: the tile to expand held the names the body
			// showed, and settles from nearly all of the body into its place,
			// its siblings, receded already, back in from the edges.
			next.lastRects = normRects(tiles, elasticStretchRects(base, fk, fi, bf.lw, bf.lh, expandFillShare), bf.lw, bf.lh)
			next.settleIn, next.dimNow = true, 1
		case bf.enter >= 1:
			// Nothing to go on from, in a container that stays: they fade in.
			area.Jump("enter", 0)
		}
		exp.inner = next
		exp.innerContext, exp.leafRects, exp.leafContext = ctx, nil, ""
	}
	exp.seedFill = false

	focusID := ""
	if hasFocus {
		focusID = mapFocusID(deep.key, deep.proxied)
	}
	ps := exp.inner.begin(c, area, focusID, false, bf.lw, bf.lh, still)
	exp.inner.order = expandOrder(exp.inner.order, tiles, major)

	enter := bf.enter
	if !still {
		enter = min(enter, area.AnimateTo("enter", 1, ui.Animation{Duration: expandEnterTime, Ease: expandSweepEase}))
	}
	n := len(tiles[0]) + len(tiles[1])
	area.Children(func() {
		seq := 0
		var focusItem *mapItem
		var focusCur, focusTarget ui.Rect
		for _, k := range [2]int{major, 1 - major} {
			if len(rects[k]) != len(tiles[k]) {
				continue
			}
			for i := range tiles[k] {
				it := &tiles[k][i]
				tr := rects[k][i]
				id := mapTileID(it)
				cur := ps.place(id, tr)
				if hasFocus && k == fk && i == fi {
					focusItem, focusCur, focusTarget = it, cur, tr
					seq++
					continue
				}
				st := stagger(enter, seq, n, 0.35)
				opts := mapTileOpts{
					parentName: par.name,
					slideY:     (1 - st) * 6,
					dimMix:     ps.dimOf(id),
					tierW:      tr.W - mapGap,
					tierH:      tr.H - mapGap,
					keyPrefix:  "in:",
				}
				hit, rclick, _ := a.mapTileEx(c, it, cur, i, len(tiles[k]), whole, nil, bf.lw, bf.lh, st, opts)
				if hit {
					res.bodyClick = it
				}
				if rclick {
					back()
				}
				seq++
			}
		}
		if focusItem != nil {
			a.innerContainer(c, focusItem, focusCur, focusTarget, parIdx+1, whole, bf, &ps, len(exp.inner.order) > 1, res)
		}
	})
	ps.end()
}

// innerContainer is the tile it expanded in the outer container's body, the
// level idx, on its way from cur to target in the body's layout: a compact
// container of its own, which unfolds from its tile as the outer one does
// from its. Its bar names it, with its honest share of the level above,
// previous/next steppers among its siblings, the way to its full page and a
// close button; its body shows the names inside it, each of which a click
// expands in its turn.
func (a *app) innerContainer(c *ui.Context, it *mapItem, cur, target ui.Rect, idx int, whole int64, bf *bodyFrame, ps *elasticPass, canStep bool, res *rankMapResult) {
	l := lookOf(c.Theme())
	exp := &a.mapExp
	lvl := &exp.frames[idx]
	above := exp.frames[idx-1].name
	color := a.nodeColor(l, it.Node, it.Proxied)
	ink := expandInk(l, color)
	bytes, share := formatBytes(it.Bytes), formatShare(it.Bytes, whole)
	tw := target.W - mapGap
	ch := &innerChrome
	res.innerFocusRect, res.innerFocusColor = bf.out(target), color

	header := func() {
		head := ui.ButtonBase(c.Key("head")).Grow(1).Basis(0).MinWidth(0).Height(ch.headerH-6).
			Radius(6).Padding(0, 4).Row().Gap(6).AlignItems(ui.Center).
			Label("收起 " + it.Name).Tooltip("点击收起这一层")
		if head.Hovered() {
			head.Background(l.hover)
		}
		if head.Clicked() || head.RightClicked() {
			res.popped = true
		}
		head.Children(func() {
			if it.Icon != nil {
				ui.Icon(c, it.Icon).Size(13, 13).Shrink(0).TextColor(ink)
			} else {
				glowDot(c, color)
			}
			ui.Text(c, it.Name).FontSize(12.5).FontWeight(600).SingleLine().TruncateMiddle().Shrink(1).MinWidth(0)
			// Its share of the level it is a name of: what its tile said.
			if tw >= 190 {
				ui.Box(c).Padding(1.5, 6).Radius(99).Shrink(0).Background(color.Alpha(0.15)).Children(func() {
					num(c, "占 "+share).FontSize(10.5).FontWeight(600).TextColor(ink)
				})
			}
			if tw >= 250 {
				num(c, bytes).FontSize(11).TextColor(l.mute).NoWrap()
			}
			if tw >= 400 && lvl.sub != nil && lvl.subCount > 0 {
				note(c, fmt.Sprintf("· %d 个%s", lvl.subCount, dimNames[lvl.subDim])).FontSize(10.5).NoWrap().Shrink(0)
			}
		})
		if canStep && tw >= 260 {
			if roundButton(c, "prev", iconChevronLeft, 22, "内层上一个", "上一个 (←)", false) {
				res.innerStep = -1
			}
			if roundButton(c, "next", iconChevronRight, 22, "内层下一个", "下一个 (→)", false) {
				res.innerStep = 1
			}
		}
		if detailButton(c, it.Name, ink, 22) {
			res.innerOpenFull = true
		}
		if roundButton(c, "close", iconClose, 22, "收起内层", "收起这一层 (Esc)", true) {
			res.popped = true
		}
	}

	body := func(at ui.Rect, _, _ float32) {
		switch {
		case lvl.sub == nil && lvl.loading:
			ui.Row(c).Fill().Center().Gap(6).Children(func() {
				ui.Spinner(c).Label("正在读取" + dimNames[lvl.subDim])
				note(c, "正在读取"+dimNames[lvl.subDim]+"…").FontSize(11)
			})
		case lvl.sub == nil || lvl.sub.whole() == 0:
			ui.Box(c).Fill().Center().Children(func() {
				note(c, "没有更细的记录").FontSize(11)
			})
		default:
			// Where its tiles stand is kept as shares of the outer body: one
			// of them expanded, they are the outer body's tiles.
			lw, lh := max(at.W, ch.minW), max(at.H, ch.minH)
			kx, ky := at.W/lw, at.H/lh
			if exp.leafRects == nil {
				exp.leafRects = map[string]ui.Rect{}
			}
			clear(exp.leafRects)
			exp.leafContext = exp.wantKey(idx)
			leaf := ui.Box(c.Key("leaf")).Fill()
			hit, rclick := a.leafTiles(c, leaf, lvl.sub, it.Name, lw, lh, ps.unfolding(), func(id string, r ui.Rect) {
				exp.leafRects[id] = ui.Rect{
					X: (at.X + r.X*kx) / bf.lw, Y: (at.Y + r.Y*ky) / bf.lh,
					W: r.W * kx / bf.lw, H: r.H * ky / bf.lh,
				}
			})
			if hit != nil {
				res.leafClick = hit
			}
			if rclick {
				res.popped = true
			}
		}
	}

	spec := expandedSpec{
		key: "in:" + mapTileID(it), frameKey: "expanded-inner",
		label: it.Name + " 已展开，" + bytes + "，占 " + above + " " + share,
		color: color, chrome: ch,
		cur: cur, target: target, w: bf.lw, h: bf.lh, sx: bf.sx, sy: bf.sy,
		p: ps.p, sweepT: ps.sweepT, unfold: ps.an.unfold,
	}
	if a.expandedTile(c, spec, header, body) {
		res.popped = true
	}
}

// leafTiles lays out and renders the tiles in the nested container's body,
// the names of m inside parentName, with subtle staggered optical entrance:
// the innermost layer, in which nothing is expanded. Each tile's place in
// the area is told to at, the half gaps around it included.
func (a *app) leafTiles(c *ui.Context, area ui.Element, m *mapData, parentName string, w, h, progress float32, at func(id string, r ui.Rect)) (clicked *mapItem, rightClicked bool) {
	whole := m.whole()
	if whole <= 0 || w <= 0 || h <= 0 {
		return nil, false
	}
	tiles, rects := mapFitBase(m, w, h)
	major := majorKindOf(m)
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
					keyPrefix:  "leaf:",
				}
				at(mapTileID(it), rects[k][i])
				hit, rc, _ := a.mapTileEx(c, it, rects[k][i], i, len(tiles[k]), whole, nil, w, h, st, opts)
				if hit {
					clicked = it
				}
				if rc {
					rightClicked = true
				}
				seq++
			}
		}
	})
	return clicked, rightClicked
}
