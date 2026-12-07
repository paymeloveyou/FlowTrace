package main

import (
	"fmt"
	"math"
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

	t := a.drawn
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
			subHit, openFull, collapsed, stepDelta := a.expandedTile(
				c, focusItem, focusCur, focusTarget, whole, w, h, springP, sweepT, len(exp.order) > 1,
			)
			if subHit != nil {
				res.subClick = subHit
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
	})
	exp.lastRects = nextLast
	return res
}

// expandedTile renders the focused parent tile at its final target size
// (eliminating inner text reflow) and unfolds it from curRect via GPU
// ClipInset, subtle spring overshoot scale, optical de-blur, a luminous
// double-rim + top accent beam, and a diagonal specular glass sweep.
func (a *app) expandedTile(c *ui.Context, it *mapItem, cur, target ui.Rect, whole int64, w, h, springP, sweepT float32, canStep bool) (subClicked *mapItem, openFull, collapsed bool, stepDelta int) {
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
		headerH  = 38
		accentH  = 3
		innerPad = 7
		frameRad = innerRadius + 2
	)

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
			Border(2, rim).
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
					estW := max(tw-2*innerPad-4, 120)
					estH := max(th-headerH-accentH-2*innerPad-5, 80)
					hit, rclick := a.treemapInner(c, subArea, exp.sub, it.Name, estW, estH, clamped)
					if hit != nil {
						subClicked = hit
					}
					if rclick {
						collapsed = true
					}
				}
			})

			// Diagonal specular glass sweep washing across the newly opened glass.
			if sweepT > 0.01 && sweepT < 0.99 {
				ui.Box(c.Key("sweep")).Absolute().Top(0).Left(0).Right(0).Bottom(0).PassThrough().Draw(func(p *ui.Painter, r ui.Rect) {
					alpha := float32(math.Sin(math.Pi*float64(sweepT))) * 0.48
					if l.dark {
						alpha *= 0.85
					}
					bandW := r.W * 0.42
					skew := r.H * 0.36
					cx := r.X - bandW + (r.W+bandW*2+skew)*sweepT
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
		})
	})
	return subClicked, openFull, collapsed, stepDelta
}

// treemapInner lays out and renders the nested child tiles inside an expanded
// parent container with subtle staggered optical entrance.
func (a *app) treemapInner(c *ui.Context, area ui.Element, m *mapData, parentName string, w, h, progress float32) (clicked *mapItem, rightClicked bool) {
	if b := area.Bounds(); b.W > 0 && b.H > 0 {
		w, h = b.W, b.H
	}
	whole := m.whole()
	if whole <= 0 || w <= 0 || h <= 0 {
		return nil, false
	}
	per := float64(w) * float64(h) / float64(whole)
	major := majorKindOf(m)
	tiles, rects := mapFitKeepTop(m, per, major, w, h)
	n := len(tiles[0]) + len(tiles[1])
	area.Children(func() {
		at := 0
		for _, k := range [2]int{major, 1 - major} {
			if len(rects[k]) != len(tiles[k]) {
				continue
			}
			for i := range tiles[k] {
				it := &tiles[k][i]
				st := stagger(progress, at, n, 0.35)
				opts := mapTileOpts{
					parentName: parentName,
					slideY:     (1 - st) * 6,
				}
				hit, rc, _ := a.mapTileEx(c, it, rects[k][i], i, len(tiles[k]), whole, nil, w, h, st, opts)
				if hit {
					clicked = it
				}
				if rc {
					rightClicked = true
				}
				at++
			}
		}
	})
	return clicked, rightClicked
}
